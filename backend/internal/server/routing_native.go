package server

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json/jsontext"
	"encoding/json/v2"
	"errors"
	"io"
	"log/slog"
	"mime"
	"net/http"
	"slices"
	"strconv"
	"time"

	"github.com/gin-gonic/gin"

	"github.com/DevilGenius/airgate-core/internal/httpjson"

	"github.com/DevilGenius/airgate-core/internal/attempt"
	"github.com/DevilGenius/airgate-core/internal/auth"
	"github.com/DevilGenius/airgate-core/internal/bridge"
	"github.com/DevilGenius/airgate-core/internal/plugin"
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
	fail := func(status int, message string) int {
		o.event.Message = boundedLabel(message, 500)
		nativeHTTPError(c, status, message)
		return status
	}
	o.event.Stage = "routing"
	value, _ := c.Get(middleware.CtxKeyKeyInfo)
	info, ok := value.(*auth.APIKeyInfo)
	if ok && info != nil {
		o.principal(info)
	}
	if !ok || info == nil || s.routingRuntime == nil || s.routingCatalog == nil {
		return fail(503, "routing runtime unavailable")
	}
	snapshot, err := s.routingRuntime.CaptureGroup(int64(info.GroupID), 0)
	if err != nil {
		status := 503
		if errors.Is(err, routingbundle.ErrDenied) {
			status = 403
		}
		return fail(status, "group has no available published routing bundle")
	}
	if c.Request.Method == http.MethodGet && c.Request.URL.Path == "/v1/models" {
		data := []gin.H{}
		for _, model := range snapshot.NativeModels() {
			data = append(data, gin.H{"id": model, "object": "model", "owned_by": "airgate"})
		}
		httpjson.Write(c, 200, gin.H{"object": "list", "data": data})
		return 200
	}
	o.event.Stage = "interface"
	iface, exists := snapshot.NativeHTTP(c.Request.URL.Path)
	if !exists {
		return fail(404, "native protocol endpoint not registered")
	}
	o.event.Endpoint = c.Request.URL.Path
	if c.Request.Method != http.MethodPost {
		c.Header("Allow", "POST")
		return fail(405, "method not allowed")
	}
	o.event.Stage = "body"
	limit := int64(16 << 20)
	if iface.Protocol == "responses" || iface.Protocol == "chat" || iface.Protocol == "images" {
		limit = generation.MaxMediaBody
	}
	body, err := io.ReadAll(http.MaxBytesReader(c.Writer, c.Request.Body, limit))
	if err != nil {
		return fail(413, "request body exceeds limit")
	}
	if iface.Protocol == "images" && iface.Operation == "image.edit" {
		if kind, params, _ := mime.ParseMediaType(c.GetHeader("Content-Type")); kind == "multipart/form-data" {
			body, err = nativeImageEditJSON(body, params["boundary"])
			var tooLarge *http.MaxBytesError
			if len(body) > generation.MaxMediaBody || errors.As(err, &tooLarge) {
				return fail(413, "encoded image edit exceeds limit")
			}
			if err != nil {
				return fail(400, "invalid multipart image edit")
			}
		}
	}
	code, message := s.executeNative(c.Request.Context(), o, nativeCall{info: info, snapshot: snapshot, iface: iface, path: c.Request.URL.Path, headers: c.Request.Header, ip: c.ClientIP(), writer: c.Writer}, body)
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
	info                            *auth.APIKeyInfo
	snapshot                        *routingbundle.Snapshot
	iface                           protocol.Interface
	path, ip, plugin, expectedModel string
	expectedStream                  *bool
	headers                         http.Header
	writer                          nativeWriter
}

