package account

import (
	"context"
	"encoding/json/v2"
	"errors"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/DevilGenius/airgate-core/internal/monitoring"
	"github.com/DevilGenius/airgate-core/internal/plugin"
	"github.com/DevilGenius/airgate-sdk/execution"
)

func TestProbeOverloadSurvivesRPCAndKeepsCache(t *testing.T) {
	const raw = `{"type":"response.failed","response":{"error":{"code":"server_overloaded","message":"Our servers are currently overloaded. Bearer private-token"}},"input":"private-prompt"}`
	failure := execution.MaintenanceFromResult(execution.Result{}.WithUpstreamError([]byte(raw)))
	failure.Model = "probe-model"
	failure.Failure.Scope = execution.ScopeModelFamily
	runtime := newAccountGatewayRuntime(t, &accountFakeGatewayPlugin{platform: "openai",
		handle: func(context.Context, string, string, string, http.Header, []byte) (int, http.Header, []byte, error) {
			return failure.Response(http.StatusOK)
		},
	})
	defer runtime.cleanup()
	writer, monitor := newStubStateWriter(), &captureMonitorRecorder{}
	s := NewService(stubRepository{findByID: func(context.Context, int, LoadOptions) (Account, error) {
		return Account{ID: 7, Platform: "openai", Type: "oauth", State: "active"}, nil
	}}, accountGatewayCatalog{instances: map[string]*plugin.PluginInstance{"openai": runtime.instance}}, nil, writer)
	s.SetMonitorRecorder(monitor)
	s.usage.updateAccountUsageCache(t.Context(), "openai", 7, AccountUsageInfo{Credits: &AccountUsageCredits{Balance: 8}})
	_, err := s.GetSingleAccountUsage(t.Context(), 7, true)
	if !errors.Is(err, ErrUsageRefresh) || !IsMaintenanceWarning(err) || !strings.Contains(err.Error(), "过载") || strings.Contains(err.Error(), "private") {
		t.Fatal(err)
	}
	if len(monitor.records) != 1 || monitor.records[0].Severity != monitoring.SeverityWarning || !strings.Contains(monitor.records[0].Message, "overloaded") || strings.Contains(monitor.records[0].Message, "private") {
		t.Fatalf("monitor: %+v", monitor.records)
	}
	if len(writer.disabled)+len(writer.degraded)+len(writer.rateLimited) != 0 || len(writer.accountTestOutcomes) != 1 || writer.accountTestOutcomes[0].model != "probe-model" {
		t.Fatalf("wrong scope: %+v", writer)
	}
	if info, ok := s.usage.getUsageInfoForAccount(t.Context(), 7); !ok || info.Credits == nil || info.Credits.Balance != 8 {
		t.Fatal("failed probe replaced the last successful observation")
	}
}

func TestUsageBatchRPCFailureIsMonitoredWithoutChangingAccountState(t *testing.T) {
	for _, tc := range []struct {
		name    string
		status  int
		payload string
		rpcErr  error
		failure *execution.MaintenanceFailure
		code    string
	}{
		{name: "transport", rpcErr: errors.New("private-rpc-error"), code: "transport"},
		{name: "non-200", status: 401, payload: `{"error":"private-detail"}`, code: "transport"},
		{name: "malformed", status: 200, payload: `{private`, code: "invalid_response"},
		{name: "structured", status: 502, failure: execution.MaintenanceHTTP(429, nil, nil), code: "rate_limited"},
		{name: "in-band", status: 200, failure: execution.MaintenanceHTTP(401, nil, nil), code: "authentication"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			runtime := newAccountGatewayRuntime(t, &accountFakeGatewayPlugin{platform: "openai", handle: func(_ context.Context, _, _, _ string, _ http.Header, body []byte) (int, http.Header, []byte, error) {
				var chunk []accountUsageRequest
				if err := json.Unmarshal(body, &chunk); err != nil {
					return 0, nil, nil, err
				}
				if len(chunk) == 1 {
					return 200, nil, []byte(`{"accounts":{"11":{"credits":{"balance":8}}}}`), nil
				}
				if tc.failure != nil {
					return tc.failure.Response(tc.status)
				}
				return tc.status, nil, []byte(tc.payload), tc.rpcErr
			}})
			defer runtime.cleanup()
			writer, monitor := newStubStateWriter(), &captureMonitorRecorder{}
			s := NewService(stubRepository{}, accountGatewayCatalog{instances: map[string]*plugin.PluginInstance{"openai": runtime.instance}}, nil, writer)
			s.SetMonitorRecorder(monitor)
			items := make([]Account, usageAccountsProbeBatchSize+1)
			for i := range items {
				items[i] = Account{ID: i + 1, Platform: "openai", Type: "oauth", State: "active"}
			}
			s.usage.updateAccountUsageCache(t.Context(), "openai", 1, AccountUsageInfo{Credits: &AccountUsageCredits{Balance: 7}})
			usage, err := s.usage.fetchUpstreamUsageForAccounts(t.Context(), items)
			if err != nil || usage["11"].Credits == nil || usage["11"].Credits.Balance != 8 {
				t.Fatal("successful chunk was lost", err)
			}
			s.usage.updateAccountUsageCaches(t.Context(), items, usage)
			if cached, ok := s.usage.getUsageInfoForAccount(t.Context(), 1); !ok || cached.Credits == nil || cached.Credits.Balance != 7 {
				t.Fatal("failed batch replaced cache")
			}
			if len(monitor.records) != usageAccountsProbeBatchSize || len(writer.disabled)+len(writer.degraded)+len(writer.cleared)+len(writer.rateLimited) != 0 {
				t.Fatal("wrong alert or state count", len(monitor.records), writer)
			}
			for i, event := range monitor.records {
				if event.AccountID == nil || *event.AccountID != i+1 || event.ErrorCode != "usage_batch_"+tc.code || strings.Contains(event.Message, "private") {
					t.Fatal(event)
				}
				if tc.rpcErr == nil && event.Detail["rpc_status"] != tc.status {
					t.Fatal(event.Detail)
				}
			}
		})
	}
}

