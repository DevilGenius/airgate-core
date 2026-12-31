package server

import (
	"context"
	"net/http"
	"strconv"
	"time"

	"github.com/DevilGenius/airgate-core/ent/apikey"

	"github.com/DevilGenius/airgate-core/internal/auth"
	"github.com/DevilGenius/airgate-core/internal/plugin"
	"github.com/DevilGenius/airgate-core/internal/requestmonitoring"
	"github.com/DevilGenius/airgate-core/internal/routegraph"
)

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
		if status >= 400 && o.event.Message == "" && len(o.event.Report.Errors) == 0 {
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
	groupID, snapshot, err := s.routingRuntime.CaptureRequest(req.GroupID, req.Path, req.Model, func(id int64) (int, bool) {
		group := routegraph.Group(int(id))
		if group == nil {
			return 0, false
		}
		_, ok := group.AllowedUsers[user.ID]
		return group.Priority, !group.IsExclusive || ok
	})
	if err != nil {
		return 403, "no authorized routing bundle for request"
	}
	o.event.Stage = "interface"
	iface, ok := snapshot.NativeHTTP(req.Path)
	// Non-task Host calls carry the generic generate operation. The published
	// Images path, not a caller-supplied task type, selects generation or edit.
	imageCall := req.TaskID == 0 && req.Operation == "generate" && iface.Protocol == "images" && (iface.Operation == "image.generate" || iface.Operation == "image.edit")
	if !ok || !imageCall && string(iface.Operation) != req.Operation {
		return 400, "unsupported generation interface"
	}
	o.event.Endpoint = req.Path
	info.GroupID = int(groupID)
	if group := routegraph.Group(int(groupID)); group != nil {
		info.GroupName = group.Name
		info.GroupServiceTier = group.ServiceTier
		info.GroupOperationPolicies = group.OperationPolicies
	}
	writer := &hostWriter{header: make(http.Header), emit: emit}
	return s.executeNative(ctx, o, nativeCall{info: info, snapshot: snapshot, iface: iface, path: req.Path, writer: writer, plugin: principal, originName: originName, expectedModel: req.Model, expectedStream: &req.Stream}, req.Body)
}
