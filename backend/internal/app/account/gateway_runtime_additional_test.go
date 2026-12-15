package account

import (
	"context"
	"encoding/json/v2"
	"errors"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"google.golang.org/grpc"
	"google.golang.org/grpc/credentials/insecure"
	"google.golang.org/grpc/test/bufconn"

	"github.com/DevilGenius/airgate-sdk/execution"
	"github.com/DevilGenius/airgate-sdk/metering"
	"github.com/DevilGenius/airgate-sdk/protocol"
	"github.com/DevilGenius/airgate-sdk/protocol/generation"
	sdkgrpc "github.com/DevilGenius/airgate-sdk/runtimego/grpc"
	sdk "github.com/DevilGenius/airgate-sdk/sdkgo"

	"github.com/DevilGenius/airgate-core/internal/plugin"
)

type accountFakeGatewayPlugin struct {
	platform string
	models   []sdk.ModelInfo

	execute func(context.Context, execution.Request, execution.Sink) (execution.Result, error)
	handle  func(context.Context, string, string, string, http.Header, []byte) (int, http.Header, []byte, error)
}

func (p *accountFakeGatewayPlugin) Info() sdk.PluginInfo {
	return sdk.PluginInfo{ID: "fake-" + p.platform, Name: "Fake " + p.platform, Type: sdk.PluginTypeGateway}
}

func (p *accountFakeGatewayPlugin) Init(sdk.PluginContext) error  { return nil }
func (p *accountFakeGatewayPlugin) Start(context.Context) error   { return nil }
func (p *accountFakeGatewayPlugin) Stop(context.Context) error    { return nil }
func (p *accountFakeGatewayPlugin) Platform() string              { return p.platform }
func (p *accountFakeGatewayPlugin) Models() []sdk.ModelInfo       { return p.models }
func (p *accountFakeGatewayPlugin) Routes() []sdk.RouteDefinition { return nil }
func (p *accountFakeGatewayPlugin) ValidateAccount(context.Context, map[string]string) error {
	return nil
}

func (p *accountFakeGatewayPlugin) Describe(context.Context) (execution.Description, error) {
	d := execution.Description{ContractVersion: execution.ContractVersion, MeterSchemes: []metering.Scheme{generation.TokenMeter("chat")}}
	for kind, id := range map[string]protocol.ID{"apikey": "chat", "oauth": "responses"} {
		d.Templates = append(d.Templates, execution.Template{ID: kind, AccountType: kind, Interfaces: []execution.Endpoint{{Interface: protocol.Interface{Protocol: id, Operation: "generate", Transport: "http"}, HTTPPaths: generation.HTTPPaths(id), MeterScheme: generation.ChatTokens, MeterVersion: 1}}})
	}
	return d, nil
}
func (p *accountFakeGatewayPlugin) Execute(ctx context.Context, req execution.Request, sink execution.Sink) (execution.Result, error) {
	return p.execute(ctx, req, sink)
}

func (p *accountFakeGatewayPlugin) HandleWebSocket(context.Context, sdk.WebSocketConn) (sdk.ForwardOutcome, error) {
	return sdk.ForwardOutcome{}, sdk.ErrNotSupported
}

func (p *accountFakeGatewayPlugin) HandleRequest(ctx context.Context, method, path, query string, headers http.Header, body []byte) (int, http.Header, []byte, error) {
	if p.handle == nil {
		return http.StatusNotFound, nil, nil, nil
	}
	return p.handle(ctx, method, path, query, headers, body)
}

type accountGatewayRuntime struct {
	instance *plugin.PluginInstance
	cleanup  func()
}

func newAccountGatewayRuntime(t *testing.T, impl *accountFakeGatewayPlugin) accountGatewayRuntime {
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
	gateway, ok := rawClient.(*sdkgrpc.GatewayGRPCClient)
	if !ok {
		t.Fatalf("gateway client type = %T", rawClient)
	}

	return accountGatewayRuntime{
		instance: &plugin.PluginInstance{Name: impl.Info().ID, Platform: impl.platform, Gateway: gateway},
		cleanup: func() {
			_ = conn.Close()
			server.Stop()
			_ = listener.Close()
		},
	}
}

type accountGatewayCatalog struct {
	stubPluginCatalog
	instances map[string]*plugin.PluginInstance
}

func (c accountGatewayCatalog) GetPluginByPlatform(platform string) *plugin.PluginInstance {
	return c.instances[platform]
}

