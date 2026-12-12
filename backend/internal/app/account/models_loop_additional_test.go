package account

import (
	"context"
	"errors"
	"net/http"
	"sync/atomic"
	"testing"
	"time"

	"github.com/DevilGenius/airgate-core/internal/plugin"
)

func TestStartTokenRefreshLoopRunsInitialRefresh(t *testing.T) {
	called := make(chan struct{})
	service := NewService(stubRepository{
		listAll: func(context.Context, ListFilter) ([]Account, error) {
			close(called)
			return nil, errors.New("stop after initial list")
		},
	}, stubPluginCatalog{}, nil, nil)

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	service.StartTokenRefreshLoop(ctx)

	select {
	case <-called:
	case <-time.After(2 * time.Second):
		t.Fatal("token refresh loop did not run initial refresh")
	}
}

func TestClaudeAPIKeyUsesUpstreamForListAndDefaultOnly(t *testing.T) {
	var calls atomic.Int32
	runtime := newAccountGatewayRuntime(t, &accountFakeGatewayPlugin{platform: "claude", handle: func(_ context.Context, method, path, _ string, _ http.Header, _ []byte) (int, http.Header, []byte, error) {
		if method != http.MethodPost || path != "accounts/models" {
			t.Errorf("unexpected call: %s %s", method, path)
		}
		calls.Add(1)
		return http.StatusOK, nil, []byte(`[{"id":"custom-model","name":"Custom"}]`), nil
	}})
	defer runtime.cleanup()
	service := NewService(stubRepository{findByID: func(context.Context, int, LoadOptions) (Account, error) {
		return Account{ID: 1, Platform: "claude", Type: "apikey", Credentials: map[string]string{"api_key": "test"}}, nil
	}}, accountGatewayCatalog{instances: map[string]*plugin.PluginInstance{"claude": runtime.instance}}, nil, nil)
	service.SetPublishedModels(probeModelSource{"claude-route"})
	models, err := service.GetModels(t.Context(), 1)
	if err != nil || len(models) != 1 || models[0] != (Model{ID: "custom-model", Name: "Custom"}) {
		t.Fatalf("models=%+v error=%v", models, err)
	}
	for requested, want := range map[string]string{"": "custom-model", "explicit": "explicit"} {
		plan, err := service.PrepareConnectivityTest(t.Context(), 1, requested, 7)
		if err != nil || plan.ModelID != want {
			t.Fatalf("model=%q plan=%+v error=%v", requested, plan, err)
		}
	}
	if calls.Load() != 2 {
		t.Fatalf("upstream calls=%d", calls.Load())
	}
}
