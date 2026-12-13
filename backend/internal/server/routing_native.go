package server

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"strconv"
	"time"

	"github.com/gin-gonic/gin"

	"github.com/DevilGenius/airgate-core/internal/attempt"
	"github.com/DevilGenius/airgate-core/internal/auth"
	"github.com/DevilGenius/airgate-core/internal/bridge"
	"github.com/DevilGenius/airgate-core/internal/routingbundle"
	"github.com/DevilGenius/airgate-core/internal/scheduler"
	"github.com/DevilGenius/airgate-core/internal/server/middleware"
	"github.com/DevilGenius/airgate-sdk/execution"
	"github.com/DevilGenius/airgate-sdk/protocol"
	"github.com/DevilGenius/airgate-sdk/protocol/generation"
)

type nativeRPM struct{ *scheduler.Scheduler }

func (r nativeRPM) TryIncrementRPM(ctx context.Context, id, max int, reservation ...*scheduler.RPMReservation) (bool, error) {
	return r.TryIncrementRPMWithError(ctx, id, max, reservation...)
}

var standardGenerationPaths = bridge.StandardPaths()

func nativeHTTPError(c *gin.Context, status int, message string) {
	var id protocol.ID
	if c.Request != nil {
		id = standardGenerationPaths[c.Request.URL.Path]
	}
	committed := c.Writer.Written()
	data := bridge.EncodeError(id, status, message, committed)
	if !committed {
		c.Data(status, "application/json; charset=utf-8", data)
	} else if len(data) != 0 && c.Writer.Header().Get("Content-Type") == "text/event-stream" {
		_, _ = c.Writer.Write(data)
		c.Writer.Flush()
	}
}

func (s *Server) handleNativeGeneration(c *gin.Context, o *nativeObservation) int {
	o.stage = "routing"
	value, _ := c.Get(middleware.CtxKeyKeyInfo)
	info, ok := value.(*auth.APIKeyInfo)
	if ok && info != nil {
		o.principal(info)
	}
	if !ok || info == nil || s.routingRuntime == nil || s.routingCatalog == nil {
		nativeHTTPError(c, 503, "routing runtime unavailable")
		return 503
	}
	snapshot, err := s.routingRuntime.CaptureGroup(int64(info.GroupID), 0)
	if err != nil {
		status := 503
		if errors.Is(err, routingbundle.ErrDenied) {
			status = 403
		}
		nativeHTTPError(c, status, "group has no available published routing bundle")
		return status
	}
	if c.Request.Method == http.MethodGet && c.Request.URL.Path == "/v1/models" {
		data := []gin.H{}
		for _, model := range snapshot.NativeModels() {
			data = append(data, gin.H{"id": model, "object": "model", "owned_by": "airgate"})
		}
		c.JSON(200, gin.H{"object": "list", "data": data})
		return 200
	}
	o.stage = "interface"
	iface, exists := snapshot.NativeHTTP(c.Request.URL.Path)
	if !exists {
		nativeHTTPError(c, 404, "native protocol endpoint not registered")
		return 404
	}
	o.event.Endpoint = c.Request.URL.Path
	if c.Request.Method != http.MethodPost {
		c.Header("Allow", "POST")
		nativeHTTPError(c, 405, "method not allowed")
		return 405
	}
	o.stage = "body"
	body, err := io.ReadAll(http.MaxBytesReader(c.Writer, c.Request.Body, 16<<20))
	if err != nil {
		nativeHTTPError(c, 413, "request body exceeds limit")
		return 413
	}
	code, message := s.executeNative(c.Request.Context(), nativeCall{observation: o, info: info, snapshot: snapshot, iface: iface, path: c.Request.URL.Path, headers: c.Request.Header, ip: c.ClientIP(), writer: c.Writer}, body)
	if code != 0 {
		nativeHTTPError(c, code, message)
	}
	return code
}

// HTTP and Host share the same parser, admission, single-attempt runner and
// success barrier. Only the authenticated principal and output transport vary.
type nativeWriter interface {
	http.ResponseWriter
	http.Flusher
	Written() bool
}

