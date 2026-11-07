package attempt

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"math/big"
	"regexp"

	"github.com/DevilGenius/airgate-core/internal/routingbundle"
)

// RequestRecord is Core-owned immutable settlement context. SellRate comes
// from authenticated key configuration, never from the incoming request body.
type RequestRecord struct {
	RequestID                                   string
	BundleID, GroupID, UserID, APIKeyID         int64
	RequestedModel, MappedModel, EffectiveModel string
	Policy                                      routingbundle.Policy
	SellRate                                    string
}

var settlementDecimal = regexp.MustCompile(`^(0|[1-9][0-9]*)(\.[0-9]{1,12})?$`)

func requestIdentity(record RequestRecord) ([]byte, error) {
	if record.RequestID == "" || record.BundleID <= 0 || record.GroupID <= 0 || record.UserID <= 0 || record.APIKeyID <= 0 || record.RequestedModel == "" || record.MappedModel == "" || record.EffectiveModel == "" || len(record.SellRate) > 32 || !settlementDecimal.MatchString(record.SellRate) {
		return nil, errors.New("invalid root settlement identity")
	}
	rate, ok := new(big.Rat).SetString(record.SellRate)
	if !ok || rate.Cmp(big.NewRat(100, 1)) > 0 {
		return nil, errors.New("invalid key sell rate")
	}
	if _, err := record.Policy.Charge(new(big.Rat)); err != nil {
		return nil, err
	}
	return json.Marshal(record)
}

func (j *SQLJournal) BeginRequest(ctx context.Context, record RequestRecord) error {
	if j == nil || j.DB == nil {
		return errors.New("request journal unavailable")
	}
	identity, err := requestIdentity(record)
	if err != nil {
		return err
	}
	// Admission authenticates limits; this ownership guard prevents attaching
	// costs to another user's key. Duplicate root IDs never authorize a resend.
	result, err := j.DB.ExecContext(ctx, `INSERT INTO public.routing_execution_requests(request_id,bundle_id,identity)
SELECT $1,$2,$3::jsonb FROM public.api_keys k JOIN public.users u ON u.id=k.user_api_keys
WHERE k.id=$4 AND u.id=$5 AND k.status='active' AND u.status='active'
AND u.balance > 0 AND (k.quota_usd <= 0 OR k.used_quota < k.quota_usd)
AND (k.expires_at IS NULL OR k.expires_at > now())
ON CONFLICT(request_id) DO NOTHING`, record.RequestID, record.BundleID, string(identity), record.APIKeyID, record.UserID)
	if err != nil {
		return err
	}
	n, err := result.RowsAffected()
	if err != nil {
		return err
	}
	if n != 1 {
		return ErrJournalConflict
	}
	return nil
}

type requestSettlement struct {
	Delivered         []string          `json:"delivered_attempts"`
	Currency          string            `json:"currency"`
	Debit             string            `json:"user_debit"`
	Billed            string            `json:"key_billed"`
	Actual            map[string]string `json:"actual_costs"`
	ChargeNumerator   string            `json:"charge_numerator"`
	ChargeDenominator string            `json:"charge_denominator"`
}

func decodeExactCost(c exactCost) (*big.Rat, error) {
	if len(c.Numerator) > 4096 || len(c.Denominator) > 4096 || c.PriceKey == "" || c.Currency == "" {
		return nil, errors.New("invalid persisted cost")
	}
	n, ok := new(big.Int).SetString(c.Numerator, 10)
	if !ok || n.Sign() < 0 {
		return nil, errors.New("invalid cost numerator")
	}
	d, ok := new(big.Int).SetString(c.Denominator, 10)
	if !ok || d.Sign() <= 0 {
		return nil, errors.New("invalid cost denominator")
	}
	return new(big.Rat).SetFrac(n, d), nil
}

// Rounded once at root settlement, matching the existing USD decimal(20,8)
// ledger. Intermediate rates, per-attempt costs and sums remain exact.
func ledgerAmount(value *big.Rat) (string, error) {
	if value == nil || value.Sign() < 0 || value.Cmp(new(big.Rat).SetInt(new(big.Int).Exp(big.NewInt(10), big.NewInt(12), nil))) >= 0 {
		return "", errors.New("settlement outside ledger range")
	}
	text := value.FloatString(8)
	if text == "1000000000000.00000000" {
		return "", errors.New("rounded settlement outside ledger range")
	}
	return text, nil
}