func (s *Server) executeNative(ctx context.Context, o *nativeObservation, call nativeCall, body []byte) (status int, message string) {
	info, snapshot, iface := call.info, call.snapshot, call.iface
	o.principal(info)
	o.event.Stage, o.event.Protocol = "parse", string(iface.Protocol)
	defer func() {
		o.event.OutputWritten = call.writer.Written()
		// Validation and admission can reject a request before any provider
		// executes. Preserve the actual reason, not just the stage/status.
		if status >= 400 && o.event.Message == "" && len(o.event.Report.Errors) == 0 {
			o.event.Message = boundedLabel(message, 500)
		}
	}()
	o.event.BundleID = snapshot.ID()
	o.event.Operation = string(iface.Operation)
	if len(body) > generation.MaxMediaBody {
		return 413, "request body exceeds limit"
	}
	var fields map[string]jsontext.Value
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
	conversation, err := bridge.ReadConversation(iface.Protocol, fields, call.headers.Get)
	if err != nil {
		return 400, err.Error()
	}
	body, err = conversation.Normalize(body, fields)
	if err != nil {
		return 400, err.Error()
	}
	model, stream, requirements, err := bridge.Inspect(fields)
	if err != nil {
		return 400, err.Error()
	}
	if len(body) > generation.MaxMediaBody || len(body) > 16<<20 && iface.Protocol != "images" && !slices.ContainsFunc(requirements.Features, isMediaFeature) {
		return 413, "request body exceeds limit"
	}
	if !nativeOperationAllowed(info.GroupOperationPolicies, iface, requirements) {
		return 403, "image operation is not enabled for this group"
	}
	o.event.Model, o.event.Stream = model, stream
	if call.expectedModel != "" && model != call.expectedModel || call.expectedStream != nil && stream != *call.expectedStream {
		return 400, "model or stream envelope mismatch"
	}
	effort, err := nativeEffort(fields, iface.Protocol)
	if err != nil {
		return 400, err.Error()
	}
	route := routingbundle.Request{Model: model, Protocol: iface.Protocol, Operation: iface.Operation, Method: http.MethodPost, Path: call.path, Effort: effort}
	o.event.Stage = "routing"
	plan, err := snapshot.ResolveFirst(route)
	if err != nil {
		return 403, "request denied by routing bundle"
	}
	o.event.Stage = "balance"
	if info.UserBalance <= 0 {
		return 402, "insufficient balance"
	}
	o.event.Stage = "admission"
	if s.scheduler == nil || s.concurrency == nil || !s.concurrency.Distributed() {
		return 503, "distributed admission unavailable"
	}
	if info.KeyID > 0 {
		o.event.Stage = "rpm"
		allowed, err := s.scheduler.AllowAPIKeyRPM(ctx, info.KeyID, info.KeyMaxRPM, info.KeyMaxNonResponsesRPM, iface.Protocol != "responses")
		if err != nil || !allowed {
			return 429, "request rate admission unavailable"
		}
	}
	// A task replay must use the original journal key, but never share a
	// concurrency slot with another dispatch of that task.
	leaseID := rand.Text()
	o.event.Stage = "concurrency"
	id := o.event.RequestID
	ctx, release, err := s.acquireNativeRoot(ctx, info, leaseID)
	if err != nil {
		return 429, "request concurrency limit reached"
	}
	defer release()
	headers := nativeInputHeaders(call.headers, info, iface.Protocol)
	if call.plugin != "" && headers["x-airgate-session-scope"] != "" {
		scope := sha256.Sum256([]byte(headers["x-airgate-session-scope"] + "\x00" + call.plugin))
		headers["x-airgate-session-scope"] = hex.EncodeToString(scope[:])
	}
	o.event.Stage = "selection"
	affinity, err := s.scheduler.ResolveAffinity(ctx, headers["x-airgate-session-scope"], string(iface.Protocol), conversation.Session, conversation.Previous, conversation.NeedsPrevious)
	if errors.Is(err, scheduler.ErrContinuationAffinityMissing) {
		return http.StatusBadRequest, "continuation not found or expired; resend the complete history without an anchor"
	}
	if err != nil {
		return http.StatusServiceUnavailable, "continuation temporarily unavailable"
	}
	resolver := &attempt.NativeResolver{Affinity: affinity, Filter: s.UpstreamFilter, Scheduler: s.scheduler, GroupID: info.GroupID, AdapterVersion: "v1", Interface: iface, InputEffort: effort, Input: protocol.RawRequest{Body: body, Headers: headers}, Requirements: &requirements}
	o.event.Stage = "execution"
	runner := attempt.Runner{Resolver: resolver,
		Controller: &attempt.Controller{Admission: &attempt.SchedulerAdmission{Slots: s.concurrency, RPM: nativeRPM{s.scheduler}, Lookup: resolver.Limits}},
		Journal: s.executionJournal.WithUsage(attempt.UsageContext{
			UserEmail: info.UserEmail, Stream: stream, Endpoint: call.path, Effort: effort,
			UserAgent: call.headers.Get("User-Agent"), IPAddress: call.ip,
		})}
	call.writer.Header().Set("X-AirGate-Bundle-ID", strconv.FormatInt(snapshot.ID(), 10))
	call.writer.Header().Set("X-Request-ID", id)
	sink := &nativeHTTPSink{writer: call.writer, stream: stream, model: plan.RequestedModel, resolver: resolver, media: iface.Protocol == "images" || slices.ContainsFunc(requirements.Features, isMediaFeature)}
	result, err := runner.Run(ctx, plan, attempt.RunRequest{HostPlugin: call.plugin, RequestID: id, UserID: int64(info.UserID), APIKeyID: int64(info.KeyID), GroupID: int64(info.GroupID), SellRate: strconv.FormatFloat(info.SellRate, 'f', -1, 64), Deadline: time.Now().Add(10 * time.Minute), MaxAttempts: 32, MaxRepairs: 31}, sink, &o.event.Report)
	if sink.delivered {
		if bindErr := resolver.Delivered(ctx, sink.anchor.ID()); bindErr != nil {
			slog.WarnContext(ctx, "native_affinity_write_failed", "request_id", id)
		}
	}
	o.event.PendingReconciliation = o.event.Report.Provisional || errors.Is(err, attempt.ErrPendingSettlement)
	if errors.Is(err, attempt.ErrDelivery) {
		o.event.Stage = "delivery"
		o.event.Message = attempt.ErrDelivery.Error()
		slog.WarnContext(ctx, "native_delivery_failed", "request_id", id, "pending_reconciliation", o.event.PendingReconciliation, "error", err)
		return http.StatusBadGateway, o.event.Message
	}
	if o.event.PendingReconciliation {
		slog.WarnContext(ctx, "native_usage_pending_reconciliation", "request_id", id, "bundle_id", snapshot.ID(), "group_id", info.GroupID, "requested_model", model, "error", err)
	} else if err != nil {
		slog.ErrorContext(ctx, "native_execution_failed", "request_id", id, "bundle_id", snapshot.ID(), "group_id", info.GroupID, "requested_model", model, "output_limit_set", requirements.MaxOutputTokens != nil, "required_features", requirements.Features, "error", err)
		if errors.Is(err, attempt.ErrNoCandidate) && o.event.Report.Count() == 0 {
			o.event.Stage = "selection"
		}
		if len(o.event.Report.Errors) == 0 && !errors.Is(err, attempt.ErrNoCandidate) {
			o.event.Message = boundedLabel(err.Error(), 500)
		}
		if affinity.Required() && errors.Is(err, attempt.ErrNoCandidate) && result.Failure == nil {
			return http.StatusServiceUnavailable, "continuation account unavailable for this route"
		}
		return classifyNativeFailure(result, err, resolver.BridgeError)
	} else {
		slog.InfoContext(ctx, "native_execution_completed", "request_id", id, "bundle_id", snapshot.ID(), "group_id", info.GroupID, "protocol", iface.Protocol, "requested_model", model)
	}
	return 0, ""
}