type nativeCall struct {
	observation                     *nativeObservation
	info                            *auth.APIKeyInfo
	snapshot                        *routingbundle.Snapshot
	iface                           protocol.Interface
	path, ip, plugin, expectedModel string
	expectedStream                  *bool
	headers                         http.Header
	writer                          nativeWriter
}

func (s *Server) executeNative(ctx context.Context, call nativeCall, body []byte) (int, string) {
	info, snapshot, iface := call.info, call.snapshot, call.iface
	o := call.observation
	o.principal(info)
	o.stage, o.protocol = "parse", string(iface.Protocol)
	defer func() { o.outputWritten = call.writer.Written() }()
	o.event.Detail["bundle_id"] = snapshot.ID()
	o.event.Detail["operation"] = string(iface.Operation)
	var fields map[string]json.RawMessage
	if json.Unmarshal(body, &fields) != nil {
		return 400, "invalid JSON request"
	}
	if o.recorder != nil && o.recorder.RequestTraceEnabled() {
		o.body = body
	}
	body, err := bridge.Normalize(iface.Protocol, body, fields)
	if err != nil {
		return 400, err.Error()
	}
	model, stream, requirements, err := bridge.Inspect(fields)
	if err != nil {
		return 400, err.Error()
	}
	o.event.Model, o.stream = model, stream
	if call.expectedModel != "" && model != call.expectedModel || call.expectedStream != nil && stream != *call.expectedStream {
		return 400, "model or stream envelope mismatch"
	}
	effort, err := nativeEffort(fields, iface.Protocol)
	if err != nil {
		return 400, err.Error()
	}
	route := routingbundle.Request{Model: model, Protocol: iface.Protocol, Operation: iface.Operation, Method: http.MethodPost, Path: call.path, Effort: effort}
	o.stage = "routing"
	plan, err := snapshot.ResolveFirst(route)
	if err != nil {
		return 403, "request denied by routing bundle"
	}
	o.stage = "balance"
	if info.UserBalance <= 0 {
		return 402, "insufficient balance"
	}
	o.stage = "admission"
	if s.scheduler == nil || s.concurrency == nil || !s.concurrency.Distributed() {
		return 503, "distributed admission unavailable"
	}
	if info.KeyID > 0 {
		o.stage = "rpm"
		allowed, err := s.scheduler.AllowAPIKeyRPM(ctx, info.KeyID, info.KeyMaxRPM, info.KeyMaxNonResponsesRPM, iface.Protocol != "responses")
		if err != nil || !allowed {
			return 429, "request rate admission unavailable"
		}
	}
	// A task replay must use the original journal key, but never share a
	// concurrency slot with another dispatch of that task.
	leaseID := rand.Text()
	o.stage = "concurrency"
	id := o.event.RequestID
	ctx, release, err := s.acquireNativeRoot(ctx, info, leaseID)
	if err != nil {
		return 429, "request concurrency limit reached"
	}
	defer release()
	headers := map[string]string{}
	for _, name := range []string{"anthropic-version", "anthropic-beta", "openai-beta"} {
		if value := call.headers.Get(name); value != "" {
			headers[name] = value
		}
	}
	resolver := &attempt.NativeResolver{Filter: s.UpstreamFilter, Scheduler: s.scheduler, GroupID: info.GroupID, AdapterVersion: "v1", Interface: iface, InputEffort: effort, Input: protocol.RawRequest{Body: body, Headers: headers}, Requirements: &requirements}
	o.stage = "execution"
	runner := attempt.Runner{Report: &o.report, Resolver: resolver,
		Controller: &attempt.Controller{Admission: &attempt.SchedulerAdmission{Slots: s.concurrency, RPM: nativeRPM{s.scheduler}, Lookup: resolver.Limits}},
		Journal: s.executionJournal.WithUsage(attempt.UsageContext{
			UserEmail: info.UserEmail, Stream: stream, Endpoint: call.path, Effort: effort,
			UserAgent: call.headers.Get("User-Agent"), IPAddress: call.ip,
		})}
	call.writer.Header().Set("X-AirGate-Bundle-ID", strconv.FormatInt(snapshot.ID(), 10))
	call.writer.Header().Set("X-Request-ID", id)
	sink := &nativeHTTPSink{writer: call.writer, stream: stream, model: plan.RequestedModel, resolver: resolver}
	result, err := runner.Run(ctx, plan, attempt.RunRequest{HostPlugin: call.plugin, RequestID: id, UserID: int64(info.UserID), APIKeyID: int64(info.KeyID), GroupID: int64(info.GroupID), SellRate: strconv.FormatFloat(info.SellRate, 'f', -1, 64), Deadline: time.Now().Add(10 * time.Minute), MaxAttempts: 32, MaxRepairs: 31}, sink)
	if errors.Is(err, attempt.ErrPendingSettlement) {
		o.event.Detail["pending_reconciliation"] = true
		slog.WarnContext(ctx, "native_usage_pending_reconciliation", "request_id", id, "bundle_id", snapshot.ID(), "group_id", info.GroupID, "requested_model", model, "error", err)
	} else if err != nil {
		slog.ErrorContext(ctx, "native_execution_failed", "request_id", id, "bundle_id", snapshot.ID(), "group_id", info.GroupID, "requested_model", model, "output_limit_set", requirements.MaxOutputTokens != nil, "required_features", requirements.Features, "error", err)
		if errors.Is(err, attempt.ErrNoCandidate) && len(o.report.Attempts) == 0 {
			o.stage = "selection"
		}
		return classifyNativeFailure(result, err, resolver.BridgeError)
	} else {
		slog.InfoContext(ctx, "native_execution_completed", "request_id", id, "bundle_id", snapshot.ID(), "group_id", info.GroupID, "protocol", iface.Protocol, "requested_model", model)
	}
	return 0, ""
}

