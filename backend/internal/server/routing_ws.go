package server

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/json/jsontext"
	"encoding/json/v2"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"runtime/debug"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/gorilla/websocket"

	"github.com/DevilGenius/airgate-core/internal/auth"
	rm "github.com/DevilGenius/airgate-core/internal/requestmonitoring"
	"github.com/DevilGenius/airgate-core/internal/routingbundle"
	"github.com/DevilGenius/airgate-sdk/protocol"
	sdk "github.com/DevilGenius/airgate-sdk/sdkgo"
)

const (
	nativeWSIdleReadTimeout  = 5 * time.Minute
	nativeWSWriteTimeout     = 30 * time.Second
	nativeWSControlTimeout   = 10 * time.Second
	nativeWSPingInterval     = 30 * time.Second
	nativeWSMaxWarmups       = 16
	nativeWSTurnWaitOnCancel = 5 * time.Second
)

var nativeWSUpgrader = websocket.Upgrader{
	ReadBufferSize:  16 << 10,
	WriteBufferSize: 16 << 10,
	CheckOrigin:     func(*http.Request) bool { return true },
}

func isWebSocketUpgrade(req *http.Request) bool {
	if req == nil || req.Method != http.MethodGet {
		return false
	}
	if !strings.EqualFold(strings.TrimSpace(req.Header.Get("Upgrade")), "websocket") {
		return false
	}
	return strings.Contains(strings.ToLower(req.Header.Get("Connection")), "upgrade")
}

func extractWSAPIKey(headers http.Header) string {
	if h := headers.Get("Authorization"); h != "" {
		if parts := strings.SplitN(h, " ", 2); len(parts) == 2 && strings.EqualFold(parts[0], "Bearer") {
			return strings.TrimSpace(parts[1])
		}
	}
	if key := strings.TrimSpace(headers.Get("x-api-key")); key != "" {
		return key
	}
	return ""
}

type nativeWSWarmup struct {
	model        string
	instructions jsontext.Value
	tools        jsontext.Value
	input        jsontext.Value
	fields       map[string]jsontext.Value
}

type nativeWSSession struct {
	server     *Server
	conn       *websocket.Conn
	info       *auth.APIKeyInfo
	rawKey     string
	snapshot   *routingbundle.Snapshot
	iface      protocol.Interface
	path       string
	ip         string
	headers    http.Header
	writeMu    sync.Mutex
	turnMu     sync.Mutex
	turnCancel context.CancelFunc
	turnActive bool
	warmups    map[string]nativeWSWarmup
	warmupKeys []string
}

func (s *Server) handleNativeWebSocket(c *gin.Context, info *auth.APIKeyInfo, snapshot *routingbundle.Snapshot, iface protocol.Interface, lookupPath string) int {
	respHeaders := http.Header{}
	if reqID := c.Writer.Header().Get(sdk.HeaderRequestID); reqID != "" {
		respHeaders.Set(sdk.HeaderRequestID, reqID)
	}
	if snapshot != nil {
		respHeaders.Set("X-AirGate-Bundle-ID", strconv.FormatInt(snapshot.ID(), 10))
	}
	c.Status(http.StatusSwitchingProtocols)
	conn, err := nativeWSUpgrader.Upgrade(c.Writer, c.Request, respHeaders)
	if err != nil {
		slog.Warn("native_ws_upgrade_failed", "path", lookupPath, "error", err)
		return http.StatusBadRequest
	}
	defer func() { _ = conn.Close() }()

	sess := &nativeWSSession{
		server:   s,
		conn:     conn,
		info:     info,
		rawKey:   extractWSAPIKey(c.Request.Header),
		snapshot: snapshot,
		iface:    iface,
		path:     lookupPath,
		ip:       c.ClientIP(),
		headers:  c.Request.Header.Clone(),
		warmups:  make(map[string]nativeWSWarmup),
	}
	sess.serve(c.Request.Context())
	return http.StatusSwitchingProtocols
}

