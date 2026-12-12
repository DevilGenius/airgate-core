package attempt

import (
	"bytes"
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"math/big"
	"time"

	"github.com/DevilGenius/airgate-core/internal/billing"
	"github.com/DevilGenius/airgate-core/internal/routingbundle"
	"github.com/DevilGenius/airgate-sdk/execution"
	"github.com/DevilGenius/airgate-sdk/metering"
)

var ErrJournalConflict = errors.New("attempt journal identity or completion conflict")

// SQLJournal is the durable attempt log. Priced means exact base prices have
// been recorded, NOT that a user was charged. Root settlement must select the
// delivered chain and apply request-level fees only once.
type SQLJournal struct {
	DB         *sql.DB
	Recorder   *billing.Recorder
	LogContext UsageContext
}

var _ Journal = (*SQLJournal)(nil)

type exactCost struct {
	PriceKey    string `json:"price_key"`
	Currency    string `json:"currency"`
	Numerator   string `json:"numerator"`
	Denominator string `json:"denominator"`
}

type recordedCost struct {
	Actual         exactCost         `json:"actual"`
	Charge         exactCost         `json:"charge"`
	DimensionCosts map[string]string `json:"charge_dimension_costs,omitempty"`
	Provisional    bool              `json:"provisional,omitempty"`
}

type recordedOutcome struct {
	Status   execution.Status      `json:"status"`
	Evidence execution.Evidence    `json:"evidence"`
	Failure  *execution.Failure    `json:"failure,omitempty"`
	Usage    *metering.Measurement `json:"usage,omitempty"`
}

func identityJSON(record AttemptRecord) ([]byte, error) {
	if record.RequestID == "" || record.AttemptID == "" || record.BundleID <= 0 || record.TargetKey == "" || record.AccountID == "" || record.RequestedModel == "" || record.EffectiveModel == "" || record.ExecutionModel == "" {
		return nil, errors.New("incomplete attempt identity")
	}
	if err := record.Interface.Validate(); err != nil {
		return nil, err
	}
	return json.Marshal(record)
}

