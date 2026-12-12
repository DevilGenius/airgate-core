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
	"time"

	"github.com/DevilGenius/airgate-core/internal/billing"
	"github.com/DevilGenius/airgate-core/internal/routingbundle"
	"github.com/DevilGenius/airgate-sdk/execution"
)

// RequestRecord is Core-owned immutable settlement context. SellRate comes
// from authenticated key configuration, never from the incoming request body.
type RequestRecord struct {
	RequestID                           string
	BundleID, GroupID, UserID, APIKeyID int64
	RequestedModel                      string
	RuntimeDigest                       string
	ChargePriceKey                      string
	Policy                              routingbundle.Policy
	SellRate                            string
}

// ErrPendingSettlement means a successful generation has a durable usage log
// but its amount still needs reconciliation. It is not a generation failure.
var ErrPendingSettlement = errors.New("usage recorded pending reconciliation")

var settlementDecimal = regexp.MustCompile(`^(0|[1-9][0-9]*)(\.[0-9]{1,12})?$`)

func requestIdentity(record RequestRecord) ([]byte, error) {
	if record.RequestID == "" || record.BundleID <= 0 || record.GroupID <= 0 || record.UserID <= 0 || record.APIKeyID <= 0 || record.RequestedModel == "" || record.ChargePriceKey == "" || len(record.SellRate) > 32 || !settlementDecimal.MatchString(record.SellRate) {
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
	// Debit and Billed are the amounts already posted, even while provisional.
	// Reconciliation compares rounded final ledger amounts against these values.
	Provisional       bool              `json:"provisional,omitempty"`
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
	finish := func(pendingOnly bool) error {
		return j.finishRequest(ctx, record, identity, delivered, completed, digest, failure, pendingOnly)
	}
	err = finish(false)
	if err == nil || !completed || errors.Is(err, ErrJournalConflict) || ctx.Err() != nil {
		return err
	}
	// Retry only the idempotent ledger transaction, never the upstream send.
	// A lost COMMIT reply is resolved by the locked root and the same digest.
	err = finish(false)
	if err == nil || errors.Is(err, ErrJournalConflict) || ctx.Err() != nil {
		return err
	}
	// On a persistent debit failure preserve the observed usage with no debit.
	// Keep the original error visible to the operator.
	if fallbackErr := finish(true); fallbackErr != nil {
		return errors.Join(err, fallbackErr)
	}
	return errors.Join(ErrPendingSettlement, err)
}

func (j *SQLJournal) finishRequest(ctx context.Context, record RequestRecord, identity []byte, delivered []string, completed bool, digest, failure string, pendingOnly bool) error {
	tx, err := j.DB.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	var state string
	var previous sql.NullString
	var same bool
	var started time.Time
	var durationMS int64
	err = tx.QueryRowContext(ctx, `SELECT state,completion_digest,identity=$2::jsonb,created_at,GREATEST(0,EXTRACT(EPOCH FROM clock_timestamp()-created_at)*1000)::bigint FROM public.routing_execution_requests WHERE request_id=$1 FOR UPDATE`, record.RequestID, string(identity)).Scan(&state, &previous, &same, &started, &durationMS)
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
	summary := newUsageSummary(record, j.LogContext, started)
	summary.record.DurationMs = durationMS
	var amounts billing.RoutingAmounts
	var logUsage bool
	count, selected, notExecuted := 0, 0, 0
	uncertain, lastCompleted, provisional := false, false, false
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
		if a.BundleID != record.BundleID || a.RequestedModel != record.RequestedModel || a.RequestID != record.RequestID || a.AttemptID != id {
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
		var outcome recordedOutcome
		if len(rawOutcome) > 0 {
			if err := json.Unmarshal(rawOutcome, &outcome); err != nil {
				rows.Close()
				return err
			}
		}
		success := outcome.Status == execution.Completed && outcome.Evidence == execution.Executed
		if wanted[id] || success {
			summary.observe(outcome.Usage)
		}
		last := len(delivered) > 0 && id == delivered[len(delivered)-1]
		if success || (last && completed && attemptState == "started") {
			summary.identify(a)
			logUsage = true
		}
		if wanted[id] {
			if outcome.Evidence != execution.Executed || (!success && outcome.Status != execution.RepairRequired) {
				uncertain = true
			}
			selected++
			if last {
				lastCompleted = success
			}
			provisional = provisional || attemptState == "pending_reconciliation"
		} else if attemptState == "pending_reconciliation" && outcome.Evidence != execution.Executed {
			uncertain = true
		}
		// Unknown execution is not permission to debit. A confirmed execution
		// without counters, however, must not erase metered continuations.
		if attemptState == "pending_reconciliation" && len(rawCost) == 0 {
			continue
		}
		if attemptState != "priced" && attemptState != "pending_reconciliation" {
			uncertain = true
			continue
		}
		var c recordedCost
		if err := json.Unmarshal(rawCost, &c); err != nil {
			rows.Close()
			return err
		}
		if c.Provisional != (attemptState == "pending_reconciliation") {
			rows.Close()
			return ErrJournalConflict
		}
		// Even a valid target price must never replace the card pinned at
		// admission. Keep the usage for reconciliation on an identity mismatch.
		if c.Charge.PriceKey != record.ChargePriceKey || c.Charge.Currency != "USD" {
			uncertain = true
			failure = "attempt charge price differs from request price"
			continue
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
			summary.addCost(c, actual)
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
	if completed && !logUsage {
		return ErrJournalConflict
	}
	if pendingOnly {
		failure = "root settlement failed; reconciliation required"
	}
	// The fixed fee applies once even if no billable counters arrived. An
	// entirely unknown amount is pending, not a settled zero-dollar charge.
	canPost := !pendingOnly && completed && !uncertain && len(delivered) > 0 && selected == len(delivered) && lastCompleted
	var totals SettlementTotals
	if canPost {
		if len(selectedCosts) > 0 {
			totals, err = chain.Delivered(record.Policy)
		} else {
			// Only a confirmed delivery can reach this fee-only path.
			totals.Currency = "USD"
			totals.Charge, err = record.Policy.Charge(chain.charge)
			canPost = err == nil && totals.Charge.Sign() > 0
		}
		if err != nil {
			return err
		}
	}
	if canPost {
		if totals.Currency != "USD" {
			return errors.New("USD ledger cannot settle another currency")
		}
		debit, billed, err := ledgerCharges(totals.Charge, record.SellRate)
		if err != nil {
			return err
		}
		payload := requestSettlement{Provisional: provisional, Delivered: append([]string(nil), delivered...), Currency: "USD", Debit: debit, Billed: billed, Actual: map[string]string{}, ChargeNumerator: totals.Charge.Num().String(), ChargeDenominator: totals.Charge.Denom().String()}
		for currency, value := range totals.Actual {
			payload.Actual[currency] = value.RatString()
		}
		data, err := json.Marshal(payload)
		if err != nil {
			return err
		}
		settlementJSON = string(data)
		amounts, err = summary.priced(chain.charge, debit, billed)
		if err != nil {
			return err
		}
		if !provisional {
			state = "settled"
		}
	}
	// Reconciliation status is independent of whether we posted a debit.
	// Keep the same lock order as the standard recorder.
	if logUsage {
		billingState := state
		if provisional && settlementJSON != nil {
			billingState = "provisional"
		}
		summary.record.UsageMetadata["routing.billing_state"] = billingState
		if err := billing.AppendRoutingUsage(ctx, tx, summary.record, amounts); err != nil {
			return err
		}
	}
	if settlementJSON != nil {
		debit, billed := amounts.Debit, amounts.Billed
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
	}
	_, err = tx.ExecContext(ctx, `UPDATE public.routing_execution_requests SET state=$2,settlement=$3::jsonb,completion_digest=$4,failure=NULLIF($5,''),completed_at=now() WHERE request_id=$1`, record.RequestID, state, settlementJSON, digest, failure)
	if err != nil {
		return err
	}
	if err := tx.Commit(); err != nil {
		return err
	}
	if logUsage {
		j.Recorder.RoutingUsageCommitted(ctx, summary.record)
	}
	return nil
}