func (sess *nativeWSSession) serve(parentCtx context.Context) {
	connCtx, connCancel := context.WithCancel(parentCtx)
	defer connCancel()

	sess.conn.SetReadLimit(protocol.MaxPayloadBytes)
	_ = sess.conn.SetReadDeadline(time.Now().Add(nativeWSIdleReadTimeout))
	sess.conn.SetPongHandler(func(string) error {
		return sess.conn.SetReadDeadline(time.Now().Add(nativeWSIdleReadTimeout))
	})
	sess.conn.SetPingHandler(func(appData string) error {
		_ = sess.conn.SetReadDeadline(time.Now().Add(nativeWSIdleReadTimeout))
		return sess.writeControl(websocket.PongMessage, []byte(appData))
	})

	pingDone := make(chan struct{})
	go func() {
		defer close(pingDone)
		ticker := time.NewTicker(nativeWSPingInterval)
		defer ticker.Stop()
		for {
			select {
			case <-connCtx.Done():
				return
			case <-ticker.C:
				if err := sess.writeControl(websocket.PingMessage, nil); err != nil {
					connCancel()
					return
				}
			}
		}
	}()

	var turnWG sync.WaitGroup
	defer func() {
		connCancel()
		sess.cancelActiveTurn()
		done := make(chan struct{})
		go func() {
			turnWG.Wait()
			close(done)
		}()
		select {
		case <-done:
		case <-time.After(nativeWSTurnWaitOnCancel):
		}
		<-pingDone
	}()

	for {
		msgType, payload, err := sess.conn.ReadMessage()
		if err != nil {
			return
		}
		_ = sess.conn.SetReadDeadline(time.Now().Add(nativeWSIdleReadTimeout))
		if msgType != websocket.TextMessage && msgType != websocket.BinaryMessage {
			continue
		}
		msgTypeName, fields, parseErr := parseWSClientFrame(payload)
		if parseErr != nil {
			_ = sess.writeError(http.StatusBadRequest, parseErr.Error())
			continue
		}
		switch msgTypeName {
		case "response.interrupt":
			sess.cancelActiveTurn()
		case "response.create":
			if !sess.tryStartTurn(connCtx, fields, &turnWG) {
				_ = sess.writeError(http.StatusConflict, "a response is already in progress on this connection")
			}
		default:
			_ = sess.writeError(http.StatusBadRequest, "Responses WebSocket messages must have type response.create.")
		}
	}
}

func (sess *nativeWSSession) tryStartTurn(connCtx context.Context, fields map[string]jsontext.Value, wg *sync.WaitGroup) bool {
	sess.turnMu.Lock()
	if sess.turnActive {
		sess.turnMu.Unlock()
		return false
	}
	turnCtx, cancel := context.WithCancel(connCtx)
	sess.turnActive = true
	sess.turnCancel = cancel
	sess.turnMu.Unlock()

	wg.Add(1)
	go func() {
		defer wg.Done()
		defer func() {
			cancel()
			sess.turnMu.Lock()
			sess.turnActive = false
			sess.turnCancel = nil
			sess.turnMu.Unlock()
		}()
		sess.runTurn(turnCtx, fields)
	}()
	return true
}

func (sess *nativeWSSession) cancelActiveTurn() {
	sess.turnMu.Lock()
	cancel := sess.turnCancel
	sess.turnMu.Unlock()
	if cancel != nil {
		cancel()
	}
}