func classifyNativeFailure(result execution.Result, err, bridgeErr error) (int, string) {
	if errors.Is(err, attempt.ErrNoCandidate) {
		switch {
		case attempt.UnsupportedParameter(result):
			return http.StatusBadRequest, result.Failure.Message
		case bridgeErr != nil && result.Failure == nil:
			return http.StatusBadRequest, bridgeErr.Error()
		default:
			return http.StatusServiceUnavailable, "no eligible upstream credential for this route"
		}
	}
	if result.Failure != nil && result.Failure.Class == execution.InvalidRequest && (result.Evidence == execution.NotSent || result.Evidence == execution.Rejected) {
		return http.StatusBadRequest, result.Failure.Message
	}
	return http.StatusBadGateway, "native execution failed; inspect request diagnostics"
}

func nativeEffort(fields map[string]json.RawMessage, id protocol.ID) (string, error) {
	value, err := bridge.ReadEffort(id, fields)
	if err != nil {
		return "", err
	}
	if routingbundle.EffortLevel(value) < 0 {
		return "", errors.New("unknown reasoning effort")
	}
	return value, nil
}

func (s *Server) acquireNativeRoot(ctx context.Context, info *auth.APIKeyInfo, id string) (context.Context, func(), error) {
	ttl := scheduler.SlotTTL(0)
	if err := s.concurrency.AcquireUserSlot(ctx, info.UserID, id, info.UserMaxConcurrency, ttl); err != nil {
		return ctx, nil, err
	}
	release := func() {
		cleanup, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		defer cancel()
		if info.KeyID > 0 {
			s.concurrency.ReleaseAPIKeySlot(cleanup, info.KeyID, id)
		}
		s.concurrency.ReleaseUserSlot(cleanup, info.UserID, id)
	}
	if info.KeyID > 0 {
		if err := s.concurrency.AcquireAPIKeySlot(ctx, info.KeyID, id, info.KeyMaxConcurrency, ttl); err != nil {
			release()
			return ctx, nil, err
		}
	}
	lease, stop := scheduler.MaintainLease(ctx, ttl, func(ctx context.Context) (bool, error) {
		if info.UserMaxConcurrency > 0 {
			ok, err := s.concurrency.RenewUserSlot(ctx, info.UserID, id, ttl)
			if err != nil || !ok {
				return ok, err
			}
		}
		if info.KeyMaxConcurrency > 0 {
			return s.concurrency.RenewAPIKeySlot(ctx, info.KeyID, id, ttl)
		}
		return true, nil
	})
	return lease, func() { stop(); release() }, nil
}

