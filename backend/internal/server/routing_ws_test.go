package server

import (
	"encoding/json/jsontext"
	"encoding/json/v2"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/gorilla/websocket"

	"github.com/DevilGenius/airgate-core/internal/auth"
	"github.com/DevilGenius/airgate-core/internal/routingbundle"
	"github.com/DevilGenius/airgate-sdk/execution"
	"github.com/DevilGenius/airgate-sdk/metering"
	"github.com/DevilGenius/airgate-sdk/protocol"
)

func compileResponsesSnapshotForWSTest(t *testing.T) *routingbundle.Snapshot {
	t.Helper()
	catalog, err := routingbundle.DecodeCatalog([]byte(`{
		"bundle_id":1,
		"models":[{"key":"gpt-5.4","enabled":true,"pricing":{
			"currency":"USD","meter_scheme":"openai.images.outputs","meter_scheme_version":1,
			"rates":[{"dimension":"output_images","amount":"0.04","per":"1"}]}}],
		"requests":[{"key":"gpt-5.4","layers":[{"max_attempts":1,"routes":[{
			"pool":"default","model":"gpt-5.4","platform":"openai","execution_template":"api_key","protocol":"responses"}]}]}]
	}`))
	if err != nil {
		t.Fatal(err)
	}
	discovery, err := routingbundle.NewDiscovery(map[string]execution.Description{"openai": {
		ContractVersion: execution.ContractVersion,
		Templates: []execution.Template{{
			ID: "api_key", AccountType: "apikey",
			Interfaces: []execution.Endpoint{{
				Interface:    protocol.Interface{Protocol: "responses", Operation: "generate", Transport: "http"},
				HTTPPaths:    []string{"/v1/responses", "/responses"},
				MeterScheme:  "openai.images.outputs",
				MeterVersion: 1,
			}},
		}},
		MeterSchemes: []metering.Scheme{{ID: "openai.images.outputs", Version: 1, Dimensions: []string{metering.OutputImages}}},
	}})
	if err != nil {
		t.Fatal(err)
	}
	snapshot, err := routingbundle.Compile(catalog, discovery)
	if err != nil {
		t.Fatal(err)
	}
	return snapshot
}

func TestIsWebSocketUpgrade(t *testing.T) {
	req := httptest.NewRequest(http.MethodGet, "/v1/responses", nil)
	if isWebSocketUpgrade(req) {
		t.Fatal("plain GET should not be treated as WS upgrade")
	}
	req.Header.Set("Upgrade", "websocket")
	if isWebSocketUpgrade(req) {
		t.Fatal("missing Connection: Upgrade should not be treated as WS upgrade")
	}
	req.Header.Set("Connection", "keep-alive, Upgrade")
	if !isWebSocketUpgrade(req) {
		t.Fatal("valid GET WS upgrade should be detected")
	}
	req.Method = http.MethodPost
	if isWebSocketUpgrade(req) {
		t.Fatal("POST should not be treated as WS upgrade")
	}
}

