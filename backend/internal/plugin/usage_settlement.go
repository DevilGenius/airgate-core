package plugin

import (
	"strings"

	"github.com/DevilGenius/airgate-core/internal/billing"
	sdk "github.com/DevilGenius/airgate-sdk/sdkgo"
)

type ForwardUsageRates struct{ Billing, Sell, Account float64 }
type usageSettlementRates = ForwardUsageRates
type usageSettlement struct {
	Usage    usageSnapshot
	Costs    billing.CalculateResult
	Metadata map[string]string
}

// Diagnostics using Forward cannot supply overrides or impersonate the root
// journal. Billable generation goes through attempt.Runner and DurableJournal.
func settleUsage(calculator *billing.Calculator, usage *sdk.Usage, rates usageSettlementRates) usageSettlement {
	snapshot := usageSnapshotFromSDK(usage)
	input := billing.CalculateInput{
		InputCost: snapshot.InputCost, OutputCost: snapshot.OutputCost,
		CachedInputCost: snapshot.CachedInputCost, CacheCreationCost: snapshot.CacheCreationCost,
		BillingRate: rates.Billing, SellRate: rates.Sell, AccountRate: rates.Account,
	}
	metadata := usageMetadataFromSDK(usage, snapshot)
	for key := range metadata {
		if strings.HasPrefix(key, "billing.") || strings.HasPrefix(key, "routing.") || strings.HasPrefix(key, "api_key.billing_") {
			delete(metadata, key)
		}
	}
	return usageSettlement{Usage: snapshot, Costs: calculator.Calculate(input), Metadata: metadata}
}