func TestTokenRefreshUpdatesProviderPlan(t *testing.T) {
	runtime := newAccountGatewayRuntime(t, &accountFakeGatewayPlugin{
		platform: "openai",
		handle: func(context.Context, string, string, string, http.Header, []byte) (int, http.Header, []byte, error) {
			body, _ := json.Marshal(map[string]any{"extra": map[string]string{"plan_type": "pro", "access_token": "new"}})
			return http.StatusOK, nil, body, nil
		},
	})
	defer runtime.cleanup()
	item := Account{ID: 9, Platform: "openai", Credentials: map[string]string{"plan_type": "team", "access_token": "old"}, Extra: map[string]any{"plan_type_locked": true}}
	var captured UpdateInput
	service := NewService(stubRepository{update: func(_ context.Context, _ int, input UpdateInput) (Account, error) {
		captured = input
		item.Credentials = input.Credentials
		return item, nil
	}}, accountGatewayCatalog{instances: map[string]*plugin.PluginInstance{"openai": runtime.instance}}, nil, nil)
	result, err := service.refreshToken(t.Context(), item, false)
	if err != nil {
		t.Fatal(err)
	}
	if result.PlanType != "pro" || captured.Credentials["plan_type"] != "pro" || captured.Credentials["access_token"] != "new" || !captured.AutomaticCredentials {
		t.Fatalf("result=%+v patch=%+v", result, captured)
	}
}

func TestTokenRefreshThroughGatewayPersistsCredentialsAndUsage(t *testing.T) {
	var mu sync.Mutex
	requestedPaths := make([]string, 0, 2)
	savedCredentials := map[string]string{}
	savedEmail := ""
	var tokenRequest tokenRefreshRequest
	var probeRequest map[string]any

	runtime := newAccountGatewayRuntime(t, &accountFakeGatewayPlugin{
		platform: "openai",
		handle: func(_ context.Context, method, path, _ string, _ http.Header, body []byte) (int, http.Header, []byte, error) {
			if method != http.MethodPost {
				t.Fatalf("method = %s, want POST", method)
			}
			mu.Lock()
			requestedPaths = append(requestedPaths, path)
			mu.Unlock()
			switch path {
			case "accounts/token-refresh":
				if err := json.Unmarshal(body, &tokenRequest); err != nil {
					t.Fatalf("token refresh request body: %v", err)
				}
				return http.StatusOK, nil, []byte(`{
					"expires_at":"2026-07-01T00:00:00Z",
					"extra":{"plan_type":"plus","email":"user@example.test","refresh_warning":"soon","empty_ignored":""}
				}`), nil
			case "usage/probe":
				if err := json.Unmarshal(body, &probeRequest); err != nil {
					t.Fatalf("probe request body: %v", err)
				}
				return http.StatusOK, nil, []byte(`{"credits":{"balance":12.5},"windows":[{"key":"5h","used_percent":30,"reset_after_seconds":3600}]}`), nil
			default:
				return http.StatusNotFound, nil, nil, nil
			}
		},
	})
	defer runtime.cleanup()

	writer := newStubStateWriter()
	service := NewService(stubRepository{
		findByID: func(_ context.Context, id int, opts LoadOptions) (Account, error) {
			if id != 9 || !opts.WithProxy {
				t.Fatalf("FindByID id=%d opts=%+v", id, opts)
			}
			return Account{
				ID:          id,
				Name:        "oauth",
				Platform:    "openai",
				Type:        "oauth",
				Credentials: map[string]string{"access_token": "old", "plan_type": "free"},
				Proxy:       &Proxy{Protocol: "http", Address: "127.0.0.1", Port: 65530},
			}, nil
		},
		update: func(_ context.Context, id int, input UpdateInput) (Account, error) {
			if id != 9 {
				t.Fatalf("Update id = %d, want 9", id)
			}
			if !input.HasEmail || input.Email == nil {
				t.Fatalf("Update email patch = %+v", input)
			}
			savedEmail = *input.Email
			savedCredentials = cloneStringMap(input.Credentials)
			return Account{
				ID:          id,
				Name:        "oauth",
				Email:       input.Email,
				Platform:    "openai",
				Type:        "oauth",
				Credentials: cloneStringMap(input.Credentials),
				Proxy:       &Proxy{Protocol: "http", Address: "127.0.0.1", Port: 65530},
			}, nil
		},
	}, accountGatewayCatalog{instances: map[string]*plugin.PluginInstance{"openai": runtime.instance}}, nil, writer)
	now := time.Date(2026, 6, 20, 10, 0, 0, 0, time.UTC)
	service.now = func() time.Time { return now }

	got, err := service.RefreshToken(t.Context(), 9)
	if err != nil {
		t.Fatalf("RefreshToken() error = %v", err)
	}
	if got.PlanType != "plus" || got.Email != "user@example.test" ||
		got.SubscriptionActiveUntil != "2026-07-01T00:00:00Z" || got.ReauthWarning != "soon" {
		t.Fatalf("RefreshToken() = %+v", got)
	}
	if savedEmail != "user@example.test" || savedCredentials["plan_type"] != "plus" || savedCredentials["email"] != "user@example.test" ||
		savedCredentials["subscription_active_until"] != "2026-07-01T00:00:00Z" ||
		savedCredentials["refresh_warning"] != "" || savedCredentials["empty_ignored"] != "" {
		t.Fatalf("saved credentials = %+v", savedCredentials)
	}
	if tokenRequest.Credentials["proxy_url"] == "" {
		t.Fatalf("token refresh request credentials should include proxy_url: %+v", tokenRequest.Credentials)
	}
	if probeRequest["id"].(float64) != 9 {
		t.Fatalf("probe request = %+v", probeRequest)
	}
	probeCredentials, ok := probeRequest["credentials"].(map[string]any)
	if !ok || probeCredentials["proxy_url"] != "http://127.0.0.1:65530" {
		t.Fatalf("probe request credentials = %+v", probeRequest["credentials"])
	}
	if !writer.routeRefreshed[9] {
		t.Fatalf("state writer refreshed=%+v", writer.routeRefreshed)
	}
	if info, ok := service.usage.getUsageInfoForAccount(t.Context(), 9); !ok || info.Credits == nil || info.Credits.Balance != 12.5 {
		t.Fatalf("usage cache info=%+v ok=%v", info, ok)
	}
	mu.Lock()
	paths := strings.Join(requestedPaths, ",")
	mu.Unlock()
	if paths != "accounts/token-refresh,usage/probe" {
		t.Fatalf("requested paths = %s", paths)
	}
}

