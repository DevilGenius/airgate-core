package plugin

import (
	"context"
	"encoding/json/v2"
	"errors"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"

	"testing"
	"time"

	"github.com/gin-gonic/gin"
	"google.golang.org/grpc"
	"google.golang.org/grpc/credentials/insecure"
	"google.golang.org/grpc/test/bufconn"

	"github.com/DevilGenius/airgate-sdk/execution"
	sdkgrpc "github.com/DevilGenius/airgate-sdk/runtimego/grpc"
	sdk "github.com/DevilGenius/airgate-sdk/sdkgo"
)

type pluginRuntimeGateway struct {
	id       string
	platform string
	execute  executionFunc
}

type executionFunc func(context.Context, execution.Request, execution.Sink) (execution.Result, error)

func (p *pluginRuntimeGateway) Describe(context.Context) (execution.Description, error) {
	return testExecutionDescription(), nil
}
func (p *pluginRuntimeGateway) Execute(ctx context.Context, req execution.Request, sink execution.Sink) (execution.Result, error) {
	return p.execute(ctx, req, sink)
}

func (p *pluginRuntimeGateway) Info() sdk.PluginInfo {
	return sdk.PluginInfo{ID: p.id, Name: p.id, Type: sdk.PluginTypeGateway}
}
func (p *pluginRuntimeGateway) Init(sdk.PluginContext) error { return nil }
func (p *pluginRuntimeGateway) Start(context.Context) error  { return nil }
func (p *pluginRuntimeGateway) Stop(context.Context) error   { return nil }
func (p *pluginRuntimeGateway) Platform() string             { return p.platform }
func (p *pluginRuntimeGateway) Models() []sdk.ModelInfo      { return nil }
func (p *pluginRuntimeGateway) Routes() []sdk.RouteDefinition {
	return nil
}

func (p *pluginRuntimeGateway) ValidateAccount(context.Context, map[string]string) error {
	return nil
}
func (p *pluginRuntimeGateway) HandleWebSocket(context.Context, sdk.WebSocketConn) (sdk.ForwardOutcome, error) {
	return sdk.ForwardOutcome{}, sdk.ErrNotSupported
}
func (p *pluginRuntimeGateway) HandleRequest(
	_ context.Context,
	method, path, _ string,
	_ http.Header,
	body []byte,
) (int, http.Header, []byte, error) {
	if method != http.MethodPut || path != runtimeHashPath {
		return http.StatusNotFound, nil, nil, nil
	}
	var state RuntimeHashState
	if err := json.Unmarshal(body, &state); err != nil {
		return http.StatusBadRequest, nil, nil, nil
	}
	responseBody, _ := json.Marshal(state)
	return http.StatusOK, nil, responseBody, nil
}

type pluginRuntimeExtension struct {
	id     string
	routes func(sdk.RouteRegistrar)
	tasks  []sdk.BackgroundTask
}

func (p *pluginRuntimeExtension) Info() sdk.PluginInfo {
	return sdk.PluginInfo{ID: p.id, Name: p.id, Type: sdk.PluginTypeExtension}
}
func (p *pluginRuntimeExtension) Init(sdk.PluginContext) error { return nil }
func (p *pluginRuntimeExtension) Start(context.Context) error  { return nil }
func (p *pluginRuntimeExtension) Stop(context.Context) error   { return nil }
func (p *pluginRuntimeExtension) RegisterRoutes(r sdk.RouteRegistrar) {
	if p.routes != nil {
		p.routes(r)
	}
}
func (p *pluginRuntimeExtension) Migrate() error { return nil }
func (p *pluginRuntimeExtension) BackgroundTasks() []sdk.BackgroundTask {
	return p.tasks
}

func newGatewayRuntimeClient(t *testing.T, impl sdk.GatewayPlugin) (*sdkgrpc.GatewayGRPCClient, func()) {
	t.Helper()

	listener := bufconn.Listen(1 << 20)
	server := grpc.NewServer()
	if err := (&sdkgrpc.GatewayGRPCPlugin{Impl: impl}).GRPCServer(nil, server); err != nil {
		t.Fatalf("register gateway gRPC server: %v", err)
	}
	go func() {
		if err := server.Serve(listener); err != nil && !errors.Is(err, grpc.ErrServerStopped) {
			t.Errorf("gateway gRPC server stopped with error: %v", err)
		}
	}()

	ctx := t.Context()
	conn, err := grpc.NewClient("passthrough:///bufnet",
		grpc.WithContextDialer(func(context.Context, string) (net.Conn, error) {
			return listener.Dial()
		}),
		grpc.WithTransportCredentials(insecure.NewCredentials()),
	)
	if err != nil {
		t.Fatalf("dial gateway gRPC server: %v", err)
	}

	rawClient, err := (&sdkgrpc.GatewayGRPCPlugin{}).GRPCClient(ctx, nil, conn)
	if err != nil {
		t.Fatalf("create gateway gRPC client: %v", err)
	}
	client, ok := rawClient.(*sdkgrpc.GatewayGRPCClient)
	if !ok {
		t.Fatalf("gateway client type = %T", rawClient)
	}
	return client, func() {
		_ = conn.Close()
		server.Stop()
		_ = listener.Close()
	}
}