func TestMaintenanceFailuresStayAccountScoped(t *testing.T) {
	writer := newStubStateWriter()
	s := NewService(stubRepository{}, nil, nil, writer)
	now := time.Now()
	s.now = func() time.Time { return now }
	limited := execution.MaintenanceHTTP(429, http.Header{"Retry-After": {"180"}}, nil)
	disabled := execution.MaintenanceHTTP(403, nil, nil)
	disabled.Failure.Class = execution.AccountDisabled
	batch := accountUsagePluginResponse{Errors: []accountUsageError{
		{ID: 1, Failure: limited}, {ID: 2, Failure: execution.MaintenanceHTTP(401, nil, nil)},
		{ID: 3, Failure: disabled}, {ID: 4, Failure: disabled}, {ID: 5, Failure: disabled},
	}}
	s.usage.applyUsageBatch(t.Context(), map[string]*Account{
		"1": {ID: 1}, "2": {ID: 2}, "3": {ID: 3}, "4": {ID: 4, UpstreamIsPool: true},
	}, batch, map[string]AccountUsageInfo{})
	if len(writer.disabled) != 2 || writer.disabled[2] == "" || writer.disabled[3] == "" || len(writer.rateLimited) != 1 || !writer.rateLimited[1].Equal(now.Add(180*time.Second)) {
		t.Fatal(writer)
	}
	body, err := json.Marshal(batch)
	if err != nil {
		t.Fatal(err)
	}
	got := parseUsageProbeResponse(1, 200, nil, body)
	if !got.info.RateLimited || got.info.RetryAfterSeconds != 180 || got.err(1) != nil {
		t.Fatal(got)
	}
	_, _, payload, _ := limited.Response(500)
	got = parseUsageProbeResponse(1, 500, nil, payload)
	if !got.info.RateLimited || got.info.RetryAfterSeconds != 180 || got.err(1) != nil {
		t.Fatal(got)
	}
}

func TestMaintenanceModelAndTokenErrorsAreSafe(t *testing.T) {
	runtime := newAccountGatewayRuntime(t, &accountFakeGatewayPlugin{platform: "openai",
		handle: func(context.Context, string, string, string, http.Header, []byte) (int, http.Header, []byte, error) {
			return execution.MaintenanceHTTP(503, nil, []byte(`{"error":{"code":"server_overloaded","message":"private"}}`)).Response(500)
		},
	})
	defer runtime.cleanup()
	s := NewService(stubRepository{}, accountGatewayCatalog{instances: map[string]*plugin.PluginInstance{"openai": runtime.instance}}, nil, nil)
	item := Account{ID: 7, Platform: "openai", Type: "oauth", Credentials: map[string]string{"access_token": "test"}}
	_, tokenErr := s.refreshToken(t.Context(), item, false)
	item.Type = "apikey"
	_, modelErr := s.apiKeyModels(t.Context(), item)
	for _, err := range []error{tokenErr, modelErr} {
		if !IsMaintenanceWarning(err) || !strings.Contains(err.Error(), "503") || strings.Contains(err.Error(), "private") || errors.Is(err, ErrReauthRequired) {
			t.Fatal(err)
		}
	}
}

func TestObserveUsageFailureDisablesRevokedAndExpiredTokensWithReason(t *testing.T) {
	writer, monitor := newStubStateWriter(), &captureMonitorRecorder{}
	s := NewService(stubRepository{}, nil, nil, writer)
	s.SetMonitorRecorder(monitor)

	revoked := execution.MaintenanceHTTP(http.StatusUnauthorized, nil, []byte(`{"error":{"code":"token_revoked","message":"Encountered invalidated oauth token for user, failing request"}}`))
	s.usage.observeUsageFailure(t.Context(), Account{ID: 9, Platform: "openai", Type: "oauth", State: "active"}, accountUsageError{ID: 9, Failure: revoked})
	if got := writer.disabled[9]; !strings.HasPrefix(got, "HTTP 401:") || !strings.Contains(got, "token_revoked") {
		t.Fatalf("expected revoked OAuth token to auto-disable with HTTP 401 reason, got %q", got)
	}

	expired := execution.MaintenanceHTTP(http.StatusUnauthorized, nil, []byte(`{"error":{"code":"token_expired","message":"Provided authentication token is expired"}}`))
	s.usage.observeUsageFailure(t.Context(), Account{ID: 10, Platform: "openai", Type: "oauth", State: "active"}, accountUsageError{ID: 10, Failure: expired})
	if got := writer.disabled[10]; !strings.HasPrefix(got, "HTTP 401:") || !strings.Contains(got, "token_expired") {
		t.Fatalf("expected expired OAuth token on usage_probe to auto-disable with HTTP 401 reason, got %q", got)
	}
}
