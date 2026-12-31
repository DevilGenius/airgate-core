package server

import (
	"context"
	"encoding/json/jsontext"
	"errors"
	"log/slog"
	"net/http"
	"slices"
	"strconv"
	"time"

	"github.com/DevilGenius/airgate-core/ent/apikey"

	"github.com/DevilGenius/airgate-core/internal/attempt"
	"github.com/DevilGenius/airgate-core/internal/auth"
	"github.com/DevilGenius/airgate-core/internal/bridge"
	"github.com/DevilGenius/airgate-core/internal/plugin"
	"github.com/DevilGenius/airgate-core/internal/requestmonitoring"
	"github.com/DevilGenius/airgate-core/internal/routegraph"
	"github.com/DevilGenius/airgate-core/internal/routingbundle"
	"github.com/DevilGenius/airgate-core/internal/scheduler"
	"github.com/DevilGenius/airgate-sdk/protocol"
)

// One admission lease spans all automatic selections, including gaps between groups.
type hostRun struct {
	chain        attempt.HostChain
	admitted     context.Context
	release      func()
	body         []byte
	fields       map[string]jsontext.Value
	conversation bridge.Conversation
	affinity     scheduler.RoutingAffinity
	wire         protocol.ID
}

func authorizedHostGroup(id int64, userID int) *routegraph.GroupNode {
	g := routegraph.Group(int(id))
	if g == nil {
		return nil
	}
	if _, ok := g.AllowedUsers[userID]; g.IsExclusive && !ok {
		return nil
	}
	return g
}

// Locate mandatory provider state before applying group-local policies or
// truncating the candidate list. Redis identifies the issuer, not permission.
func (run *hostRun) prepare(ctx context.Context, sched *scheduler.Scheduler, req plugin.HostGeneration, routes []routingbundle.HostRoute, failover bool) ([]routingbundle.HostRoute, int, string) {
	iface, _ := routes[0].Snapshot.NativeHTTP(req.Path)
	run.wire = iface.Protocol
	if len(req.Body) > protocol.MaxPayloadBytes {
		return nil, 413, "request body exceeds limit"
	}
	fields, err := bridge.DecodeFields(req.Body)
	if err != nil || fields == nil {
		return nil, 400, "invalid JSON request"
	}
	run.fields = fields
	run.body, run.conversation, err = normalizeNativeBody(run.wire, req.Body, fields, nil)
	if err != nil {
		return nil, 400, err.Error()
	}
	c := run.conversation
	if c.Previous != "" || c.NeedsPrevious {
		if sched == nil {
			return nil, 503, "continuation temporarily unavailable"
		}
		run.affinity, err = sched.ResolveHostContinuation(ctx, hostSessionScope(int(req.UserID), 0, req.Plugin), string(run.wire), c.Session, c.Previous, c.NeedsPrevious, func() map[int64]string {
			owners := make(map[int64]string, len(routes))
			for _, r := range routes {
				owners[r.GroupID] = hostSessionScope(int(req.UserID), int(r.GroupID), req.Plugin)
			}
			return owners
		})
		if err != nil && !errors.Is(err, scheduler.ErrContinuationAffinityMissing) {
			return nil, 503, "continuation temporarily unavailable"
		}
		idx := slices.IndexFunc(routes, func(r routingbundle.HostRoute) bool { return r.GroupID == run.affinity.HostGroup() })
		if err != nil || idx < 0 {
			return nil, 400, "continuation not found or expired; resend the complete history without an anchor"
		}
		routes = routes[idx : idx+1]
	} else if !failover {
		routes = routes[:1]
	}
	// More must refer to another usable group. In particular a disabled tail
	// must not suppress the last healthy candidate's capacity wait.
	routes = slices.DeleteFunc(routes, func(r routingbundle.HostRoute) bool {
		g := authorizedHostGroup(r.GroupID, int(req.UserID))
		return g == nil || !r.Snapshot.HasHostPool(req.Path, req.Model, g.HasHostPool)
	})
	if len(routes) == 0 && run.affinity.Required() {
		return nil, 503, "continuation account unavailable for this route"
	}
	return routes, 0, ""
}

type hostWriter struct {
	header  http.Header
	emit    func(http.Header, []byte) error
	written bool
}

func (w *hostWriter) Header() http.Header { return w.header }
func (w *hostWriter) Written() bool       { return w.written }
func (w *hostWriter) Flush()              {}
func (w *hostWriter) WriteHeader(int)     {}
func (w *hostWriter) Write(p []byte) (int, error) {
	w.written = true
	if err := w.emit(w.header, p); err != nil {
		return 0, err
	}
	return len(p), nil
}

// Own the observation across envelope validation, execution and the final
// broker send, not just the call into the routing runtime.
func (s *Server) beginHostGeneration(ctx context.Context, pluginID string) (plugin.HostGenerator, func(int)) {
	o := s.observeNative(requestmonitoring.SourceHost, http.MethodPost, "")
	o.event.Stage, o.event.PluginID = "host_envelope", pluginID
	return func(ctx context.Context, req plugin.HostGeneration, emit func(http.Header, []byte) error) (int, string) {
		return s.generateForHost(ctx, req, emit, &o)
	}, func(status int) { o.finish(ctx, status) }
}