func TestTokenRefreshGatewayErrorsAndWarnings(t *testing.T) {
	for _, tc := range []struct {
		name       string
		statusCode int
		body       string
		wantErr    error
	}{
		{name: "unsupported", statusCode: http.StatusNotFound, wantErr: ErrTokenRefreshUnsupported},
		{name: "reauth status", statusCode: http.StatusForbidden, body: `{"error_code":"other"}`, wantErr: ErrReauthRequired},
		{name: "reauth body", statusCode: http.StatusOK, body: `{"error_code":"reauth_required"}`, wantErr: ErrReauthRequired},
		{name: "http error", statusCode: http.StatusBadGateway, body: `{}`, wantErr: nil},
		{name: "bad json", statusCode: http.StatusOK, body: `{bad`, wantErr: nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			runtime := newAccountGatewayRuntime(t, &accountFakeGatewayPlugin{
				platform: "openai",
				handle: func(context.Context, string, string, string, http.Header, []byte) (int, http.Header, []byte, error) {
					return tc.statusCode, nil, []byte(tc.body), nil
				},
			})
			defer runtime.cleanup()

			recorder := &captureMonitorRecorder{}
			service := NewService(stubRepository{}, accountGatewayCatalog{instances: map[string]*plugin.PluginInstance{"openai": runtime.instance}}, nil, nil)
			service.SetMonitorRecorder(recorder)

			_, err := service.refreshToken(t.Context(), Account{
				ID: 7, Name: "oauth", Platform: "openai", Type: "oauth", Credentials: map[string]string{"access_token": "tok"},
			}, false)
			if tc.wantErr != nil {
				if !errors.Is(err, tc.wantErr) {
					t.Fatalf("refreshToken() error = %v, want %v", err, tc.wantErr)
				}
				return
			}
			if err == nil {
				t.Fatal("refreshToken() should fail")
			}
			if len(recorder.records) != 1 {
				t.Fatalf("monitor records = %+v, want one failure", recorder.records)
			}
		})
	}
}

