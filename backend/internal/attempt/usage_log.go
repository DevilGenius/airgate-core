package attempt

import (
	"math"
	"math/big"
	"strconv"
	"time"

	"github.com/DevilGenius/airgate-core/internal/billing"
	"github.com/DevilGenius/airgate-sdk/metering"
)

// Transport metadata belongs to the logical request, not to a physical retry.
type UsageContext struct {
	UserEmail, Endpoint, Effort, UserAgent, IPAddress string
	Stream                                            bool
}

type usageSummary struct {
	record         billing.UsageRecord
	dimensionCosts map[string]*big.Rat
	accountCost    big.Rat
}

func newUsageSummary(root billing.RequestRecord, meta UsageContext, started time.Time) *usageSummary {
	rate, _ := strconv.ParseFloat(root.Policy.ChargeMultiplier, 64)
	sell, _ := strconv.ParseFloat(root.SellRate, 64)
	summary := &usageSummary{record: billing.UsageRecord{
		BillingEventID: "routing:" + root.RequestID, UserID: int(root.UserID), APIKeyID: int(root.APIKeyID), GroupID: int(root.GroupID),
		UserEmail: meta.UserEmail, Endpoint: meta.Endpoint, ReasoningEffort: meta.Effort, UserAgent: meta.UserAgent, IPAddress: meta.IPAddress, Stream: meta.Stream,
		RateMultiplier: rate, SellRate: sell, AccountRateMultiplier: 1, OccurredAt: started,
		UsageMetadata: map[string]string{
			"routing.request_id": root.RequestID, "routing.requested_model": root.RequestedModel,
			"routing.bundle_version_id": strconv.FormatInt(root.BundleID, 10), "routing.runtime_digest": root.RuntimeDigest,
			"routing.charge_price_key": root.ChargePriceKey,
		},
	}, dimensionCosts: make(map[string]*big.Rat)}
	if root.HostPlugin != "" {
		summary.record.UsageMetadata["routing.host_plugin"] = root.HostPlugin
		if root.OriginName != "" {
			summary.record.UsageMetadata["routing.plugin_name"] = root.OriginName
		}
	}
	return summary
}

func (s *usageSummary) identify(a AttemptRecord) {
	r := &s.record
	r.Platform = a.Platform
	r.Model = a.EffectiveModel
	if a.Effort != "" && r.ReasoningEffort != a.Effort {
		if r.ReasoningEffort != "" {
			r.UsageMetadata["routing.requested_effort"] = r.ReasoningEffort
		}
		r.ReasoningEffort = a.Effort
	}
	r.AccountID, _ = strconv.Atoi(a.AccountID)
	r.UsageMetadata["routing.route_id"] = a.RouteID
	r.UsageMetadata["routing.pool"] = a.Pool
	r.UsageMetadata["routing.layer"] = strconv.Itoa(a.Layer + 1)
	r.UsageMetadata["routing.execution_model"] = a.ExecutionModel
	r.UsageMetadata["routing.protocol"] = string(a.Interface.Protocol)
}

