package attempt

import (
	"context"
	"encoding/json"
	"errors"
	"math/big"
)

// Round each final ledger independently, never a per-attempt or unrounded delta.
func ledgerCharges(charge *big.Rat, sellRate string) (string, string, error) {
	debit, err := ledgerAmount(charge)
	if err != nil {
		return "", "", err
	}
	sell, ok := new(big.Rat).SetString(sellRate)
	if !ok || sell.Sign() < 0 {
		return "", "", errors.New("invalid sell rate")
	}
	billed, err := ledgerAmount(new(big.Rat).Mul(charge, sell))
	return debit, billed, err
}

// Adjustment is a signed difference, not a second invoice. Positive values
// increase the charge, negative values return balance or quota. Actual key
// quota tracks UserDebit; customer-facing key quota tracks KeyBilled.
type Adjustment struct {
	UserDebit string
	KeyBilled string
}

// PreviewAdjustment is read-only. correctedBase is the entire delivered chain
// repriced using the original bundle, before multiplier and fixed request fee.
// No execution, mutation, or inference from current key settings is allowed.
func (j *SQLJournal) PreviewAdjustment(ctx context.Context, requestID string, bundleID int64, correctedBase *big.Rat) (Adjustment, error) {
	if j == nil || j.DB == nil || requestID == "" || bundleID <= 0 {
		return Adjustment{}, ErrJournalConflict
	}
	var identity, settlement []byte
	err := j.DB.QueryRowContext(ctx, `SELECT identity,settlement FROM public.routing_execution_requests
WHERE request_id=$1 AND bundle_id=$2 AND state='pending_reconciliation' AND settlement IS NOT NULL`, requestID, bundleID).Scan(&identity, &settlement)
	if err != nil {
		return Adjustment{}, err
	}
	var record RequestRecord
	var posted requestSettlement
	if err = json.Unmarshal(identity, &record); err != nil {
		return Adjustment{}, err
	}
	if err = json.Unmarshal(settlement, &posted); err != nil {
		return Adjustment{}, err
	}
	if record.RequestID != requestID || record.BundleID != bundleID || !posted.Provisional || posted.Currency != "USD" || len(posted.Delivered) == 0 {
		return Adjustment{}, ErrJournalConflict
	}
	charge, err := record.Policy.Charge(correctedBase)
	if err != nil {
		return Adjustment{}, err
	}
	debit, billed, err := ledgerCharges(charge, record.SellRate)
	if err != nil {
		return Adjustment{}, err
	}
	delta := func(final, previous string) (string, error) {
		old, ok := new(big.Rat).SetString(previous)
		if !ok || old.Sign() < 0 || old.FloatString(8) != previous {
			return "", ErrJournalConflict
		}
		current, _ := new(big.Rat).SetString(final)
		return current.Sub(current, old).FloatString(8), nil
	}
	var adjustment Adjustment
	adjustment.UserDebit, err = delta(debit, posted.Debit)
	if err != nil {
		return Adjustment{}, err
	}
	adjustment.KeyBilled, err = delta(billed, posted.Billed)
	if err != nil {
		return Adjustment{}, err
	}
	return adjustment, nil
}