func TestUsageProbeRetryDelayKeepsOriginalForbiddenHandling(t *testing.T) {
	var calls atomic.Int32
	runtime := newAccountGatewayRuntime(t, &accountFakeGatewayPlugin{
		platform: "openai",
		handle: func(_ context.Context, _ string, path, _ string, _ http.Header, _ []byte) (int, http.Header, []byte, error) {
			calls.Add(1)
			if path == "usage/probe" {
				return http.StatusOK, nil, []byte(`{"error":"HTTP 403: forbidden"}`), nil
			}
			return http.StatusOK, nil, []byte(`{"accounts":{},"errors":[{"id":7,"message":"HTTP 403: forbidden"}]}`), nil
		},
	})
	defer runtime.cleanup()
	item := Account{ID: 7, Platform: "openai", Type: "oauth", State: "active"}
	writer := newStubStateWriter()
	service := NewService(stubRepository{
		listAll:  func(context.Context, ListFilter) ([]Account, error) { return []Account{item}, nil },
		findByID: func(context.Context, int, LoadOptions) (Account, error) { return item, nil },
	}, accountGatewayCatalog{instances: map[string]*plugin.PluginInstance{"openai": runtime.instance}}, nil, writer)
	now := time.Now()
	service.now = func() time.Time { return now }
	ids := []int{item.ID}
	if _, running, err := service.GetAccountUsage(t.Context(), "openai", ids, false); err != nil || !running {
		t.Fatal(running, err)
	}
	deadline := time.Now().Add(3 * time.Second)
	for service.usage.usageProbesRunning(ids) {
		if time.Now().After(deadline) {
			t.Fatal("probe did not finish")
		}
		time.Sleep(time.Millisecond)
	}
	if writer.degraded[item.ID] != "HTTP 403: forbidden" {
		t.Fatal("probe did not preserve scheduler handling")
	}
	for i := range 10 {
		if _, running, err := service.GetAccountUsage(t.Context(), "", ids, i%2 == 0); err != nil || running {
			t.Fatal("cooldown should stop page polling", err)
		}
	}
	if _, err := service.GetSingleAccountUsage(t.Context(), item.ID, false); err != nil || calls.Load() != 1 {
		t.Fatal("automatic probe repeated", calls.Load(), err)
	}
	now = now.Add(usageProbeRetryDelay)
	if _, err := service.GetSingleAccountUsage(t.Context(), item.ID, false); err != nil || calls.Load() != 2 {
		t.Fatal("expected one retry after expiry", calls.Load(), err)
	}
	if _, err := service.GetSingleAccountUsage(t.Context(), item.ID, true); !errors.Is(err, ErrUsageRefresh) || !strings.Contains(err.Error(), "HTTP 403") || calls.Load() != 3 {
		t.Fatal("manual retry must send once and surface the failure", calls.Load(), err)
	}
}

func TestManualUsageRefreshRejectsFailedProbesWithoutReplacingCache(t *testing.T) {
	for _, tc := range []struct {
		name   string
		status int
		body   string
	}{
		{"plugin failure", 500, `{"error":"internal"}`},
		{"empty", 200, `{}`},
		{"timestamp only", 200, `{"updated_at":"2026-06-20T10:00:00Z","windows":[]}`},
		{"missing usage", 200, `{"error":"no rate_limits event"}`},
		{"server error with data", 200, `{"error":"HTTP 503: sensitive details","credits":{"balance":99}}`},
		{"batch error with data", 200, `{"accounts":{"7":{"credits":{"balance":99}}},"errors":[{"id":7,"message":"HTTP 502: sensitive details"}]}`},
		{"empty batch entry", 200, `{"accounts":{"7":{}}}`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var calls atomic.Int32
			runtime := newAccountGatewayRuntime(t, &accountFakeGatewayPlugin{platform: "openai",
				handle: func(context.Context, string, string, string, http.Header, []byte) (int, http.Header, []byte, error) {
					calls.Add(1)
					return tc.status, nil, []byte(tc.body), nil
				},
			})
			defer runtime.cleanup()
			writer := newStubStateWriter()
			service := NewService(stubRepository{findByID: func(context.Context, int, LoadOptions) (Account, error) {
				return Account{ID: 7, Platform: "openai", Type: "oauth", State: "active"}, nil
			}}, accountGatewayCatalog{instances: map[string]*plugin.PluginInstance{"openai": runtime.instance}}, nil, writer)
			service.usage.updateAccountUsageCache(t.Context(), "openai", 7, AccountUsageInfo{Credits: &AccountUsageCredits{Balance: 8}})
			got, err := service.GetSingleAccountUsage(t.Context(), 7, true)
			if !errors.Is(err, ErrUsageRefresh) || got != nil || strings.Contains(err.Error(), "sensitive") {
				t.Fatalf("manual refresh returned data=%v err=%v", got, err)
			}
			if tc.name == "server error with data" && !strings.Contains(err.Error(), "HTTP 503") {
				t.Fatal(err)
			}
			cached, err := service.GetSingleAccountUsage(t.Context(), 7, false)
			if err != nil || cached["credits"].(map[string]any)["balance"] != float64(8) || calls.Load() != 1 {
				t.Fatalf("cached=%v err=%v calls=%d", cached, err, calls.Load())
			}
			if len(writer.disabled)+len(writer.degraded) != 0 {
				t.Fatal("non-credential failure changed account state")
			}
		})
	}
}

