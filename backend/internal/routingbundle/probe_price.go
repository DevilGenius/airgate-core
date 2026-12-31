package routingbundle

import (
	"errors"
	"fmt"
	"maps"
	"math/big"

	"github.com/DevilGenius/airgate-core/internal/pricing"
	"github.com/DevilGenius/airgate-sdk/metering"
)

// ProbeCard is the published physical model price. A direct account test has
// no logical request, route override, group sale policy or API key.
type ProbeCard struct {
	VersionID int64                 `json:"version_id"`
	Model     string                `json:"model"`
	Price     Price                 `json:"pricing"`
	ToolCosts map[string]string     `json:"tool_costs"`
	Tools     map[string]ToolPolicy `json:"tool_policies"`
}

var (
	ErrProbePriceMissing  = errors.New("no published price for physical model")
	ErrProbePriceConflict = errors.New("conflicting published probe costs")
)

// PriceProbe requires agreement on every measured dimension, not merely on
// the total. Never choose a price based on database or map iteration order.
func PriceProbe(cards []ProbeCard, model string, source metering.Scheme, usage metering.Measurement) (pricing.Cost, error) {
	if len(cards) == 0 {
		return pricing.Cost{}, ErrProbePriceMissing
	}
	var result pricing.Cost
	for i, card := range cards {
		if card.Model != model || card.Price.Currency != "USD" {
			return pricing.Cost{}, errors.New("probe requires an exact USD model price")
		}
		cost, err := card.calculate(source, usage)
		if err != nil {
			return pricing.Cost{}, fmt.Errorf("probe price version %d: %w", card.VersionID, err)
		}
		if i > 0 && !maps.EqualFunc(result.DimensionCosts, cost.DimensionCosts, func(a, b *big.Rat) bool { return a.Cmp(b) == 0 }) {
			return pricing.Cost{}, ErrProbePriceConflict
		}
		result = cost
	}
	return result, nil
}

func (card ProbeCard) calculate(source metering.Scheme, usage metering.Measurement) (pricing.Cost, error) {
	p := card.Price
	if err := p.normalizeMeter(); err != nil {
		return pricing.Cost{}, err
	}
	schema := source
	if !p.automatic() && (p.Scheme != source.ID || p.Version != source.Version) {
		var ok bool
		schema, ok = standardTokenMeters[schemeKey(p.Scheme, p.Version)]
		if !ok {
			return pricing.Cost{}, errors.New("unknown probe price meter")
		}
	}
	plan, err := pricing.Compile(pricing.Spec{Key: "model:" + card.Model, Currency: p.Currency, Scheme: schema.ID, Version: schema.Version, Rates: p.Rates, Tiering: p.Tiering}, schema)
	if err != nil {
		return pricing.Cost{}, err
	}
	bound, err := pricing.BindCost(source, plan)
	if err != nil {
		return pricing.Cost{}, err
	}
	tools, err := compileTools(card.Tools, nil)
	if err != nil {
		return pricing.Cost{}, err
	}
	costs, err := compileToolCosts(card.ToolCosts)
	if err != nil {
		return pricing.Cost{}, err
	}
	bound, err = tools.bind(bound, ExecutionProfile{}, source, costs, nil)
	if err != nil {
		return pricing.Cost{}, err
	}
	return bound.CalculateActual(usage)
}
