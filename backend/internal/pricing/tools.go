package pricing

import (
	"errors"
	"math/big"
)

// ToolRate is compiled once, outside the request path. Tool fees are additive
// (not token tier inputs) and use the same exact arithmetic as base rates.
type ToolRate struct {
	sale, cost *big.Rat
}

func CompileToolRate(price, cost, per string) (ToolRate, error) {
	n, err := number(per)
	if err != nil || n.Sign() <= 0 || !n.IsInt() {
		return ToolRate{}, errors.New("positive integer per required")
	}
	sale, err := number(price)
	if err != nil {
		return ToolRate{}, err
	}
	actual, err := number(cost)
	if err != nil {
		return ToolRate{}, err
	}
	return ToolRate{sale: sale.Quo(sale, n), cost: actual.Quo(actual, n)}, nil
}

func (r ToolRate) WithCost(cost ToolRate) ToolRate {
	if r.sale == nil {
		r.sale = new(big.Rat)
	}
	r.cost = cost.cost
	return r
}

// WithTools binds only supplemental dimensions. A per-image Images endpoint
// or a standalone search endpoint already prices its required dimension.
func (b Binding) WithTools(rates map[string]ToolRate) (Binding, error) {
	for _, d := range b.source.definition.OptionalDimensions {
		rate, ok := rates[d]
		if !ok {
			continue
		}
		if b.actual.currency != "USD" && rate.cost.Sign() != 0 {
			return Binding{}, errors.New("USD tool costs require a USD execution cost card")
		}
		if b.saleTools == nil {
			b.saleTools, b.costTools = map[string]*big.Rat{}, map[string]*big.Rat{}
		}
		b.saleTools[d], b.costTools[d] = rate.sale, rate.cost
	}
	return b, nil
}