func TestNativeWSWarmupAndMerge(t *testing.T) {
	snapshot := compileResponsesSnapshotForWSTest(t)
	srv := &Server{}
	router := gin.New()
	router.NoRoute(func(c *gin.Context) {
		iface, _ := snapshot.NativeHTTP("/v1/responses")
		srv.handleNativeWebSocket(c, &auth.APIKeyInfo{UserID: 1, KeyID: 1, GroupID: 1, UserBalance: 0}, snapshot, iface, "/v1/responses")
	})
	ts := httptest.NewServer(router)
	defer ts.Close()

	wsURL := "ws" + strings.TrimPrefix(ts.URL, "http") + "/v1/responses"
	conn, resp, err := websocket.DefaultDialer.Dial(wsURL, http.Header{
		"Authorization": []string{"Bearer sk-test-key"},
		"OpenAI-Beta":   []string{"responses_websockets=2026-02-06"},
	})
	if err != nil {
		t.Fatalf("dial failed: %v", err)
	}
	defer func() { _ = conn.Close() }()
	if resp.StatusCode != http.StatusSwitchingProtocols {
		t.Fatalf("status = %d, want 101", resp.StatusCode)
	}

	// 1. Unsupported message type returns structured WS error without closing socket.
	if err := conn.WriteMessage(websocket.TextMessage, []byte(`{"type":"unknown.event"}`)); err != nil {
		t.Fatal(err)
	}
	_, raw, err := conn.ReadMessage()
	if err != nil {
		t.Fatal(err)
	}
	var errFrame struct {
		Type   string `json:"type"`
		Status int    `json:"status"`
		Error  struct {
			Type    string `json:"type"`
			Message string `json:"message"`
		} `json:"error"`
	}
	if err := json.Unmarshal(raw, &errFrame); err != nil || errFrame.Type != "error" || errFrame.Status != 400 {
		t.Fatalf("unexpected error frame: %s (%v)", raw, err)
	}

	// 2. Warmup ("generate": false) returns response.created + response.completed.
	if err := conn.WriteMessage(websocket.TextMessage, []byte(`{"type":"response.create","model":"gpt-5.4","generate":false,"instructions":"be concise","input":[{"type":"message","role":"user","content":"init"}]}`)); err != nil {
		t.Fatal(err)
	}
	_, rawCreated, err := conn.ReadMessage()
	if err != nil {
		t.Fatal(err)
	}
	_, rawCompleted, err := conn.ReadMessage()
	if err != nil {
		t.Fatal(err)
	}
	var created, completed struct {
		Type     string `json:"type"`
		Response struct {
			ID     string `json:"id"`
			Status string `json:"status"`
			Model  string `json:"model"`
		} `json:"response"`
	}
	if err := json.Unmarshal(rawCreated, &created); err != nil || created.Type != "response.created" || !strings.HasPrefix(created.Response.ID, "resp_ws_") {
		t.Fatalf("unexpected created frame: %s (%v)", rawCreated, err)
	}
	if err := json.Unmarshal(rawCompleted, &completed); err != nil || completed.Type != "response.completed" || completed.Response.ID != created.Response.ID || completed.Response.Model != "gpt-5.4" {
		t.Fatalf("unexpected completed frame: %s (%v)", rawCompleted, err)
	}

	// 3. Real turn referencing warmup ID merges warmup context and runs executeNative (fails cleanly at balance check -> 402 error frame).
	turnMsg := `{"type":"response.create","model":"gpt-5.4","previous_response_id":"` + created.Response.ID + `","input":[{"type":"message","role":"user","content":"hi"}]}`
	if err := conn.WriteMessage(websocket.TextMessage, []byte(turnMsg)); err != nil {
		t.Fatal(err)
	}
	_ = conn.SetReadDeadline(time.Now().Add(5 * time.Second))
	_, rawTurnErr, err := conn.ReadMessage()
	if err != nil {
		t.Fatal(err)
	}
	errFrame = struct {
		Type   string `json:"type"`
		Status int    `json:"status"`
		Error  struct {
			Type    string `json:"type"`
			Message string `json:"message"`
		} `json:"error"`
	}{}
	if err := json.Unmarshal(rawTurnErr, &errFrame); err != nil || errFrame.Type != "error" || errFrame.Status != http.StatusPaymentRequired {
		t.Fatalf("expected 402 balance error frame after warmup merge, got: %s (%v)", rawTurnErr, err)
	}

	// 4. response.interrupt while idle is accepted without error and connection stays alive.
	if err := conn.WriteMessage(websocket.TextMessage, []byte(`{"type":"response.interrupt"}`)); err != nil {
		t.Fatal(err)
	}
	if err := conn.WriteMessage(websocket.TextMessage, []byte(`{"type":"response.create","model":"gpt-5.4","generate":false}`)); err != nil {
		t.Fatal(err)
	}
	if _, _, err := conn.ReadMessage(); err != nil {
		t.Fatalf("connection did not stay alive after response.interrupt: %v", err)
	}
	if _, _, err := conn.ReadMessage(); err != nil {
		t.Fatal(err)
	}
}

