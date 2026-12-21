package server

import (
	"context"
	"encoding/json/jsontext"
	"encoding/json/v2"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"

	"github.com/DevilGenius/airgate-core/internal/attempt"
	"github.com/DevilGenius/airgate-core/internal/auth"
	"github.com/DevilGenius/airgate-core/internal/bridge"
	"github.com/DevilGenius/airgate-core/internal/infra/store/catalog"
	"github.com/DevilGenius/airgate-core/internal/plugin"
	"github.com/DevilGenius/airgate-core/internal/routingbundle"
	"github.com/DevilGenius/airgate-core/internal/server/middleware"
	"github.com/DevilGenius/airgate-sdk/execution"
	"github.com/DevilGenius/airgate-sdk/protocol"
	sdk "github.com/DevilGenius/airgate-sdk/sdkgo"
)

func TestRoutingFailureKeepsDetailsInternal(t *testing.T) {
	s := &Server{routingRuntime: &routingbundle.Runtime{}, routingCatalog: catalog.New(nil)}
	s.routingRuntime.Block("private bundle failure")
	info := &auth.APIKeyInfo{GroupID: 1}
	var o nativeObservation
	w := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(w)
	c.Request = httptest.NewRequest(http.MethodPost, "/v1/responses", nil)
	c.Set(middleware.CtxKeyKeyInfo, info)
	s.handleNativeGeneration(c, &o)
	var body struct {
		Error struct {
			Type    string `json:"type"`
			Message string `json:"message"`
		} `json:"error"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &body); err != nil || w.Code != 503 || body.Error.Type != "server_error" || body.Error.Message != "Service Unavailable" {
		t.Fatal(w.Code, w.Body.String(), err)
	}
	sess := nativeWSSession{server: s, info: info}
	var turn nativeObservation
	_, _, status, message := sess.refreshTurnState(t.Context(), &turn)
	if status != 503 || message != "Service Unavailable" {
		t.Fatal(status, message)
	}
	for _, obs := range []*nativeObservation{&o, &turn} {
		if obs.event.Stage != "routing" || !strings.Contains(obs.event.Message, "private bundle failure") {
			t.Fatal(obs.event.Stage, obs.event.Message)
		}
	}
	if status, message := o.routingFailure(routingbundle.ErrDenied); status != 403 || message != "Forbidden" {
		t.Fatal(status, message)
	}
}

func TestNativeOutputLimitAliases(t *testing.T) {
	for _, key := range []string{"max_tokens", "max_completion_tokens", "max_output_tokens"} {
		for _, value := range []string{"null", "32", "0", "-1", "1.5", `"32"`} {
			body := []byte(`{"model":"gpt-6.2-sol","input":"hi","` + key + `":` + value + `}`)
			var fields map[string]jsontext.Value
			if err := json.Unmarshal(body, &fields); err != nil {
				t.Fatal(err)
			}
			wire, err := bridge.Normalize("responses", body, fields)
			if err != nil {
				t.Fatal(err)
			}
			_, _, req, err := bridge.Inspect(fields)
			switch value {
			case "null":
				if err != nil || req.MaxOutputTokens != nil || strings.Contains(string(wire), "max_") {
					t.Fatal(key, string(wire), err)
				}
			case "32":
				if err != nil || req.MaxOutputTokens == nil || *req.MaxOutputTokens != 32 || !strings.Contains(string(wire), `"max_output_tokens":32`) {
					t.Fatal(key, string(wire), err)
				}
			default:
				if err == nil {
					t.Fatal("invalid token limit accepted", key, value)
				}
			}
		}
	}
}

func TestNativeFailureDistinguishesLimitsFromCapacity(t *testing.T) {
	for _, tc := range []struct {
		result execution.Result
		status int
		want   string
	}{
		{execution.Result{}, 429, "Too Many Requests"},
		{execution.Result{Status: execution.Failed, Evidence: execution.NotSent, Failure: &execution.Failure{Class: execution.Unsupported, Scope: execution.ScopeEndpointParameter, Message: "unsupported max_output_tokens"}}, 400, "max_output_tokens"},
		{execution.Result{Status: execution.Failed, Evidence: execution.Rejected, Failure: &execution.Failure{Class: execution.RateLimited}}, 429, "Too Many Requests"},
	} {
		w := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(w)
		var o nativeObservation
		code, message := o.classifyNativeFailure(tc.result, attempt.ErrNoCandidate, nil)
		nativeHTTPError(c, code, message)
		if tc.status == 429 {
			if message != "Too Many Requests" || !strings.Contains(w.Body.String(), `"type":"rate_limit_error"`) || !strings.Contains(o.event.Message, "no eligible") {
				t.Fatal(w.Body.String(), o.event.Message)
			}
		}
		if w.Code != tc.status || !strings.Contains(w.Body.String(), tc.want) {
			t.Fatal(w.Code, w.Body.String())
		}
	}
}

func TestNativeFailureSharesDiagnosticsButNotClientMessages(t *testing.T) {
	for _, tc := range []struct {
		upstream, client int
		kind             string
		exhausted        bool
	}{
		{400, 400, "invalid_request_error", false},
		{401, 429, "authentication_error", true},
		{429, 429, "rate_limit_error", true},
		{500, 502, "server_error", false},
	} {
		body := []byte(`{"error":{"type":"` + tc.kind + `","message":"private provider detail"}}`)
		result := execution.HTTPFailure(tc.upstream, nil).WithUpstreamError(body)
		diagnostic := plugin.UpstreamDiagnostic(sdk.UpstreamResponse{StatusCode: result.Failure.HTTPStatus, Body: result.UpstreamErrorBody()})
		if !strings.Contains(diagnostic, tc.kind+": private provider detail") {
			t.Fatal(diagnostic)
		}
		var err error
		if tc.exhausted {
			err = attempt.ErrNoCandidate
		}
		var o nativeObservation
		status, public := o.classifyNativeFailure(result, err, nil)
		if status != tc.client || public == "" || strings.Contains(public, "private provider detail") {
			t.Fatalf("upstream=%d client=%d message=%q", tc.upstream, status, public)
		}
	}
}

func TestMessagesErrorsRespectResponseCommit(t *testing.T) {
	for _, committed := range []bool{false, true} {
		w := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(w)
		c.Request = httptest.NewRequest("POST", "/v1/messages", nil)
		if committed {
			c.Header("Content-Type", "text/event-stream")
			_, _ = c.Writer.Write([]byte(": started\n\n"))
		}
		nativeHTTPError(c, 429, "limit")
		if !strings.Contains(w.Body.String(), `"type":"rate_limit_error"`) || !strings.Contains(w.Body.String(), `"type":"error"`) {
			t.Fatal(w.Body.String())
		}
		if committed {
			if w.Code != 200 || !strings.Contains(w.Body.String(), "event: error\ndata: ") {
				t.Fatal(w.Code, w.Body.String())
			}
		} else if w.Code != 429 || !jsontext.Value(w.Body.Bytes()).IsValid() {
			t.Fatal(w.Code, w.Body.String())
		}
	}
}

func TestNativeInspectionPreservesProviderFields(t *testing.T) {
	body := []byte(`{"model":"claude","max_tokens":1024,"thinking":{"type":"adaptive"},"system":[{"type":"text","text":"hi","cache_control":{"type":"ephemeral"}}],"vendor_option":true}`)
	var fields map[string]jsontext.Value
	if err := json.Unmarshal(body, &fields); err != nil {
		t.Fatal(err)
	}
	model, stream, requirements, err := bridge.Inspect(fields)
	if err != nil || model != "claude" || stream || requirements.InputTokens != nil || requirements.MaxOutputTokens == nil || *requirements.MaxOutputTokens != 1024 {
		t.Fatal(model, stream, requirements, err)
	}
}

func TestNativeSSEPreservesMetadataAndFragmentedFrames(t *testing.T) {
	w := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(w)
	sink := &nativeHTTPSink{writer: c.Writer, stream: true, model: "visible"}
	for _, fragment := range []string{"event: message_start\nid: 42\ndata: {\"message\":", "{\"model\":\"actual\",\"content\":[]}}\n", "\n"} {
		if err := sink.Emit(context.Background(), protocol.Output{Native: &protocol.RawChunk{Data: []byte(fragment)}}); err != nil {
			t.Fatal(err)
		}
	}
	got := w.Body.String()
	if !strings.Contains(got, "event: message_start\nid: 42\n") || !strings.Contains(got, `"model":"visible"`) || strings.Contains(got, "actual") || !strings.HasSuffix(got, "\n\n") {
		t.Fatal(got)
	}
	if !sink.Committed() {
		t.Fatal("response not committed")
	}
}

func TestNativeUnavailableDoesNotFallBack(t *testing.T) {
	w := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(w)
	c.Request = httptest.NewRequest("POST", "/v1/responses", strings.NewReader(`{"model":"x"}`))
	(&Server{}).handleNativeGeneration(c, &nativeObservation{})
	if w.Code != 503 {
		t.Fatal(w.Code, w.Body.String())
	}
}

func TestNativeSSEMultilineAndCRLF(t *testing.T) {
	for _, frame := range []string{"event: response\r\ndata: {\r\ndata: \"model\":\"actual\"}\r\n\r\n", "event: response\ndata: {\ndata: \"model\":\"actual\"}\n\n"} {
		got, _, err := bridge.RewriteSSE([]byte(frame), "visible")
		if err != nil || !strings.Contains(string(got), `"model":"visible"`) || !strings.HasPrefix(string(got), "event: response") {
			t.Fatal(string(got), err)
		}
	}
}

func TestNativeJSONAcceptsTransportFragments(t *testing.T) {
	w := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(w)
	sink := &nativeHTTPSink{writer: c.Writer, model: "visible"}
	for _, fragment := range []string{`{"model":"actual",`, `"output":[]}`} {
		if err := sink.Emit(context.Background(), protocol.Output{Native: &protocol.RawChunk{Data: []byte(fragment)}}); err != nil {
			t.Fatal(err)
		}
	}
	if c.Writer.Written() || !sink.Committed() || sink.Complete() != nil {
		t.Fatal("document exposed before settlement or replay allowed")
	}
	if err := sink.ReleaseSuccess(); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(w.Body.String(), `"model":"visible"`) || len(sink.pending) != 0 {
		t.Fatal(w.Body.String())
	}
}

func TestUncommittedAttemptCannotLeakBridgeState(t *testing.T) {
	w := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(w)
	r := &attempt.NativeResolver{Interface: protocol.Interface{Protocol: "chat"}, Upstream: "responses", SelectionID: 1}
	s := &nativeHTTPSink{writer: c.Writer, stream: true, model: "public", resolver: r}
	emit := func(data string) {
		t.Helper()
		if err := s.Emit(t.Context(), protocol.Output{Native: &protocol.RawChunk{Data: []byte(data)}}); err != nil {
			t.Fatal(err)
		}
	}
	emit("data: {\"type\":\"response.created\",\"response\":{\"id\":\"discarded\"}}\n\ndata: {\"type\":")
	if s.Committed() {
		t.Fatal("metadata committed")
	}
	r.SelectionID++
	r.Upstream = "chat"
	emit("data: {\"id\":\"retry\",\"model\":\"native\",\"choices\":[{\"delta\":{\"content\":\"hi\"}}]}\n\n")
	if s.bridge != nil || !strings.Contains(w.Body.String(), "retry") || strings.Contains(w.Body.String(), "discarded") {
		t.Fatal(w.Body.String())
	}
}

func TestBridgeReframesFragmentedUpstreamSSE(t *testing.T) {
	w := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(w)
	resolver := &attempt.NativeResolver{Interface: protocol.Interface{Protocol: "chat"}, Upstream: "responses"}
	sink := &nativeHTTPSink{writer: c.Writer, stream: true, model: "visible", resolver: resolver}
	emit := func(s string) {
		t.Helper()
		if err := sink.Emit(context.Background(), protocol.Output{Native: &protocol.RawChunk{Data: []byte(s)}}); err != nil {
			t.Fatal(err)
		}
	}
	emit("data: {\"type\":\"response.created\",\"response\":{\"model\":\"private\",\"id\":\"r\"}}\n\ndata: {\"type\":\"response.output_text.")
	if sink.Committed() {
		t.Fatal("premature SSE commit")
	}
	emit("delta\",\"delta\":\"hello\"}\r\n\r\n")
	if !strings.Contains(w.Body.String(), "hello") || sink.Complete() == nil {
		t.Fatal(w.Body.String())
	}
	emit("data: {\"type\":\"response.completed\",\"response\":{\"usage\":{\"input_tokens\":4,\"output_tokens\":1}}}\n\n")
	if strings.Contains(w.Body.String(), "[DONE]") {
		t.Fatal("bridged terminal exposed before settlement")
	}
	if err := sink.ReleaseSuccess(); err != nil {
		t.Fatal(err)
	}
	got := w.Body.String()
	if err := sink.Complete(); err != nil || strings.Contains(got, "private") || !strings.Contains(got, `"model":"visible"`) || !strings.HasSuffix(got, "data: [DONE]\n\n") {
		t.Fatal(got, err)
	}
}

func TestCustomToolTerminalReleasedAfterSettlement(t *testing.T) {
	prepared, err := bridge.Convert("responses", "messages", protocol.RawRequest{Body: []byte(`{"input":"go","tools":[{"type":"namespace","name":"editor","tools":[{"type":"custom","name":"patch"}]}]}`)}, bridge.Conversion{})
	if err != nil {
		t.Fatal(err)
	}
	w := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(w)
	resolver := &attempt.NativeResolver{Interface: protocol.Interface{Protocol: "responses"}, Upstream: "messages", ToolNames: prepared.Names}
	sink := &nativeHTTPSink{writer: c.Writer, stream: true, model: "visible", resolver: resolver}
	for _, event := range []string{
		`{"type":"message_start","message":{"id":"m","model":"private"}}`,
		`{"type":"content_block_start","index":0,"content_block":{"type":"tool_use","id":"call_1","name":"editor__patch","input":{}}}`,
		`{"type":"content_block_delta","index":0,"delta":{"type":"input_json_delta","partial_json":"{\"input\":\"diff"}}`,
		`{"type":"content_block_delta","index":0,"delta":{"type":"input_json_delta","partial_json":"\\nend\"}"}}`,
		`{"type":"content_block_stop","index":0}`,
		`{"type":"message_delta","delta":{"stop_reason":"tool_use"},"usage":{"output_tokens":10}}`,
		`{"type":"message_stop"}`,
	} {
		frame := "data: " + event + "\n\n"
		for _, fragment := range []string{frame[:12], frame[12:]} {
			if err := sink.Emit(t.Context(), protocol.Output{Native: &protocol.RawChunk{Data: []byte(fragment)}}); err != nil {
				t.Fatal(event, err)
			}
		}
	}
	if err := sink.Complete(); err != nil || w.Body.Len() != 0 {
		t.Fatal("premature tool delivery", err, w.Body.String())
	}
	if err := sink.ReleaseSuccess(); err != nil {
		t.Fatal(err)
	}
	got := w.Body.String()
	for _, want := range []string{`"model":"visible"`, `"namespace":"editor"`, `"name":"patch"`, `"input":"diff\nend"`, `"call_id":"call_1"`, `"id":"ctc_call_1"`, "event: response.custom_tool_call_input.done", "event: response.completed"} {
		if !strings.Contains(got, want) {
			t.Fatal(want, got)
		}
	}
	if strings.Contains(got, "editor__patch") || strings.Contains(got, "private") || strings.Contains(got, "function_call_arguments") {
		t.Fatal(got)
	}
}

func TestNativeTerminalWaitsForUsageCommit(t *testing.T) {
	for _, frame := range []string{`{"type":"response.completed"}`, `{"type":"response.incomplete"}`, `{"type":"image_generation.completed"}`, `{"type":"image_edit.completed"}`, `{"type":"message_stop"}`, `{"choices":[{"finish_reason":"stop"}]}`, `[DONE]`} {
		w := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(w)
		s := &nativeHTTPSink{writer: c.Writer, stream: true, model: "m"}
		for _, payload := range []string{`{"type":"response.output_text.delta","delta":"response.completed"}`, frame} {
			if err := s.Emit(t.Context(), protocol.Output{Native: &protocol.RawChunk{Data: []byte("data: " + payload + "\n\n")}}); err != nil {
				t.Fatal(err)
			}
		}
		if !strings.Contains(w.Body.String(), "output_text.delta") || strings.Contains(w.Body.String(), frame) || s.Complete() != nil {
			t.Fatal(frame, w.Body.String())
		}
		if err := s.ReleaseSuccess(); err != nil || !strings.Contains(w.Body.String(), frame) {
			t.Fatal(err, w.Body.String())
		}
	}
}

func TestNativeOutputOverridesNoRouteStatus(t *testing.T) {
	for _, stream := range []bool{false, true} {
		router := gin.New()
		router.NoRoute(func(c *gin.Context) {
			sink := &nativeHTTPSink{writer: c.Writer, model: "visible", stream: stream}
			body := []byte(`{"model":"actual"}`)
			if stream {
				body = append(append([]byte("data: "), body...), '\n', '\n')
			}
			if err := sink.Emit(c.Request.Context(), protocol.Output{Native: &protocol.RawChunk{Data: body}}); err != nil {
				t.Error(err)
			}
			if err := sink.ReleaseSuccess(); err != nil {
				t.Error(err)
			}
		})
		w := httptest.NewRecorder()
		router.ServeHTTP(w, httptest.NewRequest("POST", "/v1/responses", nil))
		if w.Code != 200 {
			t.Fatalf("stream=%v status=%d", stream, w.Code)
		}
	}
}

func TestIsNativeModelsPath(t *testing.T) {
	for path, want := range map[string]bool{
		"/v1/models":                    true,
		"/v1/models/gpt-5.4":            true,
		"/v1beta/models":                true,
		"/v1beta/models/gemini-2.5-pro": true,
		"/v1/models/":                   false,
		"/v1/models/a/b":                false,
		"/v1beta/models/":               false,
		"/v1beta/models/gemini-2.5-pro:generateContent": false,
		"/v1beta/models/a/b":                            false,
		"/admin/models":                                 false,
	} {
		if got := isNativeModelsPath(path); got != want {
			t.Fatalf("isNativeModelsPath(%q) = %v, want %v", path, got, want)
		}
	}
}

func TestHandleNativeModels(t *testing.T) {
	models := []string{"gpt-5.4", "gemini-2.5-pro"}
	run := func(method, path string) (*httptest.ResponseRecorder, int) {
		w := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(w)
		c.Request = httptest.NewRequest(method, path, nil)
		code := handleNativeModels(c, models, func(status int, message string) int {
			nativeHTTPError(c, status, message)
			return status
		})
		return w, code
	}

	if w, code := run(http.MethodGet, "/v1/models"); code != http.StatusOK || !strings.Contains(w.Body.String(), `"id":"gpt-5.4"`) {
		t.Fatalf("GET /v1/models = %d %s", code, w.Body.String())
	}
	if w, code := run(http.MethodGet, "/v1/models/GPT-5.4"); code != http.StatusOK || !strings.Contains(w.Body.String(), `"id":"gpt-5.4"`) {
		t.Fatalf("GET /v1/models/GPT-5.4 = %d %s", code, w.Body.String())
	}
	if w, code := run(http.MethodGet, "/v1/models/missing"); code != http.StatusNotFound {
		t.Fatalf("GET /v1/models/missing = %d %s", code, w.Body.String())
	}
	if w, code := run(http.MethodGet, "/v1beta/models"); code != http.StatusOK || !strings.Contains(w.Body.String(), `"name":"models/gemini-2.5-pro"`) {
		t.Fatalf("GET /v1beta/models = %d %s", code, w.Body.String())
	}
	if w, code := run(http.MethodGet, "/v1beta/models/gemini-2.5-pro"); code != http.StatusOK || !strings.Contains(w.Body.String(), `"displayName":"gemini-2.5-pro"`) {
		t.Fatalf("GET /v1beta/models/gemini-2.5-pro = %d %s", code, w.Body.String())
	}
	if w, code := run(http.MethodGet, "/v1beta/models/missing"); code != http.StatusNotFound {
		t.Fatalf("GET /v1beta/models/missing = %d %s", code, w.Body.String())
	}
	if w, code := run(http.MethodPost, "/v1/models"); code != http.StatusMethodNotAllowed || w.Header().Get("Allow") != "GET" {
		t.Fatalf("POST /v1/models = %d allow=%q body=%s", code, w.Header().Get("Allow"), w.Body.String())
	}
}