func (s *Server) generateForHost(ctx context.Context, req plugin.HostGeneration, emit func(http.Header, []byte) error, o *nativeObservation) (status int, message string) {
	defer func() {
		if status >= 400 && o.event.Message == "" && (o.event.Stage != "execution" || len(o.event.Report.Errors) == 0) {
			o.event.Message = boundedLabel(message, 500)
		}
	}()
	o.event.Stage = "authentication"
	if _, ok := standardGenerationPaths[req.Path]; ok {
		o.event.Endpoint = req.Path
	}
	o.event.Model, o.event.Stream = req.Model, req.Stream
	o.event.UserID, o.event.GroupID, o.event.APIKeyID = int(req.UserID), int(req.GroupID), int(req.APIKeyID)
	if req.TaskID > 0 {
		o.event.RequestID = "task:" + strconv.FormatInt(req.TaskID, 10)
	}
	if s.routingRuntime == nil || s.routingCatalog == nil {
		return 503, "routing runtime unavailable"
	}
	user := routegraph.User(int(req.UserID))
	if !user.Active() {
		return 403, "inactive user"
	}
	info := &auth.APIKeyInfo{UserID: user.ID, UserEmail: user.Email, UserBalance: user.Balance, UserMaxConcurrency: user.MaxConcurrency, SellRate: 1}
	principal, originName := req.Plugin, req.OriginName
	if req.APIKeyID > 0 {
		if req.TaskID <= 0 || req.GroupID <= 0 || s.db == nil {
			return 403, "task key requires a bound group"
		}
		key, err := s.db.APIKey.Query().Where(apikey.ID(int(req.APIKeyID)), apikey.DeletedAtIsNil(), apikey.StatusEQ(apikey.StatusActive)).WithGroup().WithUser().Only(ctx)
		if err != nil || key.Edges.User == nil || key.Edges.User.ID != user.ID || key.Edges.Group == nil || key.Edges.Group.ID != int(req.GroupID) || key.ExpiresAt != nil && !key.ExpiresAt.After(time.Now()) || key.QuotaUsd > 0 && key.UsedQuota >= key.QuotaUsd {
			return 403, "invalid task key"
		}
		info.KeyID, info.KeyName, info.SellRate = key.ID, key.Name, key.SellRate
		info.KeyMaxConcurrency, info.KeyMaxRPM, info.KeyMaxNonResponsesRPM = key.MaxConcurrency, key.MaxRpm, key.MaxNonResponsesRpm
		principal, originName = "", ""
	}
	o.event.Stage = "routing"
	var run *hostRun
	policy := s.scheduler.PluginRouting()
	if req.GroupID == 0 && req.APIKeyID == 0 {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, time.Duration(policy.TimeoutSeconds)*time.Second)
		defer cancel()
		run = &hostRun{chain: attempt.HostChain{Remaining: policy.MaxAttempts}}
		defer func() {
			if run.release != nil {
				run.release()
			}
			if err := run.chain.Close(ctx); err != nil {
				o.event.Report.NeedsReconciliation = true
				o.event.Stage, o.event.Message = "settlement", "failed to finalize routing request"
				status, message = 503, o.event.Message
			}
		}()
	}
	routes, err := s.routingRuntime.HostRoutes(req.GroupID, req.Path, req.Model, func(id int64) (int, float64, bool) {
		group := authorizedHostGroup(id, user.ID)
		if group == nil {
			return 0, 0, false
		}
		return group.Priority, group.RateMultiplier, true
	})
	if err != nil {
		return 403, "no authorized routing bundle for request"
	}
	if run != nil {
		o.event.Stage = "parse"
		routes, status, message = run.prepare(ctx, s.scheduler, req, routes, policy.Failover)
		if status != 0 {
			return status, message
		}
		if len(routes) == 0 {
			o.event.Stage = "selection"
			o.event.Report.NoUpstream = true
			return o.capacityFailure("no eligible upstream credential for this route")
		}
	}
	for i, route := range routes {
		if ctx.Err() != nil {
			return 504, "request deadline exceeded or canceled"
		}
		group := authorizedHostGroup(route.GroupID, user.ID)
		if group == nil {
			continue
		}
		if run != nil {
			run.chain.More = i+1 < len(routes)
			run.chain.Next = false
		}
		snapshot := route.Snapshot
		o.event.Stage = "interface"
		iface, ok := snapshot.NativeHTTP(req.Path)
		// Non-task Host calls carry the generic generate operation. The published
		// Images path, not a caller-supplied task type, selects generation or edit.
		imageCall := req.TaskID == 0 && req.Operation == "generate" && iface.Protocol == "images" && (iface.Operation == "image.generate" || iface.Operation == "image.edit")
		if !ok || run != nil && run.wire != iface.Protocol || !imageCall && string(iface.Operation) != req.Operation {
			return 400, "unsupported generation interface"
		}
		o.event.Endpoint = req.Path
		info.GroupID = group.ID
		info.GroupName = group.Name
		info.GroupServiceTier = group.ServiceTier
		info.GroupOperationPolicies = group.OperationPolicies
		writer := &hostWriter{header: make(http.Header), emit: emit}
		status, message = s.executeNative(ctx, o, nativeCall{host: run, info: info, snapshot: snapshot, iface: iface, path: req.Path, writer: writer, plugin: principal, originName: originName, expectedModel: req.Model, expectedStream: &req.Stream}, req.Body)
		if run == nil || !run.chain.Next || writer.written {
			return status, message
		}
		if o.event.Message != "" && o.event.Stage != "execution" {
			slog.WarnContext(ctx, "host_group_skipped", "request_id", o.event.RequestID, "group_id", group.ID, "stage", o.event.Stage, "status", status, "reason", o.event.Message)
		}
		o.capacityUnavailable = false
		o.event.Message = ""
		o.event.Report.NoUpstream = false
	}
	return o.capacityFailure("no eligible upstream credential for this route")
}
