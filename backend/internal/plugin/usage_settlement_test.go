package plugin

import (
	"net/http"
	"testing"

	"github.com/DevilGenius/airgate-core/internal/auth"
	"github.com/DevilGenius/airgate-core/internal/billing"
	"github.com/DevilGenius/airgate-core/internal/routing"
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

func TestNeitherClientNorGroupCanInjectPricingHeaders(t *testing.T) {
	const price = "X-Airgate-Plugin-Openai-Image-Price-1k"
	const policy = "X-Airgate-Plugin-Openai-Basispoints-Standard-Key-Billing"
	source := http.Header{price: {"0"}, policy: {"true"}}
	settings := map[string]map[string]string{"openai": {"image_PRICE.1k": "0.03", "basispoints_standard_key_billing": "true"}, "claude": {"claude_code_only": "true"}}
	for _, h := range []http.Header{buildHeaders(source, &auth.APIKeyInfo{GroupPluginSettings: settings}), hostForwardHeaders(hostForwardRequest{Headers: map[string]any{price: "0", policy: "true"}}, routing.Candidate{GroupPluginSettings: settings})} {
		if h.Get(price) != "" || h.Get(policy) != "" || h.Get("X-Airgate-Plugin-Claude-Claude-Code-Only") != "true" {
			t.Fatal(h)
		}
	}
}
