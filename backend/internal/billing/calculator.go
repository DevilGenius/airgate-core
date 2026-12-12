// Package billing persists usage and account balances. Bundle rate cards are
// compiled by internal/pricing; this calculator only applies scalar rates.
package billing

import "github.com/DevilGenius/airgate-core/internal/pkg/ratevalue"

type Calculator struct{}

func NewCalculator() *Calculator { return &Calculator{} }

type CalculateInput struct {
	InputCost, OutputCost, CachedInputCost, CacheCreationCost float64
	BillingRate, SellRate, AccountRate                        float64
}

type CalculateResult struct {
	InputCost, OutputCost, CachedInputCost, CacheCreationCost float64
	TotalCost, ActualCost, BilledCost, AccountCost            float64
	RateMultiplier, SellRate, AccountRateMultiplier           float64
}

// Calculate does not accept alternate charge bases, fixed fees, or provider
// overrides. A zero key sell rate does not alter the user's debit.
func (c *Calculator) Calculate(input CalculateInput) CalculateResult {
	total := ratevalue.SafeAddNonNegative(input.InputCost, input.OutputCost, input.CachedInputCost, input.CacheCreationCost)
	rate := ratevalue.NormalizeMultiplier(input.BillingRate, 1)
	account := ratevalue.NormalizeMultiplier(input.AccountRate, 1)
	sell := ratevalue.NormalizeSellMultiplier(input.SellRate, 1)
	debit := ratevalue.SafeMulNonNegative(total, rate)
	return CalculateResult{
		InputCost: input.InputCost, OutputCost: input.OutputCost, CachedInputCost: input.CachedInputCost, CacheCreationCost: input.CacheCreationCost,
		TotalCost: total, ActualCost: debit, BilledCost: ratevalue.SafeMulNonNegative(debit, sell), AccountCost: ratevalue.SafeMulNonNegative(total, account),
		RateMultiplier: rate, SellRate: sell, AccountRateMultiplier: account,
	}
}