type nativeHTTPSink struct {
	resolver    *attempt.NativeResolver
	selectionID uint64
	bridge      *bridge.Response
	writer      nativeWriter
	stream      bool
	model       string
	pending     []byte
	terminal    []byte
}

// A prepared document or terminal frame also forbids replay, even though it
// stays private until the usage log commits. Token deltas still stream live.
func (s *nativeHTTPSink) Committed() bool { return s.writer.Written() || len(s.terminal) > 0 }

func (s *nativeHTTPSink) ReleaseSuccess() error {
	if len(s.terminal) == 0 {
		return nil
	}
	data := s.terminal
	s.terminal = nil
	return s.write(data)
}

func (s *nativeHTTPSink) write(data []byte) error {
	if !s.writer.Written() {
		if s.stream {
			s.writer.Header().Set("Content-Type", "text/event-stream")
			s.writer.Header().Set("Cache-Control", "no-cache")
		} else {
			s.writer.Header().Set("Content-Type", "application/json")
		}
		s.writer.WriteHeader(http.StatusOK)
	}
	_, err := s.writer.Write(data)
	if err == nil && s.stream {
		s.writer.Flush()
	}
	return err
}
func (s *nativeHTTPSink) Complete() error {
	if len(s.pending) != 0 || !s.Committed() {
		return errors.New("native response incomplete")
	}
	if s.bridge != nil && s.stream {
		return s.bridge.Complete()
	}
	return nil
}
func (s *nativeHTTPSink) Emit(ctx context.Context, out protocol.Output) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if out.Native == nil || out.Semantic != nil {
		return errors.New("native output required")
	}
	if s.resolver != nil && s.selectionID != s.resolver.SelectionID {
		if s.Committed() {
			return errors.New("cannot switch upstream after response commit")
		}
		// Even a silent first attempt may have buffered a partial frame or metadata.
		s.selectionID, s.pending, s.bridge = s.resolver.SelectionID, nil, nil
	}
	if s.resolver != nil && s.bridge == nil && s.resolver.Upstream != s.resolver.Interface.Protocol {
		s.bridge = &bridge.Response{From: s.resolver.Upstream, To: s.resolver.Interface.Protocol, Model: s.model, Names: s.resolver.ToolNames}
	}
	if !s.stream {
		if s.Committed() {
			return errors.New("multiple nonstream response documents")
		}
		s.pending = append(s.pending, out.Native.Data...)
		if len(s.pending) > 32<<20 {
			return errors.New("native JSON exceeds limit")
		}
		// gRPC chunks are transport fragments, not complete JSON documents.
		if !json.Valid(s.pending) {
			return nil
		}
		var data []byte
		var err error
		if s.bridge != nil {
			data, err = s.bridge.JSON(s.pending)
		} else {
			data, err = bridge.RewriteModel(s.pending, s.model)
		}
		if err != nil {
			return err
		}
		s.pending = nil
		s.terminal = data
		return nil
	}
	s.pending = append(s.pending, out.Native.Data...)
	for {
		end, width := bytes.Index(s.pending, []byte("\n\n")), 2
		if crlf := bytes.Index(s.pending, []byte("\r\n\r\n")); crlf >= 0 && (end < 0 || crlf < end) {
			end, width = crlf, 4
		}
		if end < 0 && len(s.pending) > generation.MaxSSEFrame || end+width > generation.MaxSSEFrame {
			return errors.New("native SSE frame exceeds limit")
		}
		if end < 0 {
			return nil
		}
		frame := s.pending[:end+width]
		s.pending = s.pending[end+width:]
		var data []byte
		var err error
		var terminal bool
		if s.bridge != nil {
			data, err = s.bridge.Frame(frame)
			terminal = s.bridge.Finished()
		} else {
			data, terminal, err = bridge.RewriteSSE(frame, s.model)
		}
		if err != nil {
			return err
		}
		if len(data) == 0 {
			continue
		}
		if terminal || len(s.terminal) != 0 {
			if len(s.terminal)+len(data) > 40<<20 {
				return errors.New("native terminal output exceeds limit")
			}
			s.terminal = append(s.terminal, data...)
			continue
		}
		if err := s.write(data); err != nil {
			return err
		}
	}
}
