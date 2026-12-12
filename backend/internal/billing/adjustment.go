package billing

import (
	"errors"
	"math/big"
)

var ErrAdjustmentConflict = errors.New("settlement does not match correction")

// Adjustment is a signed difference, not a second invoice. Actual key quota
// tracks UserDebit; customer-facing quota tracks KeyBilled.
type Adjustment struct {
	UserDebit string `json:"user_debit"`
	KeyBilled string `json:"key_billed"`
}

type PostedRequest struct {
	Record RequestRecord
	Posted Settlement
}

type Revision struct {
	Final      Settlement
	BaseAmount string
	Delta      Adjustment
}

func difference(final, previous string) (string, error) {
	old, ok := new(big.Rat).SetString(previous)
	if !ok || old.Sign() < 0 || old.FloatString(8) != previous {
		return "", ErrAdjustmentConflict
	}
	current, _ := new(big.Rat).SetString(final)
	return current.Sub(current, old).FloatString(8), nil
}

// Reprice only an already debited provisional request. A pending request with
// no posting is not a zero-dollar sale. Preview and confirmation use this same
// calculation, including both independent ledger rounding boundaries.
func (p PostedRequest) reprice(id string, version int64, base *big.Rat) (Revision, error) {
	r := p.Record
	if _, err := r.Identity(); err != nil || r.RequestID != id || r.BundleID != version || !p.Posted.Provisional || p.Posted.Currency != "USD" || len(p.Posted.Delivered) == 0 {
		return Revision{}, ErrAdjustmentConflict
	}
	amount, err := LedgerAmount(base)
	if err != nil {
		return Revision{}, err
	}
	charge, err := r.Policy.Charge(base)
	if err != nil {
		return Revision{}, err
	}
	final, err := p.Posted.Price(charge, r.SellRate)
	if err != nil {
		return Revision{}, err
	}
	final.Provisional = false
	debit, err := difference(final.Debit, p.Posted.Debit)
	if err != nil {
		return Revision{}, err
	}
	billed, err := difference(final.Billed, p.Posted.Billed)
	if err != nil {
		return Revision{}, err
	}
	return Revision{Final: final, BaseAmount: amount, Delta: Adjustment{UserDebit: debit, KeyBilled: billed}}, nil
}
