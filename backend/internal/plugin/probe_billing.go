package plugin

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"math/big"
	"strconv"
	"strings"

	"github.com/DevilGenius/airgate-core/internal/billing"
	"github.com/DevilGenius/airgate-core/internal/pricing"
	"github.com/DevilGenius/airgate-core/internal/routingbundle"
	"github.com/DevilGenius/airgate-sdk/metering"
)

// RecordProbe is intentionally separate from paid forwards. The operator is
// audit metadata only. All costs belong to the virtual system payer.
func (b *ForwardUsageBilling) RecordProbe(ctx context.Context, identity billing.UsageRecord, probe ProbeResult, rate float64, cards []routingbundle.ProbeCard) (int, error) {
	if probe.Usage == nil || probe.Execution.Usage == nil {
		return 0, nil
	}
	if b.recorder == nil {
		return 0, billing.ErrBillingBusy
	}
	if identity.APIKeyID != 0 || identity.GroupID != 0 {
		return 0, errors.New("direct probe cannot carry a sale identity")
	}
	// RunProbe supplies counters only. Do not accept money from SDK fields.
	observed := *probe.Usage
	observed.InputPrice, observed.OutputPrice, observed.CachedInputPrice, observed.CacheCreationPrice = 0, 0, 0, 0
	observed.InputCost, observed.OutputCost, observed.CachedInputCost, observed.CacheCreationCost = 0, 0, 0, 0
	r := settledForwardUsageRecord(b.calculator, identity, &observed, ForwardUsageRates{Billing: 1, Sell: 1, Account: rate})
	r.SystemProbe, r.UserID, r.UserEmail = true, 0, "system"
	meta := r.UsageMetadata
	meta["probe.operator_id"] = strconv.Itoa(identity.UserID)
	meta["probe.payer"] = "system"
	meta["probe.pricing"] = "unpriced"
	meta["probe.meter_version"] = strconv.Itoa(probe.Execution.Usage.Version)
	versions := make([]string, len(cards))
	for i, c := range cards {
		versions[i] = strconv.FormatInt(c.VersionID, 10)
	}
	if len(versions) > 0 {
		meta["probe.price_versions"] = strings.Join(versions, ",")
	}
	cost, err := routingbundle.PriceProbe(cards, r.Model, probe.Meter, *probe.Execution.Usage)
	if err == nil {
		err = applyProbeCost(&r, cost)
	}
	if err != nil {
		reason := "invalid_meter_or_price"
		switch {
		case errors.Is(err, routingbundle.ErrProbePriceMissing):
			reason = "missing_price"
		case errors.Is(err, routingbundle.ErrProbePriceConflict):
			reason = "conflicting_prices"
		}
		meta["probe.reason"] = reason
		slog.WarnContext(ctx, "account_probe_unpriced", "account_id", r.AccountID, "model", r.Model, "reason", reason, "error", err)
	}
	r.ActualCost, r.BilledCost = r.TotalCost, r.TotalCost
	id, err := b.recorder.RecordSync(ctx, r)
	if err == nil && b.scheduler != nil && r.AccountCost > 0 {
		b.scheduler.AddWindowCost(ctx, r.AccountID, r.AccountCost)
	}
	return id, err
}

// Use the original per-item/tier costs. Never reprice a merged token count or
// add reasoning tokens (a subset of output) a second time.
func applyProbeCost(record *billing.UsageRecord, cost pricing.Cost) error {
	r := *record
	amount := func(v *big.Rat) (float64, error) {
		text, err := billing.LedgerAmount(v)
		if err != nil {
			return 0, err
		}
		return strconv.ParseFloat(text, 64)
	}
	var err error
	if r.TotalCost, err = amount(cost.Amount); err != nil {
		return err
	}
	rate, ok := new(big.Rat).SetString(strconv.FormatFloat(r.AccountRateMultiplier, 'f', -1, 64))
	if !ok {
		return errors.New("invalid probe account rate")
	}
	if r.AccountCost, err = amount(new(big.Rat).Mul(cost.Amount, rate)); err != nil {
		return err
	}
	for _, dim := range []struct {
		name         string
		count        int
		price, value *float64
	}{
		{"input", r.InputTokens, &r.InputPrice, &r.InputCost}, {"output", r.OutputTokens, &r.OutputPrice, &r.OutputCost},
		{"cache_read", r.CachedInputTokens, &r.CachedInputPrice, &r.CachedInputCost}, {"cache_write", r.CacheCreationTokens, &r.CacheCreationPrice, &r.CacheCreationCost},
	} {
		v := cost.DimensionCosts[dim.name]
		if v == nil || v.Sign() == 0 {
			continue
		}
		if dim.count <= 0 {
			return fmt.Errorf("unrepresentable %s counter", dim.name)
		}
		if *dim.value, err = amount(v); err != nil {
			return err
		}
		if *dim.price, err = amount(new(big.Rat).Mul(v, big.NewRat(1_000_000, int64(dim.count)))); err != nil {
			return err
		}
	}
	for dimension, v := range cost.DimensionCosts {
		if tool, ok := metering.ToolForDimension(dimension); ok {
			r.UsageMetadata["tool."+tool+".base_cost"] = v.FloatString(8)
		}
	}
	r.UsageMetadata["probe.pricing"] = "priced"
	if cost.Provisional {
		r.UsageMetadata["probe.pricing"] = "provisional"
	}
	*record = r
	return nil
}