func (j *SQLJournal) FinishRequest(ctx context.Context, record RequestRecord, delivered []string, completed bool, cause error) error {
	if j == nil || j.DB == nil {
		return errors.New("request journal unavailable")
	}
	identity, err := requestIdentity(record)
	if err != nil {
		return err
	}
	failure := ""
	if cause != nil {
		failure = cause.Error()
	}
	if len(failure) > 8192 {
		failure = failure[:8192]
	}
	intent, err := json.Marshal(struct {
		Delivered []string
		Completed bool
		Failure   string
	}{delivered, completed, failure})
	if err != nil {
		return err
	}
	hash := sha256.Sum256(intent)
	digest := hex.EncodeToString(hash[:])
	tx, err := j.DB.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	var state string
	var previous sql.NullString
	var same bool
	err = tx.QueryRowContext(ctx, `SELECT state,completion_digest,identity=$2::jsonb FROM public.routing_execution_requests WHERE request_id=$1 FOR UPDATE`, record.RequestID, string(identity)).Scan(&state, &previous, &same)
	if err != nil {
		return err
	}
	if !same {
		return ErrJournalConflict
	}
	if state != "started" {
		if previous.String != digest {
			return ErrJournalConflict
		}
		return tx.Commit()
	}
	rows, err := tx.QueryContext(ctx, `SELECT attempt_id,state,identity,outcome,base_cost FROM public.routing_execution_attempts WHERE request_id=$1 ORDER BY created_at,attempt_id FOR UPDATE`, record.RequestID)
	if err != nil {
		return err
	}
	wanted := make(map[string]bool, len(delivered))
	for _, id := range delivered {
		if id == "" || wanted[id] {
			rows.Close()
			return errors.New("duplicate delivered attempt")
		}
		wanted[id] = true
	}
	chain := SettlementChain{}
	count, selected, notExecuted := 0, 0, 0
	uncertain, lastCompleted := false, false
	var selectedCosts []struct {
		id   string
		cost routingbundle.BaseCost
	}
	for rows.Next() {
		var id, attemptState string
		var rawIdentity, rawOutcome, rawCost []byte
		if err := rows.Scan(&id, &attemptState, &rawIdentity, &rawOutcome, &rawCost); err != nil {
			rows.Close()
			return err
		}
		count++
		var a AttemptRecord
		if err := json.Unmarshal(rawIdentity, &a); err != nil {
			rows.Close()
			return err
		}
		if a.BundleID != record.BundleID || a.EffectiveModel != record.EffectiveModel {
			rows.Close()
			return ErrJournalConflict
		}
		if attemptState == "not_executed" {
			notExecuted++
			if wanted[id] {
				uncertain = true
			}
			continue
		}
		if attemptState != "priced" {
			uncertain = true
			continue
		}
		var c recordedCost
		if err := json.Unmarshal(rawCost, &c); err != nil {
			rows.Close()
			return err
		}
		actual, err := decodeExactCost(c.Actual)
		if err != nil {
			rows.Close()
			return err
		}
		charge, err := decodeExactCost(c.Charge)
		if err != nil {
			rows.Close()
			return err
		}
		cost := routingbundle.BaseCost{}
		cost.Actual.PriceKey, cost.Actual.Currency, cost.Actual.Amount = c.Actual.PriceKey, c.Actual.Currency, actual
		cost.Charge.PriceKey, cost.Charge.Currency, cost.Charge.Amount = c.Charge.PriceKey, c.Charge.Currency, charge
		if wanted[id] {
			selected++
			var outcome recordedOutcome
			if err := json.Unmarshal(rawOutcome, &outcome); err != nil {
				rows.Close()
				return err
			}
			if id == delivered[len(delivered)-1] {
				lastCompleted = outcome.Status == "completed"
			}
			selectedCosts = append(selectedCosts, struct {
				id   string
				cost routingbundle.BaseCost
			}{id, cost})
		} else {
			if err := chain.Add(id, cost); err != nil {
				rows.Close()
				return err
			}
		}
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return err
	}
	rows.Close()
	chain.Replaced()
	for _, item := range selectedCosts {
		if err := chain.Add(item.id, item.cost); err != nil {
			return err
		}
	}
	state = "pending_reconciliation"
	var settlementJSON any
	if count == notExecuted && !completed {
		state = "not_executed"
	}
	if completed && !uncertain && len(delivered) > 0 && selected == len(delivered) && lastCompleted {
		totals, err := chain.Delivered(record.Policy)
		if err != nil {
			return err
		}
		if totals.Currency != "USD" {
			return errors.New("USD ledger cannot settle another currency")
		}
		debit, err := ledgerAmount(totals.Charge)
		if err != nil {
			return err
		}
		sell, _ := new(big.Rat).SetString(record.SellRate)
		billed, err := ledgerAmount(new(big.Rat).Mul(totals.Charge, sell))
		if err != nil {
			return err
		}
		payload := requestSettlement{Delivered: append([]string(nil), delivered...), Currency: "USD", Debit: debit, Billed: billed, Actual: map[string]string{}, ChargeNumerator: totals.Charge.Num().String(), ChargeDenominator: totals.Charge.Denom().String()}
		for currency, value := range totals.Actual {
			payload.Actual[currency] = value.RatString()
		}
		data, err := json.Marshal(payload)
		if err != nil {
			return err
		}
		settlementJSON = string(data)
		// Always lock/debit user before key across concurrent root settlements.
		result, err := tx.ExecContext(ctx, `UPDATE public.users SET balance=balance-$2::numeric WHERE id=$1`, record.UserID, debit)
		if err != nil {
			return err
		}
		if n, err := result.RowsAffected(); err != nil || n != 1 {
			return errors.New("settlement user missing")
		}
		result, err = tx.ExecContext(ctx, `UPDATE public.api_keys SET used_quota=used_quota+$2::numeric,used_quota_actual=used_quota_actual+$3::numeric WHERE id=$1 AND user_api_keys=$4`, record.APIKeyID, billed, debit, record.UserID)
		if err != nil {
			return err
		}
		if n, err := result.RowsAffected(); err != nil || n != 1 {
			return errors.New("settlement key owner changed")
		}
		state = "settled"
	}
	_, err = tx.ExecContext(ctx, `UPDATE public.routing_execution_requests SET state=$2,settlement=$3::jsonb,completion_digest=$4,failure=NULLIF($5,''),completed_at=now() WHERE request_id=$1`, record.RequestID, state, settlementJSON, digest, failure)
	if err != nil {
		return err
	}
	return tx.Commit()
}
