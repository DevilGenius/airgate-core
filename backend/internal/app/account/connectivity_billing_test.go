package account

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/DevilGenius/airgate-core/internal/billing"
	"github.com/DevilGenius/airgate-core/internal/plugin"
	"github.com/DevilGenius/airgate-core/internal/routingbundle"
	"github.com/DevilGenius/airgate-sdk/execution"
	"github.com/DevilGenius/airgate-sdk/metering"
)

type testConnectivityBilling struct {
	userID       int
	released     bool
	beginErr     error
	records      []billing.UsageRecord
	rates        []float64
	probe        plugin.ProbeResult
	prices       []routingbundle.ProbeCard
	contextErr   error
	beforeRecord func()
}

func (keys probeModelSource) PublishedProbePrices(_ context.Context, _ int, model string) ([]routingbundle.ProbeCard, error) {
	return []routingbundle.ProbeCard{{Model: model, VersionID: 5}}, nil
}

func (b *testConnectivityBilling) BeginProbe(userID int) (func(), error) {
	b.userID = userID
	return func() { b.released = true }, b.beginErr
}

func (b *testConnectivityBilling) RecordProbe(ctx context.Context, record billing.UsageRecord, probe plugin.ProbeResult, rates float64, cards []routingbundle.ProbeCard) (int, error) {
	b.probe, b.prices = probe, cards
	if b.beforeRecord != nil {
		b.beforeRecord()
	}
	b.contextErr = ctx.Err()
	b.records = append(b.records, record)
	b.rates = append(b.rates, rates)
	return 1, nil
}

func TestConnectivityUsageSettlement(t *testing.T) {
	for _, name := range []string{"success", "degraded", "cancelled-after-success", "cancelled-during-settlement", "cancelled-before-usage", "no-usage", "admission-denied"} {
		t.Run(name, func(t *testing.T) {
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			calls := 0
			biller := &testConnectivityBilling{}
			if name == "cancelled-during-settlement" || name == "cancelled-after-success" {
				// Cancel only after Usage has crossed the RPC boundary.
				biller.beforeRecord = cancel
			}
			if name == "admission-denied" {
				biller.beginErr = billing.ErrBillingBusy
			}
			runtime := newAccountGatewayRuntime(t, &accountFakeGatewayPlugin{
				platform: "openai",
				handle: func(context.Context, string, string, string, http.Header, []byte) (int, http.Header, []byte, error) {
					if name == "degraded" || name == "cancelled-after-success" || name == "cancelled-during-settlement" {
						return 200, nil, []byte(`{"enabled":true,"prompt":"compute","regexp":"^42$"}`), nil
					}
					return 200, nil, []byte(`{"enabled":false}`), nil
				},
				execute: func(context.Context, execution.Request, execution.Sink) (execution.Result, error) {
					calls++
					outcome := execution.Result{Status: execution.Completed, Evidence: execution.Executed, Usage: &metering.Measurement{Scheme: "openai.api.tokens", Version: 1, Items: []metering.Item{{Dimensions: map[string]string{"input": "7", metering.SearchRequests: "2"}, Attributes: map[string]string{"service_tier": "priority"}}}}}
					if name == "cancelled-before-usage" {
						cancel()
						return execution.Result{}, context.Canceled
					}
					if name == "cancelled-during-settlement" {
						outcome.Status = execution.Failed
						outcome.Failure = &execution.Failure{Class: execution.Transient}
					}
					if name == "no-usage" {
						outcome.Usage = nil
					}
					return outcome, nil
				},
			})
			defer runtime.cleanup()
			service := NewService(stubRepository{
				findByID: func(context.Context, int, LoadOptions) (Account, error) {
					return Account{ID: 11, Platform: "openai", Type: "apikey", RateMultiplier: 0.5}, nil
				},
				update: func(context.Context, int, UpdateInput) (Account, error) {
					if name != "degraded" {
						t.Fatal("unexpected cognition update")
					}
					return Account{ID: 11}, nil
				},
			}, accountGatewayCatalog{instances: map[string]*plugin.PluginInstance{"openai": runtime.instance}}, nil, nil)
			service.SetPublishedModels(probeModelSource{"model-test"})
			service.SetConnectivityTestBilling(biller)
			plan, err := service.PrepareConnectivityTest(ctx, 11, "model-test", 7)
			if err != nil {
				t.Fatal(err)
			}
			timing, err := plan.RunWithTiming(ctx, httptest.NewRecorder())
			if name == "admission-denied" {
				if !errors.Is(err, billing.ErrBillingBusy) || calls != 0 {
					t.Fatalf("err=%v calls=%d", err, calls)
				}
				return
			}
			if biller.userID != 7 || !biller.released {
				t.Fatalf("billing lifecycle: %+v", biller)
			}
			if name == "degraded" && (err == nil || timing.CognitionDegraded == nil || !*timing.CognitionDegraded) {
				t.Fatalf("expected cognition failure, timing=%+v err=%v", timing, err)
			}
			if name == "cancelled-after-success" && (!errors.Is(err, context.Canceled) || timing.CognitionDegraded != nil) {
				t.Fatalf("cancelled probe returned a cognition result: timing=%+v err=%v", timing, err)
			}
			if name == "cancelled-during-settlement" || name == "cancelled-before-usage" {
				if ctx.Err() != context.Canceled {
					t.Fatal("request context was not cancelled")
				}
			}
			if name == "no-usage" || name == "cancelled-before-usage" {
				if len(biller.records) != 0 {
					t.Fatal("invented usage")
				}
				return
			}
			if len(biller.records) != 1 || biller.contextErr != nil {
				t.Fatalf("billing=%+v", biller)
			}
			record := biller.records[0]
			if record.UserID != 7 || record.AccountID != 11 || record.APIKeyID != 0 || record.GroupID != 0 || record.UserEmail != "" {
				t.Fatalf("record=%+v", record)
			}
			if biller.probe.Meter.ID != "openai.api.tokens" || biller.probe.Usage.InputTokens != 7 || biller.probe.Usage.Metadata["service_tier"] != "priority" || biller.probe.Usage.Metadata["tool.web_search.count"] != "2" {
				t.Fatalf("lost physical measurement: %+v", biller.probe.Usage)
			}
			if biller.rates[0] != 0.5 || len(biller.prices) != 1 || biller.prices[0].Model != "model-test" {
				t.Fatalf("rates=%+v", biller.rates)
			}
		})
	}
}
