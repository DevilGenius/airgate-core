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

	"github.com/DevilGenius/airgate-core/internal/attempt"
	"github.com/DevilGenius/airgate-core/internal/auth"
	"github.com/DevilGenius/airgate-core/internal/generation"
	"github.com/DevilGenius/airgate-core/internal/routingbundle"
	"github.com/DevilGenius/airgate-core/internal/scheduler"
	"github.com/DevilGenius/airgate-core/internal/server/middleware"
	"github.com/DevilGenius/airgate-sdk/execution"
	"github.com/DevilGenius/airgate-sdk/protocol"
	"github.com/gin-gonic/gin"
)

type nativeRPM struct{ *scheduler.Scheduler }

func (r nativeRPM) TryIncrementRPM(ctx context.Context, id, max int, reservation ...*scheduler.RPMReservation) (bool, error) {
	return r.TryIncrementRPMWithError(ctx, id, max, reservation...)
}

func nativeHTTPError(c *gin.Context, status int, message string) {
	if !c.Writer.Written() {
		c.JSON(status, gin.H{"error": gin.H{"type": "routing_error", "message": message}})
	}
}

func (s *Server) handleNativeGeneration(c *gin.Context) {
	value, _ := c.Get(middleware.CtxKeyKeyInfo)
	info, ok := value.(*auth.APIKeyInfo)
	if !ok || s.routingRuntime == nil || s.routingCatalog == nil {
		nativeHTTPError(c, 503, "routing runtime unavailable")
		return
	}
	snapshot, err := s.routingRuntime.CaptureGroup(int64(info.GroupID), 0)
	if err != nil {
		status := 503
		if errors.Is(err, routingbundle.ErrDenied) {
			status = 403
		}
		nativeHTTPError(c, status, "group has no available published routing bundle")
		return
	}
	if c.Request.Method == http.MethodGet && c.Request.URL.Path == "/v1/models" {
		data := []gin.H{}
		for _, model := range snapshot.NativeModels() {
			data = append(data, gin.H{"id": model, "object": "model", "owned_by": "airgate"})
		}
		c.JSON(200, gin.H{"object": "list", "data": data})
		return
	}
	iface, exists := snapshot.NativeHTTP(c.Request.URL.Path)
	if !exists {
		nativeHTTPError(c, 404, "native protocol endpoint not registered")
		return
	}
	if c.Request.Method != http.MethodPost {
		c.Header("Allow", "POST")
		nativeHTTPError(c, 405, "method not allowed")
		return
	}
	body, err := io.ReadAll(http.MaxBytesReader(c.Writer, c.Request.Body, 16<<20))
	if err != nil {
		nativeHTTPError(c, 413, "request body exceeds limit")
		return
	}
	var fields map[string]json.RawMessage
	if json.Unmarshal(body, &fields) != nil {
		nativeHTTPError(c, 400, "invalid JSON request")
		return
	}
	body, err = generation.Normalize(iface.Protocol, body, fields)
	if err != nil {
		nativeHTTPError(c, 400, err.Error())
		return
	}
	model, stream, requirements, err := inspectNativeJSON(fields)
	if err != nil {
		nativeHTTPError(c, 400, err.Error())
		return
	}
	effort, err := nativeEffort(fields, iface.Protocol)
	if err != nil {
		nativeHTTPError(c, 400, err.Error())
		return
	}
	route := routingbundle.Request{Model: model, Protocol: iface.Protocol, Operation: iface.Operation, Method: c.Request.Method, Path: c.Request.URL.Path, Effort: effort}
	plan, err := snapshot.Resolve(route)
	if err != nil {
		nativeHTTPError(c, 403, "request denied by routing bundle")
		return
	}
	if info.UserBalance <= 0 {
		nativeHTTPError(c, 402, "insufficient balance")
		return
	}
	if plan.MinEffort != "" && plan.MinEffort != effort {
		body, err = applyNativeEffort(body, iface.Protocol, plan.MinEffort)
		if err != nil {
			nativeHTTPError(c, 403, err.Error())
			return
		}
	}
	if s.scheduler == nil || s.concurrency == nil || !s.concurrency.Distributed() {
		nativeHTTPError(c, 503, "distributed admission unavailable")
		return
	}
	ctx := c.Request.Context()
	allowed, err := s.scheduler.AllowAPIKeyRPM(ctx, info.KeyID, info.KeyMaxRPM, info.KeyMaxNonResponsesRPM, iface.Protocol != "responses")
	if err != nil || !allowed {
		nativeHTTPError(c, 429, "request rate admission unavailable")
		return
	}
	id := rand.Text()
	ctx, release, err := s.acquireNativeRoot(ctx, info, id)
	if err != nil {
		nativeHTTPError(c, 429, "request concurrency limit reached")
		return
	}
	defer release()
	headers := map[string]string{}
	for _, name := range []string{"anthropic-version", "anthropic-beta", "openai-beta"} {
		if value := c.GetHeader(name); value != "" {
			headers[name] = value
		}
	}
	resolver := &attempt.NativeResolver{Filter: s.UpstreamFilter, Snapshot: snapshot, Scheduler: s.scheduler, GroupID: info.GroupID, AdapterVersion: "v1", Interface: iface, Input: protocol.RawRequest{Body: body, Headers: headers}, Requirements: &requirements}
	runner := attempt.Runner{Resolver: resolver, Observe: resolver.Observe,
		Controller: &attempt.Controller{Admission: &attempt.SchedulerAdmission{Slots: s.concurrency, RPM: nativeRPM{s.scheduler}, Lookup: resolver.Limits}},
		Journal: &attempt.SQLJournal{DB: s.routingCatalog.DB, Recorder: s.recorder, LogContext: attempt.UsageContext{
			UserEmail: info.UserEmail, Stream: stream, Endpoint: c.Request.URL.Path, Effort: plan.MinEffort,
			UserAgent: c.Request.UserAgent(), IPAddress: c.ClientIP(),
		}}}
	c.Header("X-AirGate-Bundle-ID", strconv.FormatInt(snapshot.ID(), 10))
	c.Header("X-Request-ID", id)
	sink := &nativeHTTPSink{writer: c.Writer, stream: stream, model: plan.RequestedModel, resolver: resolver}
	result, err := runner.Run(ctx, plan, attempt.RunRequest{RequestID: id, UserID: int64(info.UserID), APIKeyID: int64(info.KeyID), GroupID: int64(info.GroupID), SellRate: strconv.FormatFloat(info.SellRate, 'f', -1, 64), Deadline: time.Now().Add(10 * time.Minute), MaxAttempts: 32, MaxRepairs: 31}, sink)
	if errors.Is(err, attempt.ErrPendingSettlement) {
		slog.WarnContext(ctx, "native_usage_pending_reconciliation", "request_id", id, "bundle_id", snapshot.ID(), "group_id", info.GroupID, "requested_model", model, "error", err)
	} else if err != nil {
		slog.ErrorContext(ctx, "native_execution_failed", "request_id", id, "bundle_id", snapshot.ID(), "group_id", info.GroupID, "requested_model", model, "output_limit_set", requirements.MaxOutputTokens != nil, "error", err)
		writeNativeFailure(c, result, err, resolver.BridgeError)
	} else {
		slog.InfoContext(ctx, "native_execution_completed", "request_id", id, "bundle_id", snapshot.ID(), "group_id", info.GroupID, "protocol", iface.Protocol, "requested_model", model)
	}
}