func newExtensionRuntimeClient(t *testing.T, impl sdk.ExtensionPlugin) (*sdkgrpc.ExtensionGRPCClient, func()) {
	t.Helper()

	listener := bufconn.Listen(1 << 20)
	server := grpc.NewServer()
	if err := (&sdkgrpc.ExtensionGRPCPlugin{Impl: impl}).GRPCServer(nil, server); err != nil {
		t.Fatalf("register extension gRPC server: %v", err)
	}
	go func() {
		if err := server.Serve(listener); err != nil && !errors.Is(err, grpc.ErrServerStopped) {
			t.Errorf("extension gRPC server stopped with error: %v", err)
		}
	}()

	ctx := t.Context()
	conn, err := grpc.NewClient("passthrough:///bufnet",
		grpc.WithContextDialer(func(context.Context, string) (net.Conn, error) {
			return listener.Dial()
		}),
		grpc.WithTransportCredentials(insecure.NewCredentials()),
	)
	if err != nil {
		t.Fatalf("dial extension gRPC server: %v", err)
	}

	rawClient, err := (&sdkgrpc.ExtensionGRPCPlugin{}).GRPCClient(ctx, nil, conn)
	if err != nil {
		t.Fatalf("create extension gRPC client: %v", err)
	}
	client, ok := rawClient.(*sdkgrpc.ExtensionGRPCClient)
	if !ok {
		t.Fatalf("extension client type = %T", rawClient)
	}
	return client, func() {
		_ = conn.Close()
		server.Stop()
		_ = listener.Close()
	}
}

func TestExtensionProxyRuntimeHTTPAndStream(t *testing.T) {
	gin.SetMode(gin.TestMode)

	client, cleanup := newExtensionRuntimeClient(t, &pluginRuntimeExtension{
		id: "demo",
		routes: func(r sdk.RouteRegistrar) {
			r.Handle(http.MethodPost, "/echo", func(w http.ResponseWriter, req *http.Request) {
				body, _ := io.ReadAll(req.Body)
				w.Header().Set("Content-Type", "text/plain; charset=utf-8")
				w.Header().Set("X-Allowed", "yes")
				w.Header().Set("X-Seen-Entry", req.Header.Get("X-Airgate-Entry"))
				w.Header().Set("X-Seen-Host", req.Header.Get("X-Forwarded-Host"))
				w.Header().Set("Set-Cookie", "blocked=1")
				w.WriteHeader(http.StatusCreated)
				_, _ = w.Write([]byte(req.Method + ":" + req.URL.RawQuery + ":" + string(body)))
			})
			r.Handle(http.MethodGet, "/stream", func(w http.ResponseWriter, _ *http.Request) {
				w.Header().Set("Content-Type", "text/event-stream")
				w.Header().Set("Connection", "keep-alive")
				w.WriteHeader(http.StatusAccepted)
				_, _ = w.Write([]byte("data: one\n\n"))
				if flusher, ok := w.(http.Flusher); ok {
					flusher.Flush()
				}
				_, _ = w.Write([]byte("data: two\n\n"))
			})
			r.Handle(http.MethodGet, "/", func(w http.ResponseWriter, req *http.Request) {
				w.Header().Set("X-Seen-Entry", req.Header.Get("X-Airgate-Entry"))
				_, _ = w.Write([]byte("named"))
			})
		},
	})
	defer cleanup()

	manager := NewManager(t.TempDir(), "debug", "", nil)
	manager.instances["demo"] = &PluginInstance{Name: "demo", Extension: client}
	proxy := NewExtensionProxy(manager)
	router := gin.New()
	router.Any("/api/v1/ext/:pluginName/*path", proxy.Handle)
	router.Any("/api/v1/ext-user/:pluginName/*path", proxy.Handle)
	router.Any("/status", proxy.HandleNamed("demo", "public"))

	recorder := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, "http://core.example.test/api/v1/ext-user/demo/echo?debug=1", strings.NewReader("payload"))
	req.Host = "core.example.test"
	router.ServeHTTP(recorder, req)
	if recorder.Code != http.StatusCreated || recorder.Body.String() != "POST:debug=1:payload" {
		t.Fatalf("echo response status=%d body=%q", recorder.Code, recorder.Body.String())
	}
	if recorder.Header().Get("X-Seen-Entry") != "user" || recorder.Header().Get("X-Seen-Host") != "core.example.test" {
		t.Fatalf("forwarded headers = %v", recorder.Header())
	}
	if recorder.Header().Get("X-Allowed") != "yes" || recorder.Header().Get("Set-Cookie") != "" {
		t.Fatalf("response header filtering failed: %v", recorder.Header())
	}

	recorder = httptest.NewRecorder()
	req = httptest.NewRequest(http.MethodGet, "/api/v1/ext/demo/stream", nil)
	req.Header.Set("Accept", "text/event-stream")
	router.ServeHTTP(recorder, req)
	if recorder.Code != http.StatusAccepted || !strings.Contains(recorder.Body.String(), "data: one") || !strings.Contains(recorder.Body.String(), "data: two") {
		t.Fatalf("stream response status=%d body=%q", recorder.Code, recorder.Body.String())
	}
	if recorder.Header().Get("Connection") != "" {
		t.Fatalf("blocked stream header leaked: %v", recorder.Header())
	}

	recorder = httptest.NewRecorder()
	req = httptest.NewRequest(http.MethodGet, "/status", nil)
	router.ServeHTTP(recorder, req)
	if recorder.Code != http.StatusOK || recorder.Body.String() != "named" || recorder.Header().Get("X-Seen-Entry") != "public" {
		t.Fatalf("named response status=%d headers=%v body=%q", recorder.Code, recorder.Header(), recorder.Body.String())
	}
}