func (sess *nativeWSSession) runTurn(ctx context.Context, fields map[string]jsontext.Value) {
	// The HTTP recovery middleware cannot catch panics in this goroutine.
	// Keep warmups out of request monitoring unless they panic.
	var o nativeObservation
	var status int
	defer func() {
		if recover() != nil {
			if o.event.RequestID == "" {
				o = sess.server.observeNative(rm.SourceHTTP, "WS", sess.path)
				o.event.Stage = "parse"
			}
			if sess.info != nil {
				o.principal(sess.info)
			}
			status = http.StatusInternalServerError
			o.event.Message = "internal server error"
			o.event.Report.FailureClass = "ws_turn_panic"
			slog.ErrorContext(ctx, "native_ws_turn_panic", "request_id", o.event.RequestID,
				"stage", o.event.Stage, "stack", string(debug.Stack()))
			// Preserve the internal failure even if the client disconnected.
			o.event.WireStatus = status
			o.finish(context.WithoutCancel(ctx), status)
			if ctx.Err() == nil {
				_ = sess.writeError(status, o.event.Message)
			}
			return
		}
		if status != 0 {
			o.event.WireStatus = status
			o.finish(ctx, status)
		}
	}()
	delete(fields, "type")

	// Handle Codex WebSocket v2 prewarm ("generate": false) locally so every
	// upstream provider (OAuth, API Key, Claude, Gemini, Kiro) works without
	// rejecting unknown "generate" parameters or orphaned warmup IDs.
	if rawGen, ok := fields["generate"]; ok {
		var generate bool
		if err := json.Unmarshal(rawGen, &generate); err != nil {
			_ = sess.writeError(http.StatusBadRequest, "invalid generate flag")
			return
		}
		delete(fields, "generate")
		if !generate {
			sess.handleWarmup(fields)
			return
		}
	}

	sess.mergeWarmupIfNeeded(fields)
	fields["stream"] = jsontext.Value(`true`)

	body, err := json.Marshal(fields)
	if err != nil {
		_ = sess.writeError(http.StatusBadRequest, "invalid JSON request")
		return
	}

	o = sess.server.observeNative(rm.SourceHTTP, "WS", sess.path)
	ctx = sdk.WithRequestID(ctx, o.event.RequestID)

	info, snapshot, authStatus, authMsg := sess.refreshTurnState(ctx)
	if authStatus != 0 {
		status = authStatus
		o.event.Stage = "auth"
		o.event.Message = boundedLabel(authMsg, 500)
		_ = sess.writeError(authStatus, authMsg)
		return
	}

	iface, exists := snapshot.NativeHTTP(sess.path)
	if !exists {
		status = http.StatusNotFound
		o.event.Stage = "interface"
		o.event.Message = "native protocol endpoint not registered"
		_ = sess.writeError(status, o.event.Message)
		return
	}

	writer := newNativeWSWriter(sess)
	call := nativeCall{
		info:     info,
		snapshot: snapshot,
		iface:    iface,
		path:     sess.path,
		headers:  sess.headers,
		ip:       sess.ip,
		writer:   writer,
	}
	code, message := sess.server.executeNative(ctx, &o, call, body)
	if code == 0 {
		status = http.StatusOK
		return
	}
	status = code
	if ctx.Err() != nil {
		return
	}
	_ = sess.writeError(code, message)
}

func (sess *nativeWSSession) refreshTurnState(ctx context.Context) (*auth.APIKeyInfo, *routingbundle.Snapshot, int, string) {
	info := sess.info
	if sess.server.db != nil && sess.rawKey != "" {
		fresh, err := auth.ValidateAPIKey(ctx, sess.server.db, sess.rawKey)
		if err != nil {
			switch err {
			case auth.ErrAPIKeyQuota:
				return nil, nil, http.StatusPaymentRequired, err.Error()
			case auth.ErrAPIKeyGroupUnbound:
				return nil, nil, http.StatusForbidden, err.Error()
			case auth.ErrInvalidAPIKey, auth.ErrAPIKeyExpired:
				return nil, nil, http.StatusUnauthorized, err.Error()
			default:
				return nil, nil, http.StatusServiceUnavailable, err.Error()
			}
		}
		info = fresh
		sess.info = fresh
	}
	snapshot := sess.snapshot
	if sess.server.routingRuntime != nil {
		freshSnapshot, err := sess.server.routingRuntime.CaptureGroup(int64(info.GroupID), 0)
		if err != nil {
			status := http.StatusServiceUnavailable
			if errors.Is(err, routingbundle.ErrDenied) {
				status = http.StatusForbidden
			}
			return nil, nil, status, "group has no available published routing bundle"
		}
		snapshot = freshSnapshot
		sess.snapshot = freshSnapshot
	}
	if snapshot == nil {
		return nil, nil, http.StatusServiceUnavailable, "routing runtime unavailable"
	}
	return info, snapshot, 0, ""
}

func (sess *nativeWSSession) storeWarmup(id string, warmup nativeWSWarmup) {
	sess.turnMu.Lock()
	defer sess.turnMu.Unlock()
	if len(sess.warmupKeys) >= nativeWSMaxWarmups {
		oldest := sess.warmupKeys[0]
		sess.warmupKeys = sess.warmupKeys[1:]
		delete(sess.warmups, oldest)
	}
	sess.warmups[id] = warmup
	sess.warmupKeys = append(sess.warmupKeys, id)
}

