package plugin_test

import (
	"encoding/json/v2"
	"testing"

	"github.com/google/uuid"

	"github.com/DevilGenius/airgate-core/internal/billing"
	"github.com/DevilGenius/airgate-core/internal/infra/store/catalog"
	"github.com/DevilGenius/airgate-core/internal/plugin"
	"github.com/DevilGenius/airgate-core/internal/pricing"
	rb "github.com/DevilGenius/airgate-core/internal/routingbundle"
	"github.com/DevilGenius/airgate-core/internal/testdb/postgres"
	"github.com/DevilGenius/airgate-sdk/execution"
	"github.com/DevilGenius/airgate-sdk/metering"
	"github.com/DevilGenius/airgate-sdk/protocol"
	"github.com/DevilGenius/airgate-sdk/protocol/generation"
	sdk "github.com/DevilGenius/airgate-sdk/sdkgo"
)

func TestPostgresSystemProbe(t *testing.T) {
	db, client := postgres.Open(t, "AIRGATE_PROBE_EPHEMERAL_DSN", "airgate_probe_test", nil)
	ctx := t.Context()
	operator := client.User.Create().SetEmail("operator@test.invalid").SetPasswordHash("hash").SetBalance(10).SaveX(ctx)
	account := client.Account.Create().SetName("diagnostic").SetPlatform("openai").SetType("apikey").SaveX(ctx)
	group := client.Group.Create().SetName("paid").SaveX(ctx)
	key := client.APIKey.Create().SetName("paid").SetKeyHash("hash").SetUser(operator).SetGroup(group).SaveX(ctx)
	meter := generation.TokenMeter("chat")
	ep := execution.Endpoint{Interface: protocol.Interface{Protocol: "chat", Operation: "generate", Transport: "http"}, HTTPPaths: generation.HTTPPaths("chat"), MeterScheme: meter.ID, MeterVersion: 1}
	discovery, err := rb.NewDiscovery(map[string]execution.Description{"openai": {MeterSchemes: []metering.Scheme{meter}, Templates: []execution.Template{{ID: "api_key", AccountType: "apikey", Interfaces: []execution.Endpoint{ep}}}}})
	if err != nil {
		t.Fatal(err)
	}
	const model = "gpt-6.3-astra"
	price := rb.Price{Currency: "USD", Scheme: meter.ID, Version: 1}
	for dim, n := range map[string]string{"input": "8", "output": "40", "cache_read": "0.4", "cache_write": "10"} {
		price.Rates = append(price.Rates, pricing.Rate{Dimension: dim, Amount: n, Per: "1000000"})
	}
	cfg := rb.Catalog{Models: []rb.Model{{Key: model, Enabled: true, Pricing: price}}, Requests: []rb.RequestModel{{Key: model, Layers: []rb.RouteLayer{{MaxAttempts: 1, Routes: []rb.Route{{Key: "physical", Platform: "openai", ExecutionTemplate: "api_key", Pool: "default", Model: model, UpstreamModel: model}}}}}}}
	raw, err := json.Marshal(cfg)
	if err != nil {
		t.Fatal(err)
	}
	repo := catalog.New(db)
	id, err := repo.CreateDraft(ctx, nil, "probe", raw, "test")
	if err != nil {
		t.Fatal(err)
	}
	pub := rb.Publisher{Store: repo, Validation: discovery}
	if _, err = pub.PublishDraft(ctx, repo, id, 1, uuid.NewString()); err != nil {
		t.Fatal(err)
	}
	cards, err := repo.PublishedProbePrices(ctx, account.ID, model)
	if err != nil || len(cards) != 1 {
		t.Fatalf("prices=%d err=%v", len(cards), err)
	}
	measurement := &metering.Measurement{Scheme: meter.ID, Version: 1, Complete: true, Items: []metering.Item{{Dimensions: map[string]string{"input": "235", "output": "672", "cache_read": "0", "cache_write": "0"}}}}
	r := billing.NewRecorder(client, 1)
	defer r.Stop()
	b := plugin.NewForwardUsageBilling(billing.NewCalculator(), r, nil)
	probe := plugin.ProbeResult{Meter: meter, Execution: execution.Result{Usage: measurement}, Usage: &sdk.Usage{Model: model, InputTokens: 235, OutputTokens: 672}}
	if _, err = b.RecordProbe(ctx, billing.UsageRecord{UserID: operator.ID, AccountID: account.ID, Platform: "openai", Model: model}, probe, 0.5, cards); err != nil {
		t.Fatal(err)
	}
	for _, query := range []string{
		`SELECT count(*)=1 FROM usage_logs WHERE user_usage_logs IS NULL AND api_key_usage_logs IS NULL AND user_id_snapshot=0 AND input_price=8 AND output_price=40 AND total_cost=0.02876 AND actual_cost=0.02876 AND billed_cost=0.02876 AND account_cost=0.01438`,
		`SELECT count(*)=1 FROM usage_hourly_rollups WHERE user_id=0 AND actual_cost=0.02876 AND requests=1`,
		`SELECT count(*)=1 FROM usage_api_key_hourly_rollups WHERE user_id=0 AND api_key_id=0 AND billed_cost=0.02876 AND requests=1`,
	} {
		var ok bool
		if err := db.QueryRowContext(ctx, query).Scan(&ok); err != nil || !ok {
			t.Fatalf("%s: %v", query, err)
		}
	}
	if client.User.GetX(ctx, operator.ID).Balance != 10 || client.APIKey.GetX(ctx, key.ID).UsedQuota != 0 {
		t.Fatal("real payer was debited")
	}
}