// Aggregate the delivered chain. Costs come from the original rate cards,
// not from the display counters (which cannot distinguish absent from zero).
func (s *usageSummary) observe(m *metering.Measurement) {
	if m == nil {
		return
	}
	r := &s.record
	add := func(dst *int, raw string) {
		if raw == "" {
			return
		}
		n, err := strconv.Atoi(raw)
		if err == nil && n >= 0 && n <= math.MaxInt-*dst {
			*dst += n
		} else {
			r.UsageMetadata["routing.counter_error"] = "true"
		}
	}
	addMetadata := func(key, raw string) {
		if raw != "" {
			n, _ := strconv.Atoi(r.UsageMetadata[key])
			add(&n, raw)
			r.UsageMetadata[key] = strconv.Itoa(n)
		}
	}
	for _, item := range m.Items {
		buckets := item.Dimensions
		switch m.Scheme {
		case "openai.images.outputs":
			// The per-image meter exposes the same exclusive token buckets as
			// observations. Never add the overlapping text/image breakdown.
			buckets = item.Attributes
			addMetadata("openai.image.count", item.Dimensions[metering.OutputImages])
			addMetadata("openai.image.input_text_tokens", item.Attributes["input_text_tokens"])
			addMetadata("openai.image.input_image_tokens", item.Attributes[metering.InputImageTokens])
		case "openai.api.tokens":
			addMetadata("openai.image.count", item.Dimensions[metering.OutputImages])
			addMetadata("openai.image.input_image_tokens", item.Attributes[metering.InputImageTokens])
		}
		if m.Scheme == "openai.api.tokens" || m.Scheme == "claude.messages.tokens" {
			for d, raw := range item.Dimensions {
				if name, ok := metering.ToolForDimension(d); ok {
					addMetadata("tool."+name+".count", raw)
				}
			}
		}
		if size := item.Attributes["image_size"]; size != "" {
			r.UsageMetadata["openai.image.size"] = size
		}
		add(&r.InputTokens, buckets["input"])
		add(&r.OutputTokens, buckets["output"])
		add(&r.CachedInputTokens, buckets["cache_read"])
		add(&r.CacheCreationTokens, buckets["cache_write"])
		add(&r.ReasoningOutputTokens, item.Attributes["reasoning_tokens"])
		if tier := item.Attributes["service_tier"]; tier != "" {
			if r.ServiceTier != "" && r.ServiceTier != tier {
				r.ServiceTier = "mixed"
			} else {
				r.ServiceTier = tier
			}
		}
	}
}

func (s *usageSummary) addCost(c recordedCost, actual *big.Rat) {
	if c.Actual.Currency == "USD" {
		s.accountCost.Add(&s.accountCost, actual)
	}
	for name, raw := range c.DimensionCosts {
		v, ok := new(big.Rat).SetString(raw)
		if !ok || v.Sign() < 0 {
			continue
		}
		if prev := s.dimensionCosts[name]; prev != nil {
			v.Add(v, prev)
		}
		s.dimensionCosts[name] = v
	}
}

func (s *usageSummary) priced(base *big.Rat, debit, billed string) (billing.RoutingAmounts, error) {
	total, err := billing.LedgerAmount(base)
	if err != nil {
		return billing.RoutingAmounts{}, err
	}
	account, err := billing.LedgerAmount(&s.accountCost)
	if err != nil {
		return billing.RoutingAmounts{}, err
	}
	r := &s.record
	r.TotalCost, _ = strconv.ParseFloat(total, 64)
	r.ActualCost, _ = strconv.ParseFloat(debit, 64)
	r.BilledCost, _ = strconv.ParseFloat(billed, 64)
	r.AccountCost, _ = strconv.ParseFloat(account, 64)
	// A continuation can use a different quantity band. Report its weighted
	// unit price instead of repricing merged quantities against another band.
	component := func(name string, count int) (float64, float64) {
		if v := s.dimensionCosts[name]; v != nil && count > 0 {
			cost, _ := v.Float64()
			price := cost * 1e6 / float64(count)
			if price >= 1e12 {
				price = 0
			} // unit price outside the legacy display column
			return cost, price
		}
		return 0, 0
	}
	for d, amount := range s.dimensionCosts {
		if name, ok := metering.ToolForDimension(d); ok && r.UsageMetadata["tool."+name+".count"] != "" {
			value, err := billing.LedgerAmount(amount)
			if err != nil {
				return billing.RoutingAmounts{}, err
			}
			r.UsageMetadata["tool."+name+".base_cost"] = value
		}
	}
	r.InputCost, r.InputPrice = component("input", r.InputTokens)
	r.OutputCost, r.OutputPrice = component("output", r.OutputTokens)
	r.CachedInputCost, r.CachedInputPrice = component("cache_read", r.CachedInputTokens)
	r.CacheCreationCost, r.CacheCreationPrice = component("cache_write", r.CacheCreationTokens)
	return billing.RoutingAmounts{Total: total, Debit: debit, Billed: billed, Account: account}, nil
}
