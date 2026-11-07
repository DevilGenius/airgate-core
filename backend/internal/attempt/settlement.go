package attempt

import (
	"errors"
	"math/big"

	"github.com/DevilGenius/airgate-core/internal/routingbundle"
)

// SettlementChain retains charge bases for the current delivered chain, and
// actual costs for every physical attempt. It never reprices or sums usage
// before tier selection: each attempt was already priced with its own totals.
type SettlementChain struct {
	actual   map[string]*big.Rat
	charge   *big.Rat
	currency string
	ids      []string
	seen     map[string]bool
}

func (s *SettlementChain) Add(id string, cost routingbundle.BaseCost) error {
	if id == "" || s.seen[id] || cost.Actual.Amount == nil || cost.Charge.Amount == nil || cost.Actual.Amount.Sign() < 0 || cost.Charge.Amount.Sign() < 0 || cost.Actual.Currency == "" || cost.Charge.Currency == "" {
		return errors.New("invalid or duplicate attempt cost")
	}
	if s.currency != "" && s.currency != cost.Charge.Currency {
		return errors.New("charge currency changed within request")
	}
	if s.actual == nil {
		s.actual = map[string]*big.Rat{}
		s.seen = map[string]bool{}
		s.charge = new(big.Rat)
	}
	s.currency = cost.Charge.Currency
	s.seen[id] = true
	if s.actual[cost.Actual.Currency] == nil {
		s.actual[cost.Actual.Currency] = new(big.Rat)
	}
	s.actual[cost.Actual.Currency].Add(s.actual[cost.Actual.Currency], cost.Actual.Amount)
	s.charge.Add(s.charge, cost.Charge.Amount)
	s.ids = append(s.ids, id)
	return nil
}

// Replaced is called only before uncommitted replay to a new execution chain.
// Necessary continuations do not reset the delivered chain.
func (s *SettlementChain) Replaced() {
	s.charge = new(big.Rat)
	s.ids = nil
}

type SettlementTotals struct {
	Actual            map[string]*big.Rat
	Charge            *big.Rat
	Currency          string
	DeliveredAttempts []string
}

func (s *SettlementChain) Delivered(policy routingbundle.Policy) (SettlementTotals, error) {
	if len(s.ids) == 0 || s.charge == nil {
		return SettlementTotals{}, errors.New("no metered delivered execution chain")
	}
	charge, err := policy.Charge(s.charge)
	if err != nil {
		return SettlementTotals{}, err
	}
	actual := make(map[string]*big.Rat, len(s.actual))
	for currency, amount := range s.actual {
		actual[currency] = new(big.Rat).Set(amount)
	}
	return SettlementTotals{Actual: actual, Charge: charge, Currency: s.currency, DeliveredAttempts: append([]string(nil), s.ids...)}, nil
}
