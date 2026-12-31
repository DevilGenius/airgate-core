package attempt

import (
	"context"
	"crypto/sha256"
	"encoding/json/jsontext"
	"encoding/json/v2"
	"errors"
	"math/big"
	"time"

	"github.com/DevilGenius/airgate-core/internal/billing"
	"github.com/DevilGenius/airgate-core/internal/routingbundle"
	"github.com/DevilGenius/airgate-sdk/execution"
)

// ErrPendingSettlement means a successful generation has a durable usage log
// but its amount still needs reconciliation. It is not a generation failure.
var ErrPendingSettlement = errors.New("usage recorded pending reconciliation")

type RecordedAttempt struct {
	ID, State               string
	Identity, Outcome, Cost jsontext.Value
}

type RequestHistory struct {
	Started    time.Time
	DurationMS int64
	Attempts   []RecordedAttempt
}

// A request may have usage without a debit (unpriced), or no usage at all
// (not executed). A provisional settlement is a real posting, not a preview.
type Posting struct {
	State, Failure string
	Usage          *billing.UsageRecord
	Amounts        billing.RoutingAmounts
	PendingDebit   string // Known, not posted. Never used to update balances.
	Settlement     *billing.Settlement
}

type ProjectRequest func(RequestHistory) (Posting, error)