func TestManualUsageRateLimitIsSuccessfulObservation(t *testing.T) {
	now := time.Now().Truncate(time.Second)
	later := now.Add(time.Hour)
	for _, tc := range []struct {
		name       string
		status     int
		body       string
		wantDelay  time.Duration
		wantWindow bool
	}{
		{"direct HTTP", 429, `{"error":{"type":"usage_limit_reached"}}`, 90 * time.Second, false},
		{"plugin error", 200, `{"error":"HTTP 429: usage_limit_reached"}`, time.Minute, false},
		{"batch error", 200, `{"errors":[{"id":7,"message":"HTTP 429"}]}`, time.Minute, false},
		{"partial window", 200, `{"rate_limited":true,"retry_after_seconds":300,"windows":[{"key":"5h","used_percent":14}]}`, 5 * time.Minute, true},
		{"full window", 200, `{"rate_limited":true,"retry_after_seconds":30,"windows":[{"key":"5h","used_percent":100,"reset_after_seconds":600}]}`, 10 * time.Minute, true},
		{"longer cooldown", 200, `{"rate_limited":true}`, time.Hour, false},
		{"disabled", 200, `{"rate_limited":true}`, 0, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			runtime := newAccountGatewayRuntime(t, &accountFakeGatewayPlugin{platform: "openai",
				handle: func(context.Context, string, string, string, http.Header, []byte) (int, http.Header, []byte, error) {
					return tc.status, http.Header{"Retry-After": {"90"}}, []byte(tc.body), nil
				},
			})
			defer runtime.cleanup()
			writer := newStubStateWriter()
			item := Account{ID: 7, Platform: "openai", Type: "oauth", State: "active"}
			if tc.name == "longer cooldown" {
				item.State, item.StateUntil = "rate_limited", &later
			}
			if tc.name == "disabled" {
				item.State = "disabled"
			}
			service := NewService(stubRepository{findByID: func(context.Context, int, LoadOptions) (Account, error) {
				return item, nil
			}}, accountGatewayCatalog{instances: map[string]*plugin.PluginInstance{"openai": runtime.instance}}, nil, writer)
			service.now = func() time.Time { return now }
			service.usage.updateAccountUsageCache(t.Context(), "openai", 7, AccountUsageInfo{Credits: &AccountUsageCredits{Balance: 8}})
			got, err := service.GetSingleAccountUsage(t.Context(), 7, true)
			if err != nil || got["rate_limited"] != true || (got["windows"] != nil) != tc.wantWindow {
				t.Fatal(got, err)
			}
			if writer.cleared[7] || len(writer.disabled)+len(writer.degraded) != 0 {
				t.Fatal("429 cleared or disabled the account")
			}
			until := writer.rateLimited[7]
			if tc.wantDelay == 0 && until != nil || tc.wantDelay != 0 && (until == nil || !until.Equal(now.Add(tc.wantDelay))) {
				t.Fatalf("cooldown until %v, want delay %v", until, tc.wantDelay)
			}
			cached, ok := service.usage.getUsageInfoForAccount(t.Context(), 7)
			if !ok || cached.RateLimited || cached.RetryAfterSeconds != 0 || !tc.wantWindow && (cached.Credits == nil || cached.Credits.Balance != 8) || (len(cached.Windows) > 0) != tc.wantWindow {
				t.Fatalf("unexpected cache: %+v", cached)
			}
		})
	}
}