func writeNativeFailure(c *gin.Context, result execution.Result, err, bridgeErr error) {
	if errors.Is(err, attempt.ErrNoCandidate) {
		switch {
		case attempt.UnsupportedParameter(result):
			nativeHTTPError(c, http.StatusBadRequest, result.Failure.Message)
		case bridgeErr != nil && result.Failure == nil:
			nativeHTTPError(c, http.StatusBadRequest, bridgeErr.Error())
		default:
			nativeHTTPError(c, http.StatusServiceUnavailable, "no eligible upstream credential for this route")
		}
		return
	}
	if result.Failure != nil && result.Failure.Class == execution.InvalidRequest && (result.Evidence == execution.NotSent || result.Evidence == execution.Rejected) {
		nativeHTTPError(c, http.StatusBadRequest, result.Failure.Message)
		return
	}
	nativeHTTPError(c, http.StatusBadGateway, "native execution failed; inspect request diagnostics")
}

func nativeEffort(fields map[string]json.RawMessage, id protocol.ID) (string, error) {
	var value string
	var err error
	switch id {
	case "responses", "messages":
		key := "reasoning"
		if id == "messages" {
			key = "output_config"
		}
		if raw := fields[key]; raw != nil {
			var opts struct {
				Effort string `json:"effort"`
			}
			err = json.Unmarshal(raw, &opts)
			value = opts.Effort
		}
	case "chat":
		if raw := fields["reasoning_effort"]; raw != nil {
			err = json.Unmarshal(raw, &value)
		}
	}
	if err != nil {
		return "", errors.New("invalid reasoning options")
	}
	if routingbundle.EffortLevel(value) < 0 {
		return "", errors.New("unknown reasoning effort")
	}
	return value, nil
}
func applyNativeEffort(body []byte, id protocol.ID, effort string) ([]byte, error) {
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(body, &fields); err != nil {
		return nil, err
	}
	value, _ := json.Marshal(effort)
	switch id {
	case "responses", "messages":
		key := "reasoning"
		if id == "messages" {
			key = "output_config"
		}
		reasoning := map[string]json.RawMessage{}
		if raw := fields[key]; len(raw) > 0 && string(raw) != "null" {
			if err := json.Unmarshal(raw, &reasoning); err != nil {
				return nil, err
			}
		}
		reasoning["effort"] = value
		fields[key], _ = json.Marshal(reasoning)
	case "chat":
		fields["reasoning_effort"] = value
	default:
		return nil, errors.New("native interface cannot enforce requested reasoning floor")
	}
	return json.Marshal(fields)
}

