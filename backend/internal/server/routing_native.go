package server

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json/jsontext"
	"encoding/json/v2"
	"errors"
	"io"
	"log/slog"
	"maps"
	"mime"
	"net/http"
	"slices"
	"strconv"
	"strings"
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
)

type nativeRPM struct{ *scheduler.Scheduler }

func (r nativeRPM) TryIncrementRPM(ctx context.Context, id, max int, reservation ...*scheduler.RPMReservation) (bool, error) {
	return r.TryIncrementRPMWithError(ctx, id, max, reservation...)
}

var standardGenerationPaths = bridge.StandardPaths()

func nativeHTTPError(c *gin.Context, status int, message string) {
	var id protocol.ID
	if c.Request != nil {
		_, id, _, _, _ = bridge.ResolveStandardPath(c.Request.URL.Path)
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

func isNativeModelsPath(path string) bool {
	if path == "/v1/models" || path == "/v1beta/models" {
		return true
	}
	if model, ok := strings.CutPrefix(path, "/v1/models/"); ok {
		return model != "" && !strings.Contains(model, "/")
	}
	if model, ok := strings.CutPrefix(path, "/v1beta/models/"); ok {
		return model != "" && !strings.Contains(model, "/") && !strings.Contains(model, ":")
	}
	return false
}

func handleNativeModels(c *gin.Context, models []string, fail func(int, string) int) int {
	if c.Request.Method != http.MethodGet {
		c.Header("Allow", "GET")
		return fail(http.StatusMethodNotAllowed, "method not allowed")
	}
	path := c.Request.URL.Path
	switch {
	case path == "/v1/models":
		data := make([]gin.H, 0, len(models))
		for _, model := range models {
			data = append(data, gin.H{"id": model, "object": "model", "owned_by": "airgate"})
		}
		httpjson.Write(c, http.StatusOK, gin.H{"object": "list", "data": data})
		return http.StatusOK
	case strings.HasPrefix(path, "/v1/models/"):
		target := strings.TrimPrefix(path, "/v1/models/")
		idx := slices.IndexFunc(models, func(m string) bool { return strings.EqualFold(m, target) })
		if idx < 0 {
			return fail(http.StatusNotFound, "model not found")
		}
		httpjson.Write(c, http.StatusOK, gin.H{"id": models[idx], "object": "model", "owned_by": "airgate"})
		return http.StatusOK
	case path == "/v1beta/models":
		items := make([]gin.H, 0, len(models))
		for _, model := range models {
			items = append(items, gin.H{
				"name":                       "models/" + model,
				"displayName":                model,
				"supportedGenerationMethods": []string{"generateContent", "streamGenerateContent"},
			})
		}
		httpjson.Write(c, http.StatusOK, gin.H{"models": items})
		return http.StatusOK
	case strings.HasPrefix(path, "/v1beta/models/"):
		target := strings.TrimPrefix(path, "/v1beta/models/")
		idx := slices.IndexFunc(models, func(m string) bool { return strings.EqualFold(m, target) })
		if idx < 0 {
			return fail(http.StatusNotFound, "model not found")
		}
		model := models[idx]
		httpjson.Write(c, http.StatusOK, gin.H{
			"name":                       "models/" + model,
			"displayName":                model,
			"supportedGenerationMethods": []string{"generateContent", "streamGenerateContent"},
		})
		return http.StatusOK
	default:
		return fail(http.StatusNotFound, "model not found")
	}
}

func (o *nativeObservation) capacityFailure(reason string) (int, string) {
	o.capacityUnavailable = true
	if o.event.Message == "" && len(o.event.Report.Errors) == 0 {
		o.event.Message = boundedLabel(reason, 500)
	}
	return http.StatusTooManyRequests, http.StatusText(http.StatusTooManyRequests)
}

// Keep routing diagnostics in request monitoring, out of client responses.
func (o *nativeObservation) routingFailure(err error) (int, string) {
	o.event.Stage = "routing"
	o.event.Message = boundedLabel(err.Error(), 500)
	status := http.StatusServiceUnavailable
	if errors.Is(err, routingbundle.ErrDenied) {
		status = http.StatusForbidden
	}
	return status, http.StatusText(status)
}

func (s *Server) handleNativeGeneration(c *gin.Context, o *nativeObservation) int {
	failRouting := func(err error) int {
		status, message := o.routingFailure(err)
		nativeHTTPError(c, status, message)
		return status
	}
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
		return failRouting(routingbundle.ErrNotReady)
	}
	snapshot, err := s.routingRuntime.CaptureGroup(int64(info.GroupID), 0)
	if err != nil {
		return failRouting(err)
	}
	if isNativeModelsPath(c.Request.URL.Path) {
		return handleNativeModels(c, snapshot.NativeModels(), fail)
	}
	o.event.Stage = "interface"
	lookupPath := c.Request.URL.Path
	canonicalPath, _, pathModel, pathStream, isStandard := bridge.ResolveStandardPath(lookupPath)
	if isStandard {
		lookupPath = canonicalPath
	}
	iface, exists := snapshot.NativeHTTP(lookupPath)
	if !exists {
		return fail(404, "native protocol endpoint not registered")
	}
	o.event.Endpoint = lookupPath
	if c.Request.Method != http.MethodPost {
		if iface.Protocol == "responses" && isWebSocketUpgrade(c.Request) {
			return s.handleNativeWebSocket(c, info, snapshot, iface, lookupPath)
		}
		c.Header("Allow", "POST")
		return fail(405, "method not allowed")
	}
	o.event.Stage = "body"
	body, err := io.ReadAll(http.MaxBytesReader(c.Writer, c.Request.Body, protocol.MaxPayloadBytes))
	if err != nil {
		return fail(413, "request body exceeds limit")
	}
	if iface.Protocol == "images" && iface.Operation == "image.edit" {
		if kind, params, _ := mime.ParseMediaType(c.GetHeader("Content-Type")); kind == "multipart/form-data" {
			body, err = nativeImageEditJSON(body, params["boundary"])
			var tooLarge *http.MaxBytesError
			if len(body) > protocol.MaxPayloadBytes || errors.As(err, &tooLarge) {
				return fail(413, "encoded image edit exceeds limit")
			}
			if err != nil {
				return fail(400, "invalid multipart image edit")
			}
		}
	}
	call := nativeCall{info: info, snapshot: snapshot, iface: iface, path: lookupPath, headers: c.Request.Header, ip: c.ClientIP(), writer: c.Writer}
	if iface.Protocol == "gemini" && pathModel != "" {
		call.pathModel = pathModel
		call.pathStream = &pathStream
	}
	code, message := s.executeNative(c.Request.Context(), o, call, body)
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
	host                                        *hostRun
	info                                        *auth.APIKeyInfo
	snapshot                                    *routingbundle.Snapshot
	iface                                       protocol.Interface
	path, ip, plugin, originName, expectedModel string
	expectedStream                              *bool
	pathModel                                   string
	pathStream                                  *bool
	headers                                     http.Header
	writer                                      nativeWriter
}

// Only intrinsically group-local pre-dispatch failures may advance the chain.
// Input, authorization, admission and persistence failures are terminal.
func (call nativeCall) groupFailure(ctx context.Context, code int, message string) (int, string) {
	if run := call.host; run != nil && run.chain.More && !run.affinity.Required() && ctx.Err() == nil && !call.writer.Written() {
		run.chain.Next = true
	}
	return code, message
}

func normalizeNativeBody(id protocol.ID, body []byte, fields map[string]jsontext.Value, headers http.Header) ([]byte, bridge.Conversation, error) {
	body, err := bridge.Normalize(id, body, fields)
	if err != nil {
		return nil, bridge.Conversation{}, err
	}
	conversation, err := bridge.ReadConversation(id, fields, headers.Get)
	if err != nil {
		return nil, conversation, err
	}
	body, err = conversation.Normalize(body, fields)
	return body, conversation, err
}

func (s *Server) executeNative(ctx context.Context, o *nativeObservation, call nativeCall, body []byte) (status int, message string) {
	info, snapshot, iface := call.info, call.snapshot, call.iface
	o.principal(info)
	o.event.Stage, o.event.Protocol = "parse", string(iface.Protocol)
	priorErrors := len(o.event.Report.Errors)
	defer func() {
		o.event.OutputWritten = call.writer.Written()
		// Validation and admission can reject a request before any provider
		// executes. Preserve the actual reason, not just the stage/status.
		if status >= 400 && o.event.Message == "" && len(o.event.Report.Errors) == priorErrors {
			o.event.Message = boundedLabel(message, 500)
		}
	}()
	// Pin once per HTTP/Host request or WS turn, never for an idle socket.
	pinned, releaseExecutors, ok := snapshot.PinExecutors()
	if !ok && s.routingRuntime != nil {
		// The request body may have arrived while its gateway was replaced.
		fresh, err := s.routingRuntime.CaptureGroup(int64(info.GroupID), 0)
		if err == nil && fresh.ID() == snapshot.ID() {
			if current, exists := fresh.NativeHTTP(call.path); exists && current == iface {
				pinned, releaseExecutors, ok = fresh.PinExecutors()
			}
		}
	}
	if !ok {
		code, reason := o.routingFailure(errors.New("routing generation unavailable"))
		return call.groupFailure(ctx, code, reason)
	}
	defer releaseExecutors()
	snapshot = pinned
	o.event.BundleID = snapshot.ID()
	o.event.Operation = string(iface.Operation)
	if len(body) > protocol.MaxPayloadBytes {
		return 413, "request body exceeds limit"
	}
	var fields map[string]jsontext.Value
	var conversation bridge.Conversation
	var err error
	if call.host != nil {
		// ApplyToolPolicy rewrites the map; never leak stripped tools across groups.
		fields = maps.Clone(call.host.fields)
		conversation = call.host.conversation
	} else {
		fields, err = bridge.DecodeFields(body)
		if err != nil {
			return 400, "invalid JSON request"
		}
		if fields == nil {
			fields = map[string]jsontext.Value{}
		}
	}
	var injectedModel, injectedStream jsontext.Value
	if iface.Protocol == "gemini" {
		if call.pathModel != "" && fields["model"] == nil {
			injectedModel, _ = json.Marshal(call.pathModel)
			fields["model"] = injectedModel
		}
		if call.pathStream != nil && fields["stream"] == nil {
			injectedStream, _ = json.Marshal(*call.pathStream)
			fields["stream"] = injectedStream
		}
	}
	if o.recorder != nil && o.recorder.RequestTraceEnabled() {
		o.body = body
	}
	if call.host != nil {
		body = call.host.body
	} else {
		body, conversation, err = normalizeNativeBody(iface.Protocol, body, fields, call.headers)
		if err != nil {
			return 400, err.Error()
		}
	}
	if bridge.Standard(iface) {
		var requested string
		if json.Unmarshal(fields["model"], &requested) != nil || requested == "" {
			return 400, "request requires a model and JSON object"
		}
		o.event.Model = requested
		// Keep path-injected Gemini metadata out of ApplyToolPolicy's re-marshaled body.
		if injectedModel != nil {
			delete(fields, "model")
		}
		if injectedStream != nil {
			delete(fields, "stream")
		}
		body, err = bridge.ApplyToolPolicy(body, fields, snapshot.ToolPolicy(requested, info.GroupOperationPolicies))
		if injectedModel != nil {
			fields["model"] = injectedModel
		}
		if injectedStream != nil {
			fields["stream"] = injectedStream
		}
		if errors.Is(err, bridge.ErrToolDenied) {
			o.event.Stage = "tool_policy"
			return call.groupFailure(ctx, 403, err.Error())
		}
		if err != nil {
			return 400, err.Error()
		}
	}
	model, stream, requirements, err := bridge.Inspect(fields)
	if err != nil {
		return 400, err.Error()
	}
	if len(body) > protocol.MaxPayloadBytes {
		return 413, "request body exceeds limit"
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
		return call.groupFailure(ctx, 403, "request denied by routing bundle")
	}
	o.event.Stage = "balance"
	if info.UserBalance <= 0 {
		return 402, "insufficient balance"
	}
	o.event.Stage = "admission"
	if s.scheduler == nil || s.concurrency == nil || !s.concurrency.Distributed() {
		return 503, "distributed admission unavailable"
	}
	if call.host != nil && call.host.admitted != nil {
		ctx = call.host.admitted
	} else {
		var release func()
		ctx, release, err = s.concurrency.AdmitClient(ctx, scheduler.ClientLimits{
			UserID: info.UserID, KeyID: info.KeyID,
			UserConcurrency: info.UserMaxConcurrency, KeyConcurrency: info.KeyMaxConcurrency,
			TotalRPM: info.KeyMaxRPM, NonResponsesRPM: info.KeyMaxNonResponsesRPM,
			CountNonResponses: iface.Protocol != "responses",
		})
		if errors.Is(err, scheduler.ErrConcurrencyLimit) {
			o.event.Stage = "concurrency"
			return 429, "request concurrency limit reached"
		}
		if err != nil {
			if errors.Is(err, scheduler.ErrClientRPM) {
				o.event.Stage = "rpm"
			}
			return 429, "request rate admission unavailable"
		}
		if call.host != nil {
			call.host.admitted, call.host.release = ctx, release
		} else {
			defer release()
		}
	}
	id := o.event.RequestID
	headers := nativeInputHeaders(call.headers, info, iface.Protocol)
	if call.plugin != "" && info.UserID > 0 {
		headers["x-airgate-session-scope"] = hostSessionScope(info.UserID, info.GroupID, call.plugin)
	}
	o.event.Stage = "selection"
	var affinity scheduler.RoutingAffinity
	if call.host != nil && call.host.affinity.Required() {
		affinity = call.host.affinity
		if affinity.HostGroup() != int64(info.GroupID) {
			return 403, "continuation group mismatch"
		}
	} else {
		scope := headers["x-airgate-session-scope"]
		// Keep the upstream session isolated by group. Only the automatic
		// Responses affinity lookup is independent of the next group's rank.
		if call.host != nil && iface.Protocol == "responses" {
			scope = hostSessionScope(info.UserID, 0, call.plugin)
		}
		affinity, err = s.scheduler.ResolveAffinity(ctx, scope, string(iface.Protocol), conversation.Session, conversation.Previous, conversation.NeedsPrevious)
		if call.host != nil && iface.Protocol == "responses" {
			affinity = affinity.ForHostGroup(int64(info.GroupID))
		}
	}
	if errors.Is(err, scheduler.ErrContinuationAffinityMissing) {
		return http.StatusBadRequest, "continuation not found or expired; resend the complete history without an anchor"
	}
	if err != nil {
		return http.StatusServiceUnavailable, "continuation temporarily unavailable"
	}
	resolver := &attempt.NativeResolver{Affinity: affinity, Filter: s.UpstreamFilter, Scheduler: s.scheduler, GroupID: info.GroupID, AdapterVersion: "v1", Interface: iface, InputEffort: effort, InputModel: model, InputStream: &stream, Input: protocol.RawRequest{Body: body, Headers: headers}, Requirements: &requirements}
	o.event.Stage = "execution"
	journal := s.executionJournal.WithUsage(attempt.UsageContext{
		UserEmail: info.UserEmail, Stream: stream, Endpoint: call.path, Effort: effort,
		UserAgent: call.headers.Get("User-Agent"), IPAddress: call.ip,
	})
	journal.OnSettlement = func(state string) {
		if state == "pending_reconciliation" {
			o.event.Report.NeedsReconciliation = true
		}
	}
	runner := attempt.Runner{
		Resolver: resolver,
		Controller: &attempt.Controller{Admission: &attempt.SchedulerAdmission{
			Slots:         s.concurrency,
			RPM:           nativeRPM{s.scheduler},
			Lookup:        resolver.Limits,
			CapacityQueue: s.capacityQueue,
			GroupID:       info.GroupID,
		}},
		Journal:             journal,
		CapacityQueue:       s.capacityQueue,
		CapacityWaitTimeout: time.Second,
		TransientRetryDelay: 250 * time.Millisecond,
	}
	deadline := time.Now().Add(10 * time.Minute)
	if call.host != nil {
		deadline, _ = ctx.Deadline()
		chain := &call.host.chain
		runner.HostChain, resolver.HostChain = chain, chain
		if affinity.Required() {
			chain.More = false
		}
		// Skip per-group capacity waits while another authorized group is available.
		if chain.More {
			runner.CapacityQueue = nil
		}
	}
	call.writer.Header().Set("X-AirGate-Bundle-ID", strconv.FormatInt(snapshot.ID(), 10))
	call.writer.Header().Set("X-Request-ID", id)
	sink := &nativeHTTPSink{writer: call.writer, stream: stream, model: plan.RequestedModel, resolver: resolver}
	result, err := runner.Run(ctx, plan, attempt.RunRequest{HostPlugin: call.plugin, OriginName: call.originName, RequestID: id, UserID: int64(info.UserID), APIKeyID: int64(info.KeyID), GroupID: int64(info.GroupID), SellRate: strconv.FormatFloat(info.SellRate, 'f', -1, 64), Deadline: deadline, MaxAttempts: 32, MaxRepairs: 31}, sink, &o.event.Report)
	if runner.HostChain != nil && runner.HostChain.Next {
		if resolver.BridgeError == nil && !attempt.UnsupportedParameter(result) && !sink.Committed() {
			return http.StatusTooManyRequests, http.StatusText(http.StatusTooManyRequests)
		}
		runner.HostChain.Next = false
	}
	if sink.delivered {
		if bindErr := resolver.Delivered(ctx, sink.anchor.ID()); bindErr != nil {
			slog.WarnContext(ctx, "native_affinity_write_failed", "request_id", id)
		}
	}
	// A missing continuation anchor or unsupported protocol is not a model outage.
	if affinity.Required() || resolver.BridgeError != nil {
		o.event.Report.NoUpstream = false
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
		return o.classifyNativeFailure(result, err, resolver.BridgeError)
	} else {
		slog.InfoContext(ctx, "native_execution_completed", "request_id", id, "bundle_id", snapshot.ID(), "group_id", info.GroupID, "protocol", iface.Protocol, "requested_model", model)
	}
	return 0, ""
}

func nativeSessionScope(user, key, group int) string {
	scope := sha256.Sum256([]byte(strconv.Itoa(user) + ":" + strconv.Itoa(key) + ":" + strconv.Itoa(group)))
	return hex.EncodeToString(scope[:])
}

func hostSessionScope(user, group int, plugin string) string {
	scope := sha256.Sum256([]byte(nativeSessionScope(user, 0, group) + "\x00" + plugin))
	return hex.EncodeToString(scope[:])
}

func nativeInputHeaders(src http.Header, info *auth.APIKeyInfo, id protocol.ID) map[string]string {
	headers := map[string]string{}
	names := []string{"anthropic-version", "anthropic-beta", "openai-beta"}
	if id == "responses" {
		names = append(names, "x-openai-internal-codex-responses-lite", "x-codex-beta-features", "originator", "session-id", "session_id", "x-session-id", "conversation-id", "conversation_id", "x-codex-turn-metadata")
	}
	if info.UserID > 0 {
		headers["x-airgate-session-scope"] = nativeSessionScope(info.UserID, info.KeyID, info.GroupID)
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

func (o *nativeObservation) classifyNativeFailure(result execution.Result, err, bridgeErr error) (int, string) {
	if errors.Is(err, attempt.ErrNoCandidate) {
		switch {
		case attempt.UnsupportedParameter(result):
			return http.StatusBadRequest, result.Failure.Message
		case bridgeErr != nil && result.Failure == nil:
			return http.StatusBadRequest, bridgeErr.Error()
		default:
			return o.capacityFailure("no eligible upstream credential for this route")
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

type nativeHTTPSink struct {
	resolver    *attempt.NativeResolver
	selectionID uint64
	bridge      *bridge.Response
	writer      nativeWriter
	stream      bool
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
	if len(chunk) > protocol.MaxPayloadBytes-len(s.pending) {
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
	if len(data) > protocol.MaxPayloadBytes {
		return errors.New("native JSON exceeds limit")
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
	for len(remaining) > 0 {
		end := sseFrameEnd(remaining, scan)
		if end > protocol.MaxPayloadBytes || end < 0 && len(remaining) > protocol.MaxPayloadBytes {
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
		if len(data) > protocol.MaxPayloadBytes-len(s.terminal) {
			return errors.New("native SSE output exceeds limit")
		}
		if terminal || len(s.terminal) != 0 {
			s.terminal = append(s.terminal, data...)
			continue
		}
		if err := s.write(data); err != nil {
			return err
		}
	}
	return nil
}