func TestBatchUsageLimitOverridesPartialAndCachedWindows(t *testing.T) {
	runtime := newAccountGatewayRuntime(t, &accountFakeGatewayPlugin{platform: "openai",
		handle: func(context.Context, string, string, string, http.Header, []byte) (int, http.Header, []byte, error) {
			return 200, nil, []byte(`{"accounts":{"1":{"rate_limited":true,"retry_after_seconds":120},"2":{"windows":[{"key":"5h","used_percent":5}]},"3":{"windows":[{"key":"5h","used_percent":30}]}},"errors":[{"id":2,"message":"HTTP 429"},{"id":99,"message":"HTTP 429"}]}`), nil
		},
	})
	defer runtime.cleanup()
	writer := newStubStateWriter()
	service := NewService(stubRepository{}, accountGatewayCatalog{instances: map[string]*plugin.PluginInstance{"openai": runtime.instance}}, nil, writer)
	now := time.Now()
	service.now = func() time.Time { return now }
	until := now.Add(time.Hour)
	_, err := service.usage.fetchUpstreamUsageForAccounts(t.Context(), []Account{
		{ID: 1, Platform: "openai", Type: "oauth"},
		{ID: 2, Platform: "openai", Type: "oauth"},
		{ID: 3, Platform: "openai", Type: "oauth", State: "rate_limited", StateUntil: &until},
	})
	if err != nil || len(writer.rateLimited) != 2 || writer.rateLimited[1] == nil || !writer.rateLimited[1].Equal(now.Add(2*time.Minute)) || writer.rateLimited[2] == nil || len(writer.cleared) != 0 || len(writer.disabled) != 0 {
		t.Fatalf("err=%v limited=%v cleared=%v disabled=%v", err, writer.rateLimited, writer.cleared, writer.disabled)
	}
}

func TestUsageProbeThroughGatewayBatchAndFallback(t *testing.T) {
	var seenBodies [][]byte
	runtime := newAccountGatewayRuntime(t, &accountFakeGatewayPlugin{
		platform: "openai",
		handle: func(_ context.Context, _ string, path, _ string, _ http.Header, body []byte) (int, http.Header, []byte, error) {
			seenBodies = append(seenBodies, append([]byte(nil), body...))
			switch path {
			case "usage/accounts":
				return http.StatusOK, nil, []byte(`{
					"accounts":{
						"1":{"credits":{"balance":5},"windows":[{"key":"5h","used_percent":20,"reset_after_seconds":1200}]},
						"2":{"credits":{"balance":7}},
						"999":{"credits":{"balance":99}}
					},
					"errors":[{"id":1,"message":"HTTP 401 token expired"},{"id":2,"message":"disabled ignored"},{"id":3,"message":"pool ignored"}]
				}`), nil
			case "usage/probe":
				return http.StatusOK, nil, []byte(`{"errors":[{"id":4,"message":"probe soft error"}]}`), nil
			default:
				return http.StatusNotFound, nil, nil, nil
			}
		},
	})
	defer runtime.cleanup()

	writer := newStubStateWriter()
	service := NewService(stubRepository{}, accountGatewayCatalog{instances: map[string]*plugin.PluginInstance{"openai": runtime.instance}}, nil, writer)
	service.now = func() time.Time { return time.Date(2026, 6, 20, 10, 0, 0, 0, time.UTC) }

	usage, err := service.usage.fetchUpstreamUsageForAccounts(t.Context(), []Account{
		{ID: 1, Platform: "openai", Type: "oauth", State: "active", Credentials: map[string]string{"access_token": "a"}, Proxy: &Proxy{Protocol: "http", Address: "127.0.0.1", Port: 7890}},
		{ID: 2, Platform: "openai", Type: "oauth", State: "disabled", Credentials: map[string]string{"access_token": "b"}},
		{ID: 3, Platform: "openai", Type: "oauth", State: "active", UpstreamIsPool: true, Credentials: map[string]string{"access_token": "c", "proxy_url": "http://override:8080"}, Proxy: &Proxy{Protocol: "http", Address: "127.0.0.1", Port: 7891}},
		{ID: 4, Platform: "openai", Type: "apikey", State: "active", Credentials: map[string]string{"api_key": "sk"}},
		{ID: 5, Platform: "", Type: "oauth", State: "active", Credentials: map[string]string{"access_token": "d"}},
	})
	if err != nil {
		t.Fatalf("fetchUpstreamUsageForAccounts() error = %v", err)
	}
	if len(usage) != 3 || usage["1"].Credits == nil || usage["1"].Credits.Balance != 5 ||
		usage["3"].Credits != nil || usage["5"].Credits != nil || usage["999"].Credits != nil {
		t.Fatalf("usage = %+v", usage)
	}
	if writer.disabled[1] == "" || writer.disabled[2] != "" || writer.disabled[3] != "" {
		t.Fatalf("disabled markers = %+v", writer.disabled)
	}
	if len(seenBodies) == 0 || !strings.Contains(string(seenBodies[0]), `"id":1`) ||
		strings.Contains(string(seenBodies[0]), `"id":2`) || strings.Contains(string(seenBodies[0]), `"id":4`) ||
		!strings.Contains(string(seenBodies[0]), `"proxy_url":"http://127.0.0.1:7890"`) ||
		!strings.Contains(string(seenBodies[0]), `"proxy_url":"http://override:8080"`) {
		t.Fatalf("usage/accounts body = %s", string(seenBodies[0]))
	}

	probe := service.usage.fetchSingleAccountUsage(t.Context(), Account{ID: 4, Platform: "openai", Type: "oauth"})
	if !errors.Is(probe.err(4), ErrUsageRefresh) || len(probe.failures) != 1 || probe.info.Credits != nil {
		t.Fatalf("unexpected probe-only error result: %+v", probe)
	}

	runtime.cleanup()
	runtime = newAccountGatewayRuntime(t, &accountFakeGatewayPlugin{
		platform: "openai",
		handle: func(_ context.Context, _ string, path, _ string, _ http.Header, _ []byte) (int, http.Header, []byte, error) {
			if path == "usage/probe" {
				return http.StatusNotFound, nil, nil, nil
			}
			return http.StatusOK, nil, []byte(`{"accounts":{"4":{"credits":{"balance":8}}}}`), nil
		},
	})
	defer runtime.cleanup()
	service = NewService(stubRepository{}, accountGatewayCatalog{instances: map[string]*plugin.PluginInstance{"openai": runtime.instance}}, nil, nil)
	probe = service.usage.fetchSingleAccountUsage(t.Context(), Account{ID: 4, Platform: "openai", Type: "oauth"})
	if probe.err(4) != nil || len(probe.failures) != 0 || probe.info.Credits == nil || probe.info.Credits.Balance != 8 {
		t.Fatalf("unexpected batch fallback result: %+v", probe)
	}
}

