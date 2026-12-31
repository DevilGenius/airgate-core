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
	"github.com/DevilGenius/airgate-sdk/metering"
)

var ErrJournalConflict = errors.New("attempt journal identity or completion conflict")

// CompletionDigest is stored as 32 bytes throughout the journal and receipts.
type CompletionDigest [sha256.Size]byte

// JournalStore owns atomic state transitions. The projection runs against a
// locked root and its ordered attempts, never an unlocked or live route view.
type JournalStore interface {
	StartRequest(context.Context, billing.RequestRecord, []byte) error
	MoveHostRequest(context.Context, billing.RequestRecord, []byte, []byte) error
	StartAttempt(context.Context, AttemptRecord, []byte) error
	CheckpointAttempt(context.Context, string, []byte, []byte) error
	CompleteAttempt(context.Context, string, []byte, AttemptCompletion) error
	Settle(context.Context, billing.RequestRecord, []byte, CompletionDigest, ProjectRequest) (*billing.UsageRecord, error)
	Pending(context.Context, time.Time, int, PendingCursor) ([]PendingAttempt, error)
	PendingStats(context.Context) (PendingStats, error)
	PruneExpired(context.Context, int) (PruneResult, error)
}

type DurableJournal struct {
	Store    JournalStore
	Recorder *billing.Recorder
	// Request-local only. This is written after a successful settlement commit,
	// never used as input to pricing, charging or delivery.
	OnSettlement func(string)
	LogContext   UsageContext
}

var _ Journal = (*DurableJournal)(nil)

// WithUsage returns a request-local copy. The injected journal is immutable.
func (j DurableJournal) WithUsage(meta UsageContext) *DurableJournal {
	j.LogContext = meta
	return &j
}

type exactCost struct {
	MeterScheme  string `json:"meter_scheme"`
	MeterVersion int    `json:"meter_scheme_version"`
	PriceKey     string `json:"price_key"`
	Currency     string `json:"currency"`
	Numerator    string `json:"numerator"`
	Denominator  string `json:"denominator"`
}

type recordedCost struct {
	Actual               exactCost         `json:"actual"`
	Charge               exactCost         `json:"charge"`
	ActualDimensionCosts map[string]string `json:"actual_dimension_costs,omitempty"`
	DimensionCosts       map[string]string `json:"charge_dimension_costs,omitempty"`
	Provisional          bool              `json:"provisional,omitzero"`
}

type recordedOutcome struct {
	Status   execution.Status      `json:"status"`
	Evidence execution.Evidence    `json:"evidence"`
	Failure  *execution.Failure    `json:"failure,omitzero"`
	Timing   execution.Timing      `json:"timing,omitzero"`
	Usage    *metering.Measurement `json:"usage,omitzero"`
}

func identityJSON(record AttemptRecord) ([]byte, error) {
	if record.GroupID <= 0 || record.RequestID == "" || record.AttemptID == "" || record.BundleID <= 0 || record.RouteID == "" || record.AccountID == "" || record.RequestedModel == "" || record.EffectiveModel == "" || record.ExecutionModel == "" {
		return nil, errors.New("incomplete attempt identity")
	}
	if err := record.Interface.Validate(); err != nil {
		return nil, err
	}
	return json.Marshal(record, json.Deterministic(true))
}

func (j *DurableJournal) Begin(ctx context.Context, record AttemptRecord) error {
	if j == nil || j.Store == nil {
		return errors.New("attempt journal unavailable")
	}
	identity, err := identityJSON(record)
	if err != nil {
		return err
	}
	// A repeated Begin must never authorize a second physical send. Even an
	// identical previously started row may represent an uncertain execution.
	return j.Store.StartAttempt(ctx, record, identity)
}

func encodeCost(key, currency string, amount *big.Rat) (exactCost, error) {
	if key == "" || len(currency) != 3 || amount == nil || amount.Sign() < 0 {
		return exactCost{}, errors.New("invalid exact base cost")
	}
	for _, c := range currency {
		if c < 'A' || c > 'Z' {
			return exactCost{}, errors.New("invalid cost currency")
		}
	}
	return exactCost{PriceKey: key, Currency: currency, Numerator: amount.Num().String(), Denominator: amount.Denom().String()}, nil
}

type AttemptCompletion struct {
	State         string
	Outcome, Cost []byte
	Failure       string
	Digest        CompletionDigest
}

// A checkpoint leaves the attempt started. A crash must not turn an
// observation into a delivery, a debit or permission to dispatch again.
func (j *DurableJournal) Checkpoint(ctx context.Context, record AttemptRecord, snapshot execution.Snapshot) error {
	if j == nil || j.Store == nil {
		return errors.New("attempt journal unavailable")
	}
	identity, err := identityJSON(record)
	if err != nil {
		return err
	}
	outcome, err := encodeOutcome(snapshot.Interrupted())
	if err != nil {
		return err
	}
	return j.Store.CheckpointAttempt(ctx, record.AttemptID, identity, outcome)
}

// Opaque continuation data and credentials are intentionally never persisted.
func encodeOutcome(result execution.Result) ([]byte, error) {
	data, err := json.Marshal(recordedOutcome{Status: result.Status, Evidence: result.Evidence, Failure: result.Failure, Timing: result.Timing, Usage: result.Usage}, json.Deterministic(true))
	if len(data) > 4<<20 {
		return nil, errors.New("attempt usage exceeds journal limit")
	}
	return data, err
}

