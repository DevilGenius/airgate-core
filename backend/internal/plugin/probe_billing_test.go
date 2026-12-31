package plugin

import (
	"strconv"
	"testing"

	"github.com/DevilGenius/airgate-core/internal/billing"
	"github.com/DevilGenius/airgate-core/internal/pricing"
	"github.com/DevilGenius/airgate-core/internal/routegraph"
	"github.com/DevilGenius/airgate-core/internal/routingbundle"
	"github.com/DevilGenius/airgate-core/internal/testdb"
	"github.com/DevilGenius/airgate-sdk/execution"
	"github.com/DevilGenius/airgate-sdk/metering"
	"github.com/DevilGenius/airgate-sdk/protocol/generation"
	sdk "github.com/DevilGenius/airgate-sdk/sdkgo"
)

func TestSystemProbeLedger(t *testing.T) {
	ctx := t.Context()
	db := testdb.OpenMemoryEnt(t, "system_probe_ledger")
	t.Cleanup(func() { _ = db.Close() })
	operator, err := db.User.Create().SetEmail("operator@example.com").SetPasswordHash("hash").SetBalance(0).Save(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if err := routegraph.RefreshUser(ctx, db, operator.ID); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { routegraph.RemoveUser(operator.ID) })
	account, err := db.Account.Create().SetName("test").SetPlatform("openai").Save(ctx)
	if err != nil {
		t.Fatal(err)
	}
	recorder := billing.NewRecorder(db, 1)
	t.Cleanup(recorder.Stop)
	b := NewForwardUsageBilling(billing.NewCalculator(), recorder, nil)
	release, err := b.BeginProbe(operator.ID)
	if err != nil {
		t.Fatal(err)
	}
	defer release()
	model := "gpt-6.3-astra"
	identity := billing.UsageRecord{UserID: operator.ID, UserEmail: operator.Email, AccountID: account.ID, Platform: "openai", Model: model, Endpoint: "/v1/chat/completions", Stream: true}
	meter := generation.TokenMeter("chat")
	card := routingbundle.ProbeCard{VersionID: 5, Model: model, Price: routingbundle.Price{Currency: "USD", Scheme: meter.ID, Version: 1}}
	for dim, price := range map[string]string{"input": "8", "output": "40", "cache_read": "0.4", "cache_write": "10"} {
		card.Price.Rates = append(card.Price.Rates, pricing.Rate{Dimension: dim, Amount: price, Per: "1000000"})
	}
	measurement := &metering.Measurement{Scheme: meter.ID, Version: 1, Complete: true, Items: []metering.Item{{Dimensions: map[string]string{"input": "235", "output": "672", "cache_read": "0", "cache_write": "0"}}}}
	probe := ProbeResult{Meter: meter, Execution: execution.Result{Usage: measurement}, Usage: &sdk.Usage{Model: model, InputTokens: 235, OutputTokens: 672, InputCost: 999, InputPrice: 999, Metadata: map[string]string{"meter_scheme": meter.ID}}}
	for _, tc := range []struct {
		name                string
		cards               []routingbundle.ProbeCard
		rate, base, account float64
		state               string
	}{
		{"reported record", []routingbundle.ProbeCard{card}, 1, 0.02876, 0.02876, "priced"},
		{"discounted account", []routingbundle.ProbeCard{card}, 0.5, 0.02876, 0.01438, "priced"},
		{"no price", nil, 1, 0, 0, "unpriced"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			id, err := b.RecordProbe(ctx, identity, probe, tc.rate, tc.cards)
			if err != nil {
				t.Fatal(err)
			}
			log, err := db.UsageLog.Get(ctx, id)
			if err != nil {
				t.Fatal(err)
			}
			if log.UserIDSnapshot != 0 || log.UserEmailSnapshot != "system" || log.UsageMetadata["probe.operator_id"] != strconv.Itoa(operator.ID) || log.UsageMetadata["probe.pricing"] != tc.state {
				t.Fatalf("wrong owner/price: %+v", log)
			}
			if log.TotalCost != tc.base || log.BilledCost != tc.base || log.ActualCost != tc.base || log.AccountCost != tc.account || log.AccountRateMultiplier != tc.rate {
				t.Fatalf("wrong charges: %+v", log)
			}
			if tc.base > 0 && (log.InputPrice != 8 || log.OutputPrice != 40 || log.InputCost != 0.00188 || log.OutputCost != 0.02688) {
				t.Fatalf("wrong dimensions: %+v", log)
			}
			if log.QueryUser().ExistX(ctx) || log.QueryAPIKey().ExistX(ctx) || log.QueryGroup().ExistX(ctx) || !log.QueryAccount().ExistX(ctx) {
				t.Fatal("incorrect foreign keys")
			}
			if db.User.GetX(ctx, operator.ID).Balance != 0 {
				t.Fatal("debited operator")
			}
		})
	}
	identity.APIKeyID = 1
	if _, err = b.RecordProbe(ctx, identity, probe, 1, nil); err == nil {
		t.Fatal("accepted real key for system probe")
	}
}