func TestNativeWSTurnPanicDoesNotEndSession(t *testing.T) {
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		conn, err := nativeWSUpgrader.Upgrade(w, req, nil)
		if err != nil {
			t.Error(err)
			return
		}
		defer conn.Close()
		sess := &nativeWSSession{conn: conn, server: &Server{}, path: "/v1/responses", warmups: make(map[string]nativeWSWarmup)}
		var wg sync.WaitGroup
		// Inject a panic during stream flag assignment, before monitoring starts.
		for _, fields := range []map[string]jsontext.Value{nil, {"generate": jsontext.Value("false")}} {
			if !sess.tryStartTurn(req.Context(), fields, &wg) {
				t.Error("previous turn still active")
				return
			}
			wg.Wait()
		}
	}))
	defer ts.Close()
	conn, _, err := websocket.DefaultDialer.Dial("ws"+strings.TrimPrefix(ts.URL, "http"), nil)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	_ = conn.SetReadDeadline(time.Now().Add(5 * time.Second))
	for _, want := range []string{"error", "response.created", "response.completed"} {
		_, data, err := conn.ReadMessage()
		if err != nil {
			t.Fatal(err)
		}
		var frame struct {
			Type   string `json:"type"`
			Status int    `json:"status"`
			Error  struct {
				Message string `json:"message"`
			} `json:"error"`
		}
		if err := json.Unmarshal(data, &frame); err != nil || frame.Type != want {
			t.Fatalf("expected %s, got %s (%v)", want, data, err)
		}
		if want == "error" && (frame.Status != 500 || frame.Error.Message != "internal server error") {
			t.Fatalf("unexpected panic response: %s", data)
		}
	}
}

func TestNativeWSWriterExtractsSSEFrames(t *testing.T) {
	received := make(chan string, 4)
	router := gin.New()
	router.GET("/ws", func(c *gin.Context) {
		conn, err := nativeWSUpgrader.Upgrade(c.Writer, c.Request, nil)
		if err != nil {
			t.Errorf("upgrade failed: %v", err)
			return
		}
		defer func() { _ = conn.Close() }()
		sess := &nativeWSSession{conn: conn}
		w := newNativeWSWriter(sess)
		chunks := []string{
			"event: response.created\ndata: {\"type\":\"response.created\"}\n\n",
			"data: {\"type\":\"response.output_text",
			".delta\",\"delta\":\"ok\"}\r\n\r\ndata: [DONE]\n\n",
		}
		for _, chunk := range chunks {
			if _, err := w.Write([]byte(chunk)); err != nil {
				t.Errorf("write failed: %v", err)
				return
			}
		}
		if !w.Written() {
			t.Errorf("expected Written() == true")
		}
		_ = conn.WriteControl(websocket.CloseMessage, websocket.FormatCloseMessage(websocket.CloseNormalClosure, ""), time.Now().Add(time.Second))
	})
	ts := httptest.NewServer(router)
	defer ts.Close()

	conn, _, err := websocket.DefaultDialer.Dial("ws"+strings.TrimPrefix(ts.URL, "http")+"/ws", nil)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = conn.Close() }()
	for {
		_, msg, err := conn.ReadMessage()
		if err != nil {
			break
		}
		received <- string(msg)
	}
	close(received)
	var got []string
	for m := range received {
		got = append(got, m)
	}
	if len(got) != 2 || got[0] != `{"type":"response.created"}` || got[1] != `{"type":"response.output_text.delta","delta":"ok"}` {
		t.Fatalf("unexpected WS frames: %#v", got)
	}
}

func TestMergeWarmupFields(t *testing.T) {
	sess := &nativeWSSession{warmups: map[string]nativeWSWarmup{
		"resp_ws_1": {
			input: jsontext.Value(`[{"type":"message","role":"user","content":"first"}]`),
			fields: map[string]jsontext.Value{
				"instructions": jsontext.Value(`"sys"`),
				"tools":        jsontext.Value(`[{"type":"function","name":"f"}]`),
				"model":        jsontext.Value(`"gpt-5.4"`),
			},
		},
	}}
	fields := map[string]jsontext.Value{
		"previous_response_id": jsontext.Value(`"resp_ws_1"`),
		"input":                jsontext.Value(`[{"type":"message","role":"user","content":"second"}]`),
	}
	sess.mergeWarmupIfNeeded(fields)
	if _, ok := fields["previous_response_id"]; ok {
		t.Fatal("previous_response_id should be stripped after merging warmup")
	}
	if string(fields["instructions"]) != `"sys"` || string(fields["tools"]) != `[{"type":"function","name":"f"}]` || string(fields["model"]) != `"gpt-5.4"` {
		t.Fatalf("warmup fields not merged: %+v", fields)
	}
	var items []map[string]any
	if err := json.Unmarshal(fields["input"], &items); err != nil || len(items) != 2 || items[0]["content"] != "first" || items[1]["content"] != "second" {
		t.Fatalf("merged input mismatch: %s (%v)", fields["input"], err)
	}
}