func isMediaFeature(feature string) bool {
	switch feature {
	case "image", "audio", "video", "file", "image_generation":
		return true
	}
	return false
}

func nativeOperationAllowed(policies map[string]bool, iface protocol.Interface, requirements protocol.Requirements) bool {
	if iface.Protocol == "images" {
		switch iface.Operation {
		case "image.generate":
			return policies["images.generate"]
		case "image.edit":
			return policies["images.edit"]
		}
	}
	return !slices.Contains(requirements.Features, "image_generation") || policies["responses.image_generation"]
}

func nativeInputHeaders(src http.Header, info *auth.APIKeyInfo, id protocol.ID) map[string]string {
	headers := map[string]string{}
	names := []string{"anthropic-version", "anthropic-beta", "openai-beta"}
	if id == "responses" {
		names = append(names, "x-openai-internal-codex-responses-lite", "x-codex-beta-features", "originator", "session-id", "session_id", "x-session-id", "conversation-id", "conversation_id", "x-codex-turn-metadata")
	}
	if info.UserID > 0 {
		scope := sha256.Sum256([]byte(strconv.Itoa(info.UserID) + ":" + strconv.Itoa(info.KeyID) + ":" + strconv.Itoa(info.GroupID)))
		headers["x-airgate-session-scope"] = hex.EncodeToString(scope[:])
	}
	if info.GroupServiceTier != "" {
		headers["x-airgate-service-tier"] = info.GroupServiceTier
	}
	for _, name := range names {
		if value := src.Get(name); value != "" {
			headers[name] = value
		}
	}
	return headers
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
		return http.StatusBadRequest, plugin.ClientInvalidRequest(result)
	}
	return http.StatusBadGateway, "native execution failed; inspect request diagnostics"
}

func nativeEffort(fields map[string]jsontext.Value, id protocol.ID) (string, error) {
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
	media       bool
	model       string
	pending     []byte
	terminal    []byte
	anchor      *bridge.NativeAnchor
	delivered   bool
}