func TestPrepareConnectivityTestRunsGatewayOutcomes(t *testing.T) {
	recorder := &captureMonitorRecorder{}
	stateWriter := newStubStateWriter()
	runtime := newAccountGatewayRuntime(t, &accountFakeGatewayPlugin{
		platform: "openai",
		models:   []sdk.ModelInfo{{ID: "gpt-test"}},
		execute: func(ctx context.Context, req execution.Request, sink execution.Sink) (execution.Result, error) {
			var body struct {
				Model  string `json:"model"`
				Input  string `json:"input"`
				Stream bool   `json:"stream"`
			}
			if json.Unmarshal(req.Input.Native.Body, &body) != nil || body.Model != "gpt-test" || !body.Stream || body.Input != "hi" || req.Protocol != "responses" || req.Account.ID != "11" || req.Model != "gpt-test" {
				t.Error("unexpected probe request")
			}
			result := execution.Result{Status: execution.Completed, Evidence: execution.Executed, Timing: execution.Timing{FirstEventMs: 125}, Usage: &metering.Measurement{Scheme: generation.ChatTokens, Version: 1}}
			if err := sink.Checkpoint(ctx, result.Snapshot(true)); err != nil {
				return result, err
			}
			return result, sink.Emit(ctx, protocol.Output{Native: &protocol.RawChunk{Data: []byte("streamed")}})
		},
	})
	defer runtime.cleanup()

	service := NewService(stubRepository{
		findByID: func(context.Context, int, LoadOptions) (Account, error) {
			return Account{ID: 11, Name: "oauth", Platform: "openai", Type: "oauth", Credentials: map[string]string{"access_token": "tok"}}, nil
		},
	}, accountGatewayCatalog{
		stubPluginCatalog: stubPluginCatalog{models: []sdk.ModelInfo{{ID: "gpt-test"}}},
		instances:         map[string]*plugin.PluginInstance{"openai": runtime.instance},
	}, nil, stateWriter)
	service.SetMonitorRecorder(recorder)

	service.SetPublishedModels(probeModelSource{"other-model"})
	if _, err := service.PrepareConnectivityTest(t.Context(), 11, "", 7); !errors.Is(err, ErrModelRequired) {
		t.Fatalf("empty GPT catalog should not default to a mapped target: %v", err)
	}
	service.SetPublishedModels(probeModelSource{"other-model", "gpt-test"})
	ct, err := service.PrepareConnectivityTest(t.Context(), 11, "", 7)
	if err != nil {
		t.Fatalf("PrepareConnectivityTest() error = %v", err)
	}
	rr := httptest.NewRecorder()
	timing, err := ct.RunWithTiming(t.Context(), rr)
	if err != nil {
		t.Fatalf("ConnectivityTest.Run() error = %v", err)
	}
	if timing.FirstEventMs != 125 || timing.DurationMs < 0 {
		t.Fatalf("ConnectivityTest timing = %+v", timing)
	}
	if rr.Code != http.StatusOK || rr.Body.String() != "streamed" {
		t.Fatalf("recorder code=%d body=%q", rr.Code, rr.Body.String())
	}
	if len(stateWriter.accountTestOutcomes) != 1 || stateWriter.accountTestOutcomes[0].accountID != 11 ||
		stateWriter.accountTestOutcomes[0].outcome.Status != execution.Completed {
		t.Fatalf("success state outcome = %+v", stateWriter.accountTestOutcomes)
	}
	if len(recorder.resolved) != 1 || recorder.resolved[0].SubjectID != "11" {
		t.Fatalf("resolved monitor events = %+v", recorder.resolved)
	}

	runtime.cleanup()
	runtime = newAccountGatewayRuntime(t, &accountFakeGatewayPlugin{
		platform: "openai",
		models:   []sdk.ModelInfo{{ID: "gpt-test"}},
		execute: func(context.Context, execution.Request, execution.Sink) (execution.Result, error) {
			result := execution.HTTPFailure(400, nil).WithUpstreamError([]byte(`{"error":{"type":"invalid_request_error","message":"bad model"}}`))
			result.Failure.Class, result.Failure.Scope = execution.ModelAccessDenied, execution.ScopeModelFamily
			result.Failure.Backoff = &execution.Backoff{StepsMS: []int64{60000, 180000}}
			return result, nil
		},
	})
	defer runtime.cleanup()

	stateWriter = newStubStateWriter()
	service = NewService(stubRepository{
		findByID: func(context.Context, int, LoadOptions) (Account, error) {
			return Account{ID: 12, Name: "oauth", Platform: "openai", Type: "oauth"}, nil
		},
	}, accountGatewayCatalog{
		stubPluginCatalog: stubPluginCatalog{models: []sdk.ModelInfo{{ID: "gpt-test"}}},
		instances:         map[string]*plugin.PluginInstance{"openai": runtime.instance},
	}, nil, stateWriter)
	service.SetMonitorRecorder(recorder)

	service.SetPublishedModels(probeModelSource{"gpt-test"})
	ct, err = service.PrepareConnectivityTest(t.Context(), 12, "", 7)
	if err != nil {
		t.Fatalf("PrepareConnectivityTest failure case error = %v", err)
	}
	err = ct.Run(t.Context(), httptest.NewRecorder())
	if err == nil || err.Error() != "HTTP 400: invalid_request_error: bad model" {
		t.Fatalf("ConnectivityTest.Run failure error = %v", err)
	}
	if len(stateWriter.accountTestOutcomes) != 1 || stateWriter.accountTestOutcomes[0].accountID != 12 ||
		stateWriter.accountTestOutcomes[0].outcome.Failure.Class != execution.ModelAccessDenied ||
		stateWriter.accountTestOutcomes[0].outcome.Failure.Scope != execution.ScopeModelFamily ||
		stateWriter.accountTestOutcomes[0].outcome.Failure.Backoff.Delay(2) != 3*time.Minute {
		t.Fatalf("failure state outcome = %+v", stateWriter.accountTestOutcomes)
	}
	if len(recorder.records) == 0 || recorder.records[len(recorder.records)-1].SubjectID != "12" || recorder.records[len(recorder.records)-1].Message != "bad model" {
		t.Fatalf("monitor failure records = %+v", recorder.records)
	}
}