func (j *DurableJournal) BeginRequest(ctx context.Context, r billing.RequestRecord) error {
	if j == nil || j.Store == nil {
		return errors.New("request journal unavailable")
	}
	identity, err := r.Identity()
	if err != nil {
		return err
	}
	return j.Store.StartRequest(ctx, r, identity)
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

func (j *DurableJournal) FinishRequest(ctx context.Context, record billing.RequestRecord, delivered []string, completed bool, cause error) error {
	if j == nil || j.Store == nil {
		return errors.New("request journal unavailable")
	}
	identity, err := record.Identity()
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
	// Bind the receipt to both the original owner/prices and the final intent.
	// Once the working rows expire there is no identity JSON to compare against.
	intent, err := json.Marshal(struct {
		Identity  jsontext.Value
		Delivered []string
		Completed bool
		Failure   string
	}{identity, delivered, completed, failure}, json.Deterministic(true))
	if err != nil {
		return err
	}
	digest := sha256.Sum256(intent)
	finish := func(pendingOnly bool) error {
		var committedState string
		usage, err := j.Store.Settle(ctx, record, identity, digest, func(history RequestHistory) (Posting, error) {
			post, err := projectRequest(record, j.LogContext, history, delivered, completed, failure, pendingOnly)
			committedState = post.State
			return post, err
		})
		if err == nil && committedState != "" && j.OnSettlement != nil {
			j.OnSettlement(committedState)
		}
		if err == nil && usage != nil {
			j.Recorder.RoutingUsageCommitted(ctx, *usage)
		}
		return err
	}
	// Retry only the idempotent ledger transaction, never the upstream send.
	// A lost COMMIT reply is resolved by the locked root or its durable receipt.
	for range 2 {
		err = finish(false)
		if err == nil || !completed || errors.Is(err, ErrJournalConflict) || ctx.Err() != nil {
			return err
		}
	}
	// Preserve observed usage without charging if the debit persistently fails.
	if fallbackErr := finish(true); fallbackErr != nil {
		return errors.Join(err, fallbackErr)
	}
	return errors.Join(ErrPendingSettlement, err)
}

// projectRequest is deterministic and database-independent. Only the selected
// delivery contributes to the sale; all known attempts contribute actual cost.
func projectRequest(record billing.RequestRecord, meta UsageContext, history RequestHistory, delivered []string, completed bool, failure string, pendingOnly bool) (Posting, error) {
	wanted := make(map[string]bool, len(delivered))
	for _, id := range delivered {
		if id == "" || wanted[id] {
			return Posting{}, errors.New("duplicate delivered attempt")
		}
		wanted[id] = true
	}
	var chain SettlementChain
	summary := newUsageSummary(record, meta, history.Started)
	summary.record.DurationMs = history.DurationMS
	selected, nonBillable := 0, 0
	var logUsage, uncertain, lastCompleted, provisional bool
	selectedCosts := make(map[string]routingbundle.BaseCost, len(delivered))
	for _, row := range history.Attempts {
		id := row.ID
		var a AttemptRecord
		if err := json.Unmarshal(row.Identity, &a); err != nil {
			return Posting{}, err
		}
		if a.GroupID <= 0 {
			return Posting{}, ErrJournalConflict
		}
		if a.GroupID != record.GroupID {
			var prior recordedOutcome
			if record.HostPlugin == "" || row.State != "not_executed" || wanted[id] || len(row.Cost) != 0 ||
				json.Unmarshal(row.Outcome, &prior) != nil || prior.Usage != nil ||
				(prior.Evidence != execution.NotSent && prior.Evidence != execution.Rejected) {
				return Posting{}, ErrJournalConflict
			}
		} else if a.BundleID != record.BundleID {
			return Posting{}, ErrJournalConflict
		}
		if a.RequestedModel != record.RequestedModel || a.RequestID != record.RequestID || a.AttemptID != id {
			return Posting{}, ErrJournalConflict
		}
		if row.State == "not_executed" {
			nonBillable++
			uncertain = uncertain || wanted[id]
			continue
		}
		var outcome recordedOutcome
		if len(row.Outcome) > 0 {
			if err := json.Unmarshal(row.Outcome, &outcome); err != nil {
				return Posting{}, err
			}
		}
		// A fully measured failure or abandoned continuation has no missing
		// cost and no completed generation to charge. Keep the upstream cost.
		if row.State == "priced" && (outcome.Status == execution.Failed || outcome.Status == execution.RepairRequired) {
			nonBillable++
		}
		success := outcome.Status == execution.Completed && outcome.Evidence == execution.Executed
		if wanted[id] || success {
			summary.observe(outcome.Usage)
		}
		last := len(delivered) > 0 && id == delivered[len(delivered)-1]
		if success || (last && completed && row.State == "started") {
			if last || !logUsage {
				summary.identify(a)
				// Use the same physical attempt as the displayed account/model.
				// Never sum handshake delays or borrow timings from a discarded route.
				summary.record.WSDialMs = outcome.Timing.WSDialMs
				summary.record.FirstEventMs = outcome.Timing.FirstEventMs
				summary.record.FirstTokenMs = outcome.Timing.FirstTokenMs
			}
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
			provisional = provisional || row.State == "pending_reconciliation"
		} else if row.State == "pending_reconciliation" && outcome.Evidence != execution.Executed {
			uncertain = true
		}
		// Unknown execution cannot authorize a debit. Missing counters on a
		// confirmed execution must not erase metered continuations.
		if row.State == "pending_reconciliation" && len(row.Cost) == 0 {
			continue
		}
		if row.State != "priced" && row.State != "pending_reconciliation" {
			uncertain = true
			continue
		}
		var c recordedCost
		if err := json.Unmarshal(row.Cost, &c); err != nil {
			return Posting{}, err
		}
		if c.Provisional != (row.State == "pending_reconciliation") {
			return Posting{}, ErrJournalConflict
		}
		if c.Charge.PriceKey != record.ChargePriceKey || c.Charge.Currency != "USD" {
			uncertain = true
			failure = "attempt charge price differs from request price"
			continue
		}
		actual, err := decodeExactCost(c.Actual)
		if err != nil {
			return Posting{}, err
		}
		charge, err := decodeExactCost(c.Charge)
		if err != nil {
			return Posting{}, err
		}
		cost := routingbundle.BaseCost{}
		cost.Actual.PriceKey, cost.Actual.Currency, cost.Actual.Amount = c.Actual.PriceKey, c.Actual.Currency, actual
		cost.Charge.PriceKey, cost.Charge.Currency, cost.Charge.Amount = c.Charge.PriceKey, c.Charge.Currency, charge
		if wanted[id] {
			if last {
				summary.record.UsageMetadata["routing.actual_price_key"] = c.Actual.PriceKey
				summary.record.UsageMetadata["routing.charge_meter"] = c.Charge.MeterScheme
				summary.record.UsageMetadata["routing.actual_meter"] = c.Actual.MeterScheme
			}
			summary.addCost(c, actual)
			selectedCosts[id] = cost
		} else if err := chain.Add(id, cost); err != nil {
			return Posting{}, err
		}
	}
	chain.Replaced()
	for _, id := range delivered {
		if cost, ok := selectedCosts[id]; ok {
			if err := chain.Add(id, cost); err != nil {
				return Posting{}, err
			}
		}
	}
	post := Posting{State: "pending_reconciliation", Failure: failure}
	if len(history.Attempts) == nonBillable && !completed {
		post.State = "not_executed"
	}
	if completed && !logUsage {
		return Posting{}, ErrJournalConflict
	}
	if pendingOnly {
		post.Failure = "root settlement failed; reconciliation required"
	}
	if completed && !uncertain && selected == len(delivered) && lastCompleted {
		settlement, err := priceDelivery(record, chain, delivered, provisional)
		if pendingOnly {
			// Pricing errors must not prevent the usage-only fallback. Only
			// report an unposted amount if the frozen plan could price it.
			if err == nil && settlement != nil {
				post.PendingDebit = settlement.Debit
			}
		} else if err != nil {
			return Posting{}, err
		} else if settlement != nil {
			post.Settlement = settlement
			post.Amounts, err = summary.priced(chain.charge, settlement.Debit, settlement.Billed)
			if err != nil {
				return Posting{}, err
			}
			if !provisional {
				post.State = "settled"
			}
		}
	}
	if logUsage {
		state := post.State
		if post.Settlement != nil && provisional {
			state = "provisional"
		}
		summary.record.UsageMetadata["routing.billing_state"] = state
		post.Usage = &summary.record
	}
	return post, nil
}

func priceDelivery(record billing.RequestRecord, chain SettlementChain, delivered []string, provisional bool) (*billing.Settlement, error) {
	// No known counters: a confirmed delivery may still incur the fixed fee.
	// An unknown amount with no fee is not a settled zero-dollar charge.
	var totals SettlementTotals
	var err error
	if len(chain.ids) > 0 {
		totals, err = chain.Delivered(record.Policy)
	} else {
		totals.Currency = "USD"
		totals.Actual = chain.actual
		totals.Charge, err = record.Policy.Charge(chain.charge)
		if err == nil && totals.Charge.Sign() == 0 {
			return nil, nil
		}
	}
	if err != nil {
		return nil, err
	}
	s := billing.Settlement{Provisional: provisional, Delivered: delivered, Currency: totals.Currency, Actual: map[string]string{}}
	for currency, value := range totals.Actual {
		s.Actual[currency] = value.RatString()
	}
	s, err = s.Price(totals.Charge, record.SellRate)
	return &s, err
}