func TestExtensionProxyRuntimeTransportErrors(t *testing.T) {
	gin.SetMode(gin.TestMode)

	client, cleanup := newExtensionRuntimeClient(t, &pluginRuntimeExtension{
		id: "demo",
		routes: func(r sdk.RouteRegistrar) {
			r.Handle(http.MethodGet, "/ok", func(w http.ResponseWriter, _ *http.Request) {
				_, _ = w.Write([]byte("ok"))
			})
		},
	})
	cleanup()

	manager := NewManager(t.TempDir(), "debug", "", nil)
	manager.instances["demo"] = &PluginInstance{Name: "demo", Extension: client}
	proxy := NewExtensionProxy(manager)
	router := gin.New()
	router.Any("/api/v1/ext/:pluginName/*path", proxy.Handle)

	recorder := httptest.NewRecorder()
	router.ServeHTTP(recorder, httptest.NewRequest(http.MethodGet, "/api/v1/ext/demo/ok", nil))
	if recorder.Code != http.StatusBadGateway || !strings.Contains(recorder.Body.String(), "extension") {
		t.Fatalf("closed unary response status=%d body=%q", recorder.Code, recorder.Body.String())
	}

	recorder = httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "/api/v1/ext/demo/ok", nil)
	req.Header.Set("Accept", "text/event-stream")
	router.ServeHTTP(recorder, req)
	if recorder.Code != http.StatusBadGateway || !strings.Contains(recorder.Body.String(), "extension") {
		t.Fatalf("closed stream response status=%d body=%q", recorder.Code, recorder.Body.String())
	}
}

func TestExtensionBackgroundTasksRuntime(t *testing.T) {
	ran := make(chan string, 2)
	client, cleanup := newExtensionRuntimeClient(t, &pluginRuntimeExtension{
		id: "demo",
		tasks: []sdk.BackgroundTask{
			{
				Name:     "sync",
				Interval: time.Millisecond,
				Handler: func(context.Context) error {
					ran <- "sync"
					return nil
				},
			},
			{
				Name:    "fail",
				Handler: func(context.Context) error { return errors.New("failed") },
			},
		},
	})
	defer cleanup()

	manager := NewManager(t.TempDir(), "debug", "", nil)
	manager.startExtensionBackgroundTasks(nil)
	manager.startExtensionBackgroundTasks(&PluginInstance{Name: "no-extension"})

	emptyClient, emptyCleanup := newExtensionRuntimeClient(t, &pluginRuntimeExtension{id: "empty"})
	defer emptyCleanup()
	manager.startExtensionBackgroundTasks(&PluginInstance{Name: "empty", Extension: emptyClient})

	inst := &PluginInstance{Name: "demo", Extension: client, backgroundTasks: client.BackgroundTasks()}
	manager.startExtensionBackgroundTasks(inst)
	if inst.stopBackground == nil {
		t.Fatal("stopBackground was not installed")
	}
	select {
	case got := <-ran:
		if got != "sync" {
			t.Fatalf("background task = %q, want sync", got)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("background task did not run")
	}
	inst.stopBackground()

}