func (sess *nativeWSSession) handleWarmup(fields map[string]jsontext.Value) {
	var model string
	_ = json.Unmarshal(fields["model"], &model)
	warmupID := "resp_ws_" + rand.Text()

	saved := make(map[string]jsontext.Value, len(fields))
	for k, v := range fields {
		saved[k] = bytes.Clone(v)
	}
	w := nativeWSWarmup{
		model:        model,
		instructions: bytes.Clone(fields["instructions"]),
		tools:        bytes.Clone(fields["tools"]),
		input:        bytes.Clone(fields["input"]),
		fields:       saved,
	}
	sess.storeWarmup(warmupID, w)

	created, _ := json.Marshal(map[string]any{
		"type": "response.created",
		"response": map[string]any{
			"id":     warmupID,
			"object": "response",
			"status": "in_progress",
			"model":  model,
			"output": []any{},
		},
	})
	completed, _ := json.Marshal(map[string]any{
		"type": "response.completed",
		"response": map[string]any{
			"id":     warmupID,
			"object": "response",
			"status": "completed",
			"model":  model,
			"output": []any{},
			"usage": map[string]any{
				"input_tokens":  0,
				"output_tokens": 0,
				"total_tokens":  0,
			},
		},
	})
	if err := sess.writeText(created); err == nil {
		_ = sess.writeText(completed)
	}
}

func (sess *nativeWSSession) mergeWarmupIfNeeded(fields map[string]jsontext.Value) {
	rawPrev, ok := fields["previous_response_id"]
	if !ok {
		return
	}
	var prevID string
	if json.Unmarshal(rawPrev, &prevID) != nil || prevID == "" {
		return
	}
	sess.turnMu.Lock()
	warmup, found := sess.warmups[prevID]
	sess.turnMu.Unlock()
	if !found {
		return
	}
	delete(fields, "previous_response_id")
	for k, v := range warmup.fields {
		if k == "input" || k == "previous_response_id" {
			continue
		}
		if _, exists := fields[k]; !exists {
			fields[k] = bytes.Clone(v)
		}
	}
	if len(warmup.input) > 0 {
		merged := mergeWarmupInput(warmup.input, fields["input"])
		if len(merged) > 0 {
			fields["input"] = merged
		}
	}
}

func mergeWarmupInput(base, next jsontext.Value) jsontext.Value {
	if len(next) == 0 {
		return bytes.Clone(base)
	}
	baseItems, okBase := decodeInputItems(base)
	nextItems, okNext := decodeInputItems(next)
	if !okBase || !okNext {
		return next
	}
	combined := make([]jsontext.Value, 0, len(baseItems)+len(nextItems))
	combined = append(combined, baseItems...)
	combined = append(combined, nextItems...)
	out, err := json.Marshal(combined)
	if err != nil {
		return next
	}
	return out
}

func decodeInputItems(raw jsontext.Value) ([]jsontext.Value, bool) {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || bytes.Equal(trimmed, []byte("null")) {
		return nil, true
	}
	if trimmed[0] == '[' {
		var items []jsontext.Value
		if err := json.Unmarshal(trimmed, &items); err == nil {
			return items, true
		}
		return nil, false
	}
	if trimmed[0] == '"' {
		var text string
		if err := json.Unmarshal(trimmed, &text); err == nil {
			msg, err := json.Marshal(map[string]any{
				"type":    "message",
				"role":    "user",
				"content": []any{map[string]any{"type": "input_text", "text": text}},
			})
			if err == nil {
				return []jsontext.Value{msg}, true
			}
		}
	}
	return nil, false
}

func parseWSClientFrame(payload []byte) (string, map[string]jsontext.Value, error) {
	if len(payload) > protocol.MaxPayloadBytes {
		return "", nil, errors.New("request body exceeds limit")
	}
	var fields map[string]jsontext.Value
	if err := json.Unmarshal(payload, &fields); err != nil || fields == nil {
		return "", nil, errors.New("invalid JSON request")
	}
	var msgType string
	if raw := fields["type"]; raw != nil {
		if err := json.Unmarshal(raw, &msgType); err != nil {
			return "", nil, errors.New("invalid message type")
		}
	}
	return strings.TrimSpace(msgType), fields, nil
}

