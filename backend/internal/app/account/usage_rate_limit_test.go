package account

import (
	"context"
	"net/http"
	"testing"
	"time"

	"github.com/DevilGenius/airgate-core/internal/plugin"
)

// Exercise the public refresh path so decoding, cache writes and account state
// are checked together, independently of the internal representation.
func TestUsageRefreshWindowDecisions(t *testing.T) {
	now := time.Now().UTC().Truncate(time.Second)
	for _, tc := range []struct {
		name, body string
		clear      bool
		cooldown   time.Duration
	}{
		{"credits only", `{"credits":{"balance":0}}`, false, 0},
		{"zero percent", `{"windows":[{"key":"5h","used_percent":0}]}`, true, 0},
		{"full without reset", `{"windows":[{"key":"5h","used_percent":100}]}`, false, 0},
		{"display only", `{"windows":[{"key":"5h","used_percent":100,"reset_seconds":400,"enforce_limit":false}]}`, true, 0},
		{"later enforced reset", `{"windows":[{"key":"5h","used_percent":100,"reset_seconds":120},{"key":"7d","used_percent":100,"reset_after_seconds":240},{"key":"extra","used_percent":100,"reset_seconds":500,"ignore_limit":true}]}`, false, 4 * time.Minute},
		{"explicit limit overrides display only", `{"rate_limited":true,"windows":[{"key":"5h","used_percent":100,"reset_seconds":400,"ignore_limit":true}]}`, false, time.Minute},
		{"bounded explicit limit", `{"rate_limited":true,"retry_after_seconds":999999999999}`, false, 7 * 24 * time.Hour},
	} {
		t.Run(tc.name, func(t *testing.T) {
			runtime := newAccountGatewayRuntime(t, &accountFakeGatewayPlugin{platform: "openai",
				handle: func(context.Context, string, string, string, http.Header, []byte) (int, http.Header, []byte, error) {
					return http.StatusOK, nil, []byte(tc.body), nil
				},
			})
			defer runtime.cleanup()
			writer := newStubStateWriter()
			service := NewService(stubRepository{findByID: func(context.Context, int, LoadOptions) (Account, error) {
				return Account{ID: 7, Platform: "openai", Type: "oauth", State: "active"}, nil
			}}, accountGatewayCatalog{instances: map[string]*plugin.PluginInstance{"openai": runtime.instance}}, nil, writer)
			service.now = func() time.Time { return now }
			got, err := service.GetSingleAccountUsage(t.Context(), 7, true)
			if err != nil || got["today_stats"] == nil || writer.cleared[7] != tc.clear {
				t.Fatalf("usage=%v err=%v cleared=%v", got, err, writer.cleared)
			}
			until := writer.rateLimited[7]
			if tc.cooldown == 0 {
				if until != nil {
					t.Fatalf("unexpected cooldown: %v", until)
				}
			} else if until == nil || until.Sub(now.Add(tc.cooldown)).Abs() > 5*time.Second {
				t.Fatalf("until=%v, want cooldown %v", until, tc.cooldown)
			}
		})
	}
}
