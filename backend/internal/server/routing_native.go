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
	model, stream, requirements, err := inspectNativeJSON(body)
	if err != nil {
		nativeHTTPError(c, 400, err.Error())
		return
	}
	effort, err := nativeEffort(body, iface.Protocol)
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
	resolver := &attempt.NativeResolver{Snapshot: snapshot, Scheduler: s.scheduler, GroupID: info.GroupID, AdapterVersion: "v1", Interface: iface, Input: protocol.RawRequest{Body: body, Headers: headers}, Requirements: &requirements}
	runner := attempt.Runner{Resolver: resolver,
		Controller: &attempt.Controller{Admission: &attempt.SchedulerAdmission{Slots: s.concurrency, RPM: nativeRPM{s.scheduler}, Lookup: resolver.Limits}},
		Journal:    &attempt.SQLJournal{DB: s.routingCatalog.DB}}
	c.Header("X-AirGate-Bundle-ID", strconv.FormatInt(snapshot.ID(), 10))
	c.Header("X-Request-ID", id)
	sink := &nativeHTTPSink{writer: c.Writer, stream: stream, model: plan.RequestedModel}
	result, err := runner.Run(ctx, plan, attempt.RunRequest{RequestID: id, UserID: int64(info.UserID), APIKeyID: int64(info.KeyID), GroupID: int64(info.GroupID), SellRate: strconv.FormatFloat(info.SellRate, 'f', -1, 64), Deadline: time.Now().Add(10 * time.Minute), MaxAttempts: 32, MaxRepairs: 31}, sink)
	if err != nil {
		slog.ErrorContext(ctx, "native_execution_failed", "request_id", id, "bundle_id", snapshot.ID(), "error", err)
		if errors.Is(err, attempt.ErrNoCandidate) {
			nativeHTTPError(c, 503, "no eligible upstream credential for this route")
		} else if result.Failure != nil && result.Failure.Class == execution.InvalidRequest && (result.Evidence == execution.NotSent || result.Evidence == execution.Rejected) {
			nativeHTTPError(c, 400, result.Failure.Message)
		} else {
			nativeHTTPError(c, 502, "native execution failed; inspect request diagnostics")
		}
	} else {
		slog.InfoContext(ctx, "native_execution_completed", "request_id", id, "bundle_id", snapshot.ID(), "group_id", info.GroupID, "protocol", iface.Protocol, "requested_model", model)
	}
}

func nativeEffort(body []byte, id protocol.ID) (string, error) {
	var fields struct {
		Reasoning struct {
			Effort string `json:"effort"`
		} `json:"reasoning"`
		Effort string `json:"reasoning_effort"`
	}
	if id != "responses" && id != "chat" {
		return "", nil
	}
	if err := json.Unmarshal(body, &fields); err != nil {
		return "", errors.New("invalid reasoning options")
	}
	value := fields.Effort
	if id == "responses" {
		value = fields.Reasoning.Effort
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
	case "responses":
		reasoning := map[string]json.RawMessage{}
		if raw := fields["reasoning"]; len(raw) > 0 && string(raw) != "null" {
			if err := json.Unmarshal(raw, &reasoning); err != nil {
				return nil, err
			}
		}
		reasoning["effort"] = value
		fields["reasoning"], _ = json.Marshal(reasoning)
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

func inspectNativeJSON(body []byte) (string, bool, protocol.Requirements, error) {
	var fields map[string]json.RawMessage
	var model string
	var stream bool
	r := protocol.Requirements{}
	if json.Unmarshal(body, &fields) != nil || fields == nil || json.Unmarshal(fields["model"], &model) != nil || model == "" {
		return "", false, r, errors.New("request requires a model and JSON object")
	}
	if v, ok := fields["stream"]; ok && json.Unmarshal(v, &stream) != nil {
		return "", false, r, errors.New("invalid stream flag")
	}
	for _, key := range []string{"max_tokens", "max_completion_tokens", "max_output_tokens"} {
		if v, ok := fields[key]; ok {
			var n int64
			if json.Unmarshal(v, &n) != nil || n < 0 {
				return "", false, r, errors.New("invalid output token limit")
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
	writer  gin.ResponseWriter
	stream  bool
	model   string
	pending []byte
}

func (s *nativeHTTPSink) Committed() bool { return s.writer.Written() }
func (s *nativeHTTPSink) Complete() error {
	if len(s.pending) != 0 || !s.Committed() {
		return errors.New("native response incomplete")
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
		data, err := rewriteNativeModel(s.pending, s.model)
		if err != nil {
			return err
		}
		s.pending = nil
		s.writer.Header().Set("Content-Type", "application/json")
		s.writer.WriteHeader(http.StatusOK)
		_, err = s.writer.Write(data)
		return err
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
		data, err := rewriteNativeSSE(frame, s.model)
		if err != nil {
			return err
		}
		s.writer.Header().Set("Content-Type", "text/event-stream")
		s.writer.Header().Set("Cache-Control", "no-cache")
		s.writer.WriteHeader(http.StatusOK)
		if _, err := s.writer.Write(data); err != nil {
			return err
		}
		s.writer.Flush()
		s.pending = s.pending[end+width:]
	}
}

func rewriteNativeModel(data []byte, model string) ([]byte, error) {
	var object map[string]json.RawMessage
	if err := json.Unmarshal(data, &object); err != nil || object == nil {
		return nil, errors.New("invalid native response object")
	}
	encoded, _ := json.Marshal(model)
	if _, exists := object["model"]; exists {
		object["model"] = encoded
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

func rewriteNativeSSE(frame []byte, model string) ([]byte, error) {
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
		return frame, nil
	}
	data := bytes.Join(payload, []byte("\n"))
	if bytes.Equal(data, []byte("[DONE]")) {
		return frame, nil
	}
	patched, err := rewriteNativeModel(data, model)
	if err != nil {
		return nil, err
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
	return result.Bytes(), nil
}