// A prepared document or terminal frame also forbids replay, even though it
// stays private until the usage log commits. Token deltas still stream live.
func (s *nativeHTTPSink) Committed() bool { return s.writer.Written() || len(s.terminal) > 0 }

func (s *nativeHTTPSink) ReleaseSuccess() error {
	if len(s.terminal) != 0 {
		data := s.terminal
		s.terminal = nil
		if err := s.write(data); err != nil {
			return err
		}
	}
	s.delivered = s.writer.Written()
	return nil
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
	n, err := s.writer.Write(data)
	if err == nil && n != len(data) {
		err = io.ErrShortWrite
	}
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

// sseFrameEnd returns the exclusive end of the first LF or CRLF frame.
func sseFrameEnd(data []byte, start int) int {
	for start < len(data) {
		n := bytes.IndexByte(data[start:], '\n')
		if n < 0 {
			break
		}
		start += n + 1
		if bytes.HasSuffix(data[:start], []byte("\n\n")) || bytes.HasSuffix(data[:start], []byte("\r\n\r\n")) {
			return start
		}
	}
	return -1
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
		s.anchor = bridge.NewNativeAnchor(s.resolver.Interface.Protocol, s.resolver.Upstream)
	}
	if s.resolver != nil && s.bridge == nil && s.resolver.Upstream != s.resolver.Interface.Protocol {
		s.bridge = &bridge.Response{From: s.resolver.Upstream, To: s.resolver.Interface.Protocol, Model: s.model, Names: s.resolver.ToolNames}
	}
	if s.stream {
		return s.emitFrames(out.Native.Data)
	}
	return s.emitDocument(out.Native.Data)
}

func (s *nativeHTTPSink) emitDocument(chunk []byte) error {
	if s.Committed() {
		return errors.New("multiple nonstream response documents")
	}
	limit := 32 << 20
	if s.media {
		limit = generation.MaxMediaBody
	}
	if len(chunk) > limit-len(s.pending) {
		return errors.New("native JSON exceeds limit")
	}
	// Only try decoding at a possible object boundary. Text or base64 fields
	// may span many transport fragments, none of which need rescanning.
	if !bytes.HasSuffix(bytes.TrimRight(chunk, " \t\r\n"), []byte("}")) {
		s.pending = append(s.pending, chunk...)
		return nil
	}
	document := chunk
	if len(s.pending) > 0 {
		document = append(s.pending, chunk...)
	}
	var data []byte
	var err error
	if s.bridge != nil {
		data, err = s.bridge.JSON(document)
	} else {
		data, err = s.anchor.RewriteModel(document, s.model)
	}
	if err != nil {
		// The brace may have ended a nested object or occurred inside a string.
		if jsontext.Value(document).IsValid() {
			return err
		}
		if len(s.pending) == 0 {
			document = bytes.Clone(chunk)
		}
		s.pending = document
		return nil
	}
	s.pending = nil
	s.terminal = data
	return nil
}

func (s *nativeHTTPSink) emitFrames(remaining []byte) error {
	// Only new bytes can complete a delimiter. Its prefix may be in pending.
	scan := len(s.pending)
	if scan > 0 {
		remaining = append(s.pending, remaining...)
		s.pending = nil
	}
	frameLimit, terminalLimit := generation.MaxSSEFrame, 40<<20
	if s.media {
		frameLimit, terminalLimit = generation.MaxMediaBody, generation.MaxMediaBody
	}
	for len(remaining) > 0 {
		end := sseFrameEnd(remaining, scan)
		if end > frameLimit || end < 0 && len(remaining) > frameLimit {
			return errors.New("native SSE frame exceeds limit")
		}
		if end < 0 {
			// Only incomplete frames outlive this Emit call. Borrow complete frames
			// from the transport and never retain its buffer across calls.
			if scan == 0 {
				remaining = bytes.Clone(remaining)
			}
			s.pending = remaining
			return nil
		}
		frame := remaining[:end]
		remaining = remaining[end:]
		scan = 0
		var data []byte
		var err error
		var terminal bool
		if s.bridge != nil {
			data, err = s.bridge.Frame(frame)
			terminal = s.bridge.Finished()
		} else {
			data, terminal, err = s.anchor.RewriteSSE(frame, s.model)
		}
		if err != nil {
			return err
		}
		if len(data) == 0 {
			continue
		}
		if terminal || len(s.terminal) != 0 {
			if len(s.terminal)+len(data) > terminalLimit {
				return errors.New("native terminal output exceeds limit")
			}
			s.terminal = append(s.terminal, data...)
			continue
		}
		if err := s.write(data); err != nil {
			return err
		}
	}
	return nil
}