func (j *SQLJournal) Begin(ctx context.Context, record AttemptRecord) error {
	if j == nil || j.DB == nil {
		return errors.New("attempt journal unavailable")
	}
	identity, err := identityJSON(record)
	if err != nil {
		return err
	}
	// A repeated Begin must never authorize a second physical send. Even an
	// identical previously started row may represent an uncertain execution.
	result, err := j.DB.ExecContext(ctx, `WITH root AS (SELECT request_id,bundle_id FROM public.routing_execution_requests WHERE request_id=$2 AND bundle_id=$3 AND state='started' AND identity->>'RequestedModel'=$6 FOR UPDATE) INSERT INTO public.routing_execution_attempts(attempt_id,request_id,bundle_id,target_key,identity) SELECT $1,request_id,bundle_id,$4,$5::jsonb FROM root ON CONFLICT (attempt_id) DO NOTHING`, record.AttemptID, record.RequestID, record.BundleID, record.TargetKey, string(identity), record.RequestedModel)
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

type completion struct {
	state           string
	outcome, cost   []byte
	failure, digest string
}

func prepareCompletion(record AttemptRecord, result execution.Result, cost *routingbundle.BaseCost, cause error) (completion, error) {
	c := completion{state: "pending_reconciliation"}
	if cause != nil {
		c.failure = cause.Error()
	}
	if len(c.failure) > 8192 {
		c.failure = c.failure[:8192]
	}
	// Opaque continuation data and credentials are intentionally never persisted.
	var err error
	c.outcome, err = json.Marshal(recordedOutcome{Status: result.Status, Evidence: result.Evidence, Failure: result.Failure, Usage: result.Usage})
	if err != nil {
		return c, err
	}
	if len(c.outcome) > 4<<20 {
		return c, errors.New("attempt usage exceeds journal limit")
	}
	if cost != nil {
		if cost.BundleID != record.BundleID || cost.TargetKey != record.TargetKey || cost.EffectiveModel != record.EffectiveModel || result.Usage == nil || cost.Actual.Provisional != cost.Charge.Provisional || (!result.Usage.Complete && !cost.Charge.Provisional) {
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
		dimensionCosts := make(map[string]string, len(cost.Charge.DimensionCosts))
		for name, amount := range cost.Charge.DimensionCosts {
			dimensionCosts[name] = amount.RatString()
		}
		c.cost, err = json.Marshal(recordedCost{Actual: actual, Charge: charge, DimensionCosts: dimensionCosts, Provisional: cost.Charge.Provisional})
		if err != nil {
			return c, err
		}
		if !cost.Charge.Provisional {
			c.state = "priced"
		}
	} else if result.Usage == nil && (result.Evidence == execution.NotSent || result.Evidence == execution.Rejected) {
		c.state = "not_executed"
	}
	data, err := json.Marshal(struct {
		State         string
		Outcome, Cost json.RawMessage
		Failure       string
	}{c.state, c.outcome, c.cost, c.failure})
	if err != nil {
		return c, err
	}
	h := sha256.Sum256(data)
	c.digest = hex.EncodeToString(h[:])
	return c, nil
}

func (j *SQLJournal) Finish(ctx context.Context, record AttemptRecord, result execution.Result, cost *routingbundle.BaseCost, cause error) error {
	if j == nil || j.DB == nil {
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
	tx, err := j.DB.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	var state string
	var previous sql.NullString
	var sameIdentity bool
	err = tx.QueryRowContext(ctx, `SELECT state,completion_digest,identity=$2::jsonb FROM public.routing_execution_attempts WHERE attempt_id=$1 FOR UPDATE`, record.AttemptID, string(identity)).Scan(&state, &previous, &sameIdentity)
	if err != nil {
		return err
	}
	if !sameIdentity {
		return ErrJournalConflict
	}
	if state != "started" {
		if previous.String != c.digest {
			return ErrJournalConflict
		}
		return tx.Commit()
	}
	var costJSON any
	if c.cost != nil {
		costJSON = string(c.cost)
	}
	_, err = tx.ExecContext(ctx, `UPDATE public.routing_execution_attempts SET state=$2,outcome=$3::jsonb,base_cost=$4::jsonb,failure=NULLIF($5,''),completion_digest=$6,completed_at=now() WHERE attempt_id=$1`, record.AttemptID, c.state, string(c.outcome), costJSON, c.failure, c.digest)
	if err != nil {
		return err
	}
	return tx.Commit()
}

type PendingAttempt struct {
	Record    AttemptRecord
	State     string
	CreatedAt time.Time
}

// Pending includes unfinished attempts: a process crash is unknown execution,
// never a reason to automatically regenerate or infer zero consumption.
func (j *SQLJournal) Pending(ctx context.Context, before time.Time, limit int) ([]PendingAttempt, error) {
	if j == nil || j.DB == nil || limit < 1 || limit > 1000 {
		return nil, errors.New("invalid journal scan")
	}
	rows, err := j.DB.QueryContext(ctx, `SELECT identity,state,created_at FROM public.routing_execution_attempts WHERE state IN ('started','pending_reconciliation') AND created_at<$1 ORDER BY created_at,attempt_id LIMIT $2`, before, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var pending []PendingAttempt
	for rows.Next() {
		var entry PendingAttempt
		var identity []byte
		if err := rows.Scan(&identity, &entry.State, &entry.CreatedAt); err != nil {
			return nil, err
		}
		decoder := json.NewDecoder(bytes.NewReader(identity))
		decoder.DisallowUnknownFields()
		if err := decoder.Decode(&entry.Record); err != nil {
			return nil, fmt.Errorf("invalid journal identity: %w", err)
		}
		pending = append(pending, entry)
	}
	return pending, rows.Err()
}