// This is a billing state, not authority to replay. A handshake, first event
// or possibly_executed alone does not establish that a meter is missing.
// Preserve execution evidence independently in the recorded outcome.
func measurementState(result execution.Result, cost *routingbundle.BaseCost) string {
	if cost != nil && !cost.Charge.Provisional {
		return "priced"
	}
	if result.Usage == nil && (result.Evidence == execution.NotSent || result.Evidence == execution.Rejected ||
		(result.Status == execution.Failed && result.Evidence == execution.PossiblyExecuted && result.Timing.FirstTokenMs == 0)) {
		return "not_executed"
	}
	return "pending_reconciliation"
}

func prepareCompletion(record AttemptRecord, result execution.Result, cost *routingbundle.BaseCost, cause error) (AttemptCompletion, error) {
	c := AttemptCompletion{State: measurementState(result, cost)}
	if cause != nil {
		c.Failure = cause.Error()
	}
	if len(c.Failure) > 8192 {
		c.Failure = c.Failure[:8192]
	}
	var err error
	c.Outcome, err = encodeOutcome(result)
	if err != nil {
		return c, err
	}
	if cost != nil {
		if cost.BundleID != record.BundleID || cost.RouteID != record.RouteID || cost.EffectiveModel != record.EffectiveModel || result.Usage == nil || cost.Actual.Provisional != cost.Charge.Provisional || (!result.Usage.Complete && !cost.Charge.Provisional) {
			return c, errors.New("base cost does not belong to completed attempt measurement")
		}
		actual, err := encodeCost(cost.Actual.PriceKey, cost.Actual.Currency, cost.Actual.Amount)
		if err != nil {
			return c, err
		}
		charge, err := encodeCost(cost.Charge.PriceKey, cost.Charge.Currency, cost.Charge.Amount)
		if err != nil {
			return c, err
		}
		actual.MeterScheme, actual.MeterVersion = cost.Actual.MeterScheme, cost.Actual.MeterVersion
		charge.MeterScheme, charge.MeterVersion = cost.Charge.MeterScheme, cost.Charge.MeterVersion
		dimensionCosts := make(map[string]string, len(cost.Charge.DimensionCosts))
		for name, amount := range cost.Charge.DimensionCosts {
			dimensionCosts[name] = amount.RatString()
		}
		actualDimensions := make(map[string]string, len(cost.Actual.DimensionCosts))
		for name, amount := range cost.Actual.DimensionCosts {
			actualDimensions[name] = amount.RatString()
		}
		c.Cost, err = json.Marshal(recordedCost{Actual: actual, Charge: charge, ActualDimensionCosts: actualDimensions, DimensionCosts: dimensionCosts, Provisional: cost.Charge.Provisional}, json.Deterministic(true))
		if err != nil {
			return c, err
		}
	}
	data, err := json.Marshal(struct {
		State         string
		Outcome, Cost jsontext.Value
		Failure       string
	}{c.State, c.Outcome, c.Cost, c.Failure}, json.Deterministic(true))
	if err != nil {
		return c, err
	}
	c.Digest = sha256.Sum256(data)
	return c, nil
}

func (j *DurableJournal) Finish(ctx context.Context, record AttemptRecord, result execution.Result, cost *routingbundle.BaseCost, cause error) error {
	if j == nil || j.Store == nil {
		return errors.New("attempt journal unavailable")
	}
	identity, err := identityJSON(record)
	if err != nil {
		return err
	}
	c, err := prepareCompletion(record, result, cost, cause)
	if err != nil {
		return err
	}
	return j.Store.CompleteAttempt(ctx, record.AttemptID, identity, c)
}

type PendingStats struct {
	Requests      int64      `json:"requests"`
	Provisional   int64      `json:"provisional"`
	Unpriced      int64      `json:"unknown_debit_count"`
	UnpostedDebit string     `json:"known_unposted_debit_usd"`
	Oldest        *time.Time `json:"oldest_at"`
}

type PendingCursor struct {
	CreatedAt time.Time
	ID        string
}

type PendingAttempt struct {
	Record       AttemptRecord
	State        string
	CreatedAt    time.Time
	Scope        string `json:"scope"`
	BillingState string `json:"billing_state"`
	PendingDebit string `json:"pending_debit_usd,omitempty"`
}

func (p PendingAttempt) Cursor() PendingCursor {
	id := p.Record.AttemptID
	if p.Scope == "request" {
		id = p.Record.RequestID
	}
	return PendingCursor{CreatedAt: p.CreatedAt, ID: p.Scope + ":" + id}
}

// A request-only row means there is no pending child to represent its
// unsettled root. Neither kind of row authorizes replay or automatic debit.
func (j *DurableJournal) Pending(ctx context.Context, before time.Time, limit int, after PendingCursor) ([]PendingAttempt, error) {
	if j == nil || j.Store == nil || limit < 1 || limit > 1000 || after.CreatedAt.IsZero() != (after.ID == "") {
		return nil, errors.New("invalid journal scan")
	}
	return j.Store.Pending(ctx, before, limit, after)
}

func (j *DurableJournal) PendingStats(ctx context.Context) (PendingStats, error) {
	if j == nil || j.Store == nil {
		return PendingStats{}, errors.New("request journal unavailable")
	}
	return j.Store.PendingStats(ctx)
}
