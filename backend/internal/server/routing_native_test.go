package server

import (
	"context"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/DevilGenius/airgate-sdk/protocol"
	"github.com/gin-gonic/gin"
)

func TestNativeInspectionPreservesProviderFields(t *testing.T) {
	body := []byte(`{"model":"claude","max_tokens":1024,"thinking":{"type":"adaptive"},"system":[{"type":"text","text":"hi","cache_control":{"type":"ephemeral"}}],"vendor_option":true}`)
	model, stream, requirements, err := inspectNativeJSON(body)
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
	(&Server{}).handleNativeGeneration(c)
	if w.Code != 503 {
		t.Fatal(w.Code, w.Body.String())
	}
}

func TestNativeSSEMultilineAndCRLF(t *testing.T) {
	for _, frame := range []string{"event: response\r\ndata: {\r\ndata: \"model\":\"actual\"}\r\n\r\n", "event: response\ndata: {\ndata: \"model\":\"actual\"}\n\n"} {
		got, err := rewriteNativeSSE([]byte(frame), "visible")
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
	if !strings.Contains(w.Body.String(), `"model":"visible"`) || len(sink.pending) != 0 {
		t.Fatal(w.Body.String())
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
		})
		w := httptest.NewRecorder()
		router.ServeHTTP(w, httptest.NewRequest("POST", "/v1/responses", nil))
		if w.Code != 200 {
			t.Fatalf("stream=%v status=%d", stream, w.Code)
		}
	}
}