func (sess *nativeWSSession) writeText(data []byte) error {
	sess.writeMu.Lock()
	defer sess.writeMu.Unlock()
	if err := sess.conn.SetWriteDeadline(time.Now().Add(nativeWSWriteTimeout)); err != nil {
		return err
	}
	return sess.conn.WriteMessage(websocket.TextMessage, data)
}

func (sess *nativeWSSession) writeControl(messageType int, data []byte) error {
	sess.writeMu.Lock()
	defer sess.writeMu.Unlock()
	return sess.conn.WriteControl(messageType, data, time.Now().Add(nativeWSControlTimeout))
}

func (sess *nativeWSSession) writeError(status int, message string) error {
	errType, errCode := wsErrorClassification(status)
	payload, _ := json.Marshal(map[string]any{
		"type":   "error",
		"status": status,
		"error": map[string]any{
			"type":    errType,
			"code":    errCode,
			"message": message,
		},
	})
	return sess.writeText(payload)
}

func wsErrorClassification(status int) (errType, errCode string) {
	switch status {
	case http.StatusBadRequest:
		return "invalid_request_error", "invalid_request"
	case http.StatusUnauthorized:
		return "authentication_error", "invalid_api_key"
	case http.StatusPaymentRequired:
		return "insufficient_quota", "insufficient_quota"
	case http.StatusForbidden:
		return "permission_error", "permission_denied"
	case http.StatusNotFound:
		return "invalid_request_error", "not_found"
	case http.StatusConflict:
		return "invalid_request_error", "conflict"
	case http.StatusRequestEntityTooLarge:
		return "invalid_request_error", "request_too_large"
	case http.StatusTooManyRequests:
		return "rate_limit_error", "rate_limit_exceeded"
	default:
		return "server_error", "server_error"
	}
}

// nativeWSWriter adapts SSE frames emitted by nativeHTTPSink into individual
// OpenAI Responses WebSocket JSON text frames.
type nativeWSWriter struct {
	sess    *nativeWSSession
	header  http.Header
	pending []byte
	written bool
	status  int
}

func newNativeWSWriter(sess *nativeWSSession) *nativeWSWriter {
	return &nativeWSWriter{
		sess:   sess,
		header: make(http.Header),
	}
}

func (w *nativeWSWriter) Header() http.Header { return w.header }

func (w *nativeWSWriter) WriteHeader(code int) {
	if w.status == 0 {
		w.status = code
	}
}

func (w *nativeWSWriter) Flush() {}

func (w *nativeWSWriter) Written() bool { return w.written }

func (w *nativeWSWriter) Write(p []byte) (int, error) {
	if len(p) == 0 {
		return 0, nil
	}
	w.pending = append(w.pending, p...)
	for {
		end := sseFrameEnd(w.pending, 0)
		if end < 0 {
			break
		}
		frame := w.pending[:end]
		w.pending = w.pending[end:]
		data := extractSSEFrameData(frame)
		if len(data) == 0 || bytes.Equal(data, []byte("[DONE]")) {
			continue
		}
		if err := w.sess.writeText(data); err != nil {
			return 0, err
		}
		w.written = true
	}
	if len(w.pending) == 0 {
		w.pending = nil
	}
	return len(p), nil
}

func extractSSEFrameData(frame []byte) []byte {
	var data []byte
	for line := range bytes.SplitSeq(frame, []byte{'\n'}) {
		line = bytes.TrimSuffix(line, []byte{'\r'})
		if !bytes.HasPrefix(line, []byte("data:")) {
			continue
		}
		val := bytes.TrimPrefix(line, []byte("data:"))
		if len(val) > 0 && val[0] == ' ' {
			val = val[1:]
		}
		if len(data) > 0 {
			data = append(data, '\n')
		}
		data = append(data, val...)
	}
	return bytes.TrimSpace(data)
}

var _ io.Writer = (*nativeWSWriter)(nil)
