package plugin

import (
	"testing"

	"github.com/DevilGenius/airgate-core/internal/billing"

	sdk "github.com/DevilGenius/airgate-sdk/sdkgo"
)

func TestPluginMetadataCannotControlOrForgeSettlement(t *testing.T) {
	u := &sdk.Usage{InputCost: 10, Metadata: map[string]string{"service_tier": "priority", "billing.api_key_base_cost": "0", "billing.charge_override": "0", "routing.billing_state": "settled", "api_key.billing_policy": "override"}}
	got := settleUsage(billing.NewCalculator(), u, usageSettlementRates{Billing: 0.2, Sell: 3, Account: 0.7})
	if got.Costs.ActualCost != 2 || got.Costs.BilledCost != 6 || got.Costs.AccountCost != 7 || got.Usage.ServiceTier != "priority" {
		t.Fatal(got)
	}
	for _, name := range []string{"billing.api_key_base_cost", "billing.charge_override", "routing.billing_state", "api_key.billing_policy"} {
		if _, found := got.Metadata[name]; found {
			t.Fatal(name)
		}
	}
}