func (s *Server) acquireNativeRoot(ctx context.Context, info *auth.APIKeyInfo, id string) (context.Context, func(), error) {
	ttl := scheduler.SlotTTL(0)
	if err := s.concurrency.AcquireUserSlot(ctx, info.UserID, id, info.UserMaxConcurrency, ttl); err != nil {
		return ctx, nil, err
	}
	release := func() {
		cleanup, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		defer cancel()
		s.concurrency.ReleaseAPIKeySlot(cleanup, info.KeyID, id)
		s.concurrency.ReleaseUserSlot(cleanup, info.UserID, id)
	}
	if err := s.concurrency.AcquireAPIKeySlot(ctx, info.KeyID, id, info.KeyMaxConcurrency, ttl); err != nil {
		release()
		return ctx, nil, err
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

func inspectNativeJSON(fields map[string]json.RawMessage) (string, bool, protocol.Requirements, error) {
	var model string
	var stream bool
	r := protocol.Requirements{}
	if fields == nil || json.Unmarshal(fields["model"], &model) != nil || model == "" {
		return "", false, r, errors.New("request requires a model and JSON object")
	}
	if v, ok := fields["stream"]; ok && json.Unmarshal(v, &stream) != nil {
		return "", false, r, errors.New("invalid stream flag")
	}
	for _, key := range []string{"max_tokens", "max_completion_tokens", "max_output_tokens"} {
		if v, ok := fields[key]; ok && !bytes.Equal(bytes.TrimSpace(v), []byte("null")) {
			var n int64
			if json.Unmarshal(v, &n) != nil || n <= 0 {
				return "", false, r, errors.New("output token limit must be a positive integer")
			}
			r.MaxOutputTokens = &n
		}
	}
	// Preserve unknown protocol fields. They are not automatically semantic
	// extensions and must not be stripped or rejected by a shared whitelist.
	for _, field := range []struct{ key, feature string }{{"tools", "tools"}, {"tool_choice", "tool_choice"}, {"parallel_tool_calls", "parallel_tools"}, {"service_tier", "service_tier"}} {
		if v, ok := fields[field.key]; ok && !bytes.Equal(v, []byte("null")) {
			r.Features = append(r.Features, field.feature)
		}
	}
	return model, stream, r, nil
}

type nativeHTTPSink struct {
	resolver *attempt.NativeResolver
	bridge   *generation.Response
	writer   gin.ResponseWriter
	stream   bool
	model    string
	pending  []byte
	terminal []byte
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
	if s.resolver != nil && s.bridge == nil && s.resolver.Upstream != s.resolver.Interface.Protocol {
		s.bridge = &generation.Response{From: s.resolver.Upstream, To: s.resolver.Interface.Protocol, Model: s.model}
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
			data, err = rewriteNativeModel(s.pending, s.model)
		}
		if err != nil {
			return err
		}
		s.pending = nil
		s.terminal = data
		return nil
	}
	s.pending = append(s.pending, out.Native.Data...)
	if len(s.pending) > 4<<20 {
		return errors.New("native SSE frame exceeds limit")
	}
	for {
		end, width := bytes.Index(s.pending, []byte("\n\n")), 2
		if crlf := bytes.Index(s.pending, []byte("\r\n\r\n")); crlf >= 0 && (end < 0 || crlf < end) {
			end, width = crlf, 4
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
			data, terminal, err = rewriteNativeSSE(frame, s.model)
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

func rewriteNativeModel(data []byte, model string) ([]byte, error) {
	var object map[string]json.RawMessage
	if err := json.Unmarshal(data, &object); err != nil || object == nil {
		return nil, errors.New("invalid native response object")
	}
	return rewriteModelFields(object, model)
}

func rewriteModelFields(object map[string]json.RawMessage, model string) ([]byte, error) {
	if _, exists := object["model"]; exists {
		object["model"], _ = json.Marshal(model)
	}
	for _, key := range []string{"response", "message"} {
		if nested := object[key]; len(nested) > 0 && nested[0] == '{' {
			patched, err := rewriteNativeModel(nested, model)
			if err != nil {
				return nil, err
			}
			object[key] = patched
		}
	}
	return json.Marshal(object)
}

func rewriteNativeSSE(frame []byte, model string) ([]byte, bool, error) {
	lines := bytes.Split(frame, []byte("\n"))
	var payload [][]byte
	first := -1
	for i, line := range lines {
		if bytes.HasPrefix(line, []byte("data:")) {
			if first < 0 {
				first = i
			}
			payload = append(payload, bytes.TrimSpace(line[5:]))
			lines[i] = nil
		}
	}
	if first < 0 {
		return frame, false, nil
	}
	data := bytes.Join(payload, []byte("\n"))
	if bytes.Equal(data, []byte("[DONE]")) {
		return frame, true, nil
	}
	var object map[string]json.RawMessage
	if err := json.Unmarshal(data, &object); err != nil || object == nil {
		return nil, false, errors.New("invalid native SSE event")
	}
	patched, err := rewriteModelFields(object, model)
	if err != nil {
		return nil, false, err
	}
	var kind string
	if raw := object["type"]; len(raw) > 0 {
		_ = json.Unmarshal(raw, &kind)
	}
	terminal := kind == "response.completed" || kind == "response.incomplete" || kind == "message_stop"
	if choices := object["choices"]; len(choices) > 0 && bytes.Contains(choices, []byte("finish_reason")) {
		var items []struct {
			Reason string `json:"finish_reason"`
		}
		if json.Unmarshal(choices, &items) == nil {
			for _, choice := range items {
				terminal = terminal || choice.Reason != ""
			}
		}
	}
	lines[first] = append([]byte("data: "), patched...)
	var result bytes.Buffer
	for i, line := range lines {
		if line == nil {
			continue
		}
		result.Write(line)
		if i < len(lines)-1 {
			result.WriteByte('\n')
		}
	}
	return result.Bytes(), terminal, nil
}
