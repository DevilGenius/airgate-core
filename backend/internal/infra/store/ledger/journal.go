// Package ledger implements the PostgreSQL execution journal and its atomic
// projections. No SQL transaction, cursor, or driver type crosses its API.
package ledger

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"time"

	"github.com/DevilGenius/airgate-core/internal/attempt"
	"github.com/DevilGenius/airgate-core/internal/billing"
)

type Store struct{ db *sql.DB }

func New(db *sql.DB) *Store { return &Store{db: db} }

var _ attempt.JournalStore = (*Store)(nil)
var _ billing.CorrectionStore = (*Store)(nil)

func (s *Store) transaction(ctx context.Context, run func(*sql.Tx) error) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if err = run(tx); err != nil {
		return err
	}
	return tx.Commit()
}

func exactlyOne(mismatch error, result sql.Result, err error) error {
	if err != nil {
		return err
	}
	n, err := result.RowsAffected()
	if err != nil {
		return err
	}
	if n != 1 {
		return mismatch
	}
	return nil
}

// Check the current owner, group and limits in the same statement that
// reserves the root. Even an identical duplicate cannot authorize another send.
func (s *Store) StartRequest(ctx context.Context, r billing.RequestRecord, identity []byte) error {
	var result sql.Result
	var err error
	if r.HostPlugin != "" {
		result, err = s.db.ExecContext(ctx, `INSERT INTO public.routing_execution_requests(request_id,bundle_id,identity)
SELECT $1,$2,$3::jsonb FROM public.users u JOIN public.groups g ON g.id=$5
WHERE u.id=$4 AND u.status='active' AND u.balance>0 AND (NOT g.is_exclusive OR EXISTS
 (SELECT 1 FROM public.user_allowed_groups a WHERE a.user_id=u.id AND a.group_id=g.id))
ON CONFLICT(request_id) DO NOTHING`, r.RequestID, r.BundleID, string(identity), r.UserID, r.GroupID)
	} else {
		result, err = s.db.ExecContext(ctx, `INSERT INTO public.routing_execution_requests(request_id,bundle_id,identity)
SELECT $1,$2,$3::jsonb FROM public.api_keys k JOIN public.users u ON u.id=k.user_api_keys
WHERE k.id=$4 AND u.id=$5 AND k.group_api_keys=$6 AND k.status='active' AND u.status='active'
AND u.balance > 0 AND (k.quota_usd <= 0 OR k.used_quota < k.quota_usd)
AND (k.expires_at IS NULL OR k.expires_at > now())
ON CONFLICT(request_id) DO NOTHING`, r.RequestID, r.BundleID, string(identity), r.APIKeyID, r.UserID, r.GroupID)
	}
	return exactlyOne(attempt.ErrJournalConflict, result, err)
}

func (s *Store) StartAttempt(ctx context.Context, r attempt.AttemptRecord, identity []byte) error {
	result, err := s.db.ExecContext(ctx, `WITH root AS (
 SELECT request_id,bundle_id FROM public.routing_execution_requests
 WHERE request_id=$2 AND bundle_id=$3 AND state='started' AND identity->>'RequestedModel'=$6 FOR UPDATE
)
INSERT INTO public.routing_execution_attempts(attempt_id,request_id,bundle_id,target_key,identity)
SELECT $1,request_id,bundle_id,$4,$5::jsonb FROM root ON CONFLICT (attempt_id) DO NOTHING`, r.AttemptID, r.RequestID, r.BundleID, r.TargetKey, string(identity), r.RequestedModel)
	return exactlyOne(attempt.ErrJournalConflict, result, err)
}

func (s *Store) CompleteAttempt(ctx context.Context, id string, identity []byte, c attempt.AttemptCompletion) error {
	return s.transaction(ctx, func(tx *sql.Tx) error {
		var state string
		var previous sql.NullString
		var same bool
		err := tx.QueryRowContext(ctx, `SELECT state,completion_digest,identity=$2::jsonb FROM public.routing_execution_attempts WHERE attempt_id=$1 FOR UPDATE`, id, string(identity)).Scan(&state, &previous, &same)
		if err != nil {
			return err
		}
		if !same || state != "started" && previous.String != c.Digest {
			return attempt.ErrJournalConflict
		}
		if state != "started" {
			return nil
		}
		var cost any
		if c.Cost != nil {
			cost = string(c.Cost)
		}
		result, err := tx.ExecContext(ctx, `UPDATE public.routing_execution_attempts SET state=$2,outcome=$3::jsonb,base_cost=$4::jsonb,
 failure=NULLIF($5,''),completion_digest=$6,completed_at=now() WHERE attempt_id=$1 AND state='started'`, id, c.State, string(c.Outcome), cost, c.Failure, c.Digest)
		return exactlyOne(attempt.ErrJournalConflict, result, err)
	})
}

func lockedAttempts(ctx context.Context, tx *sql.Tx, id string) ([]attempt.RecordedAttempt, error) {
	rows, err := tx.QueryContext(ctx, `SELECT attempt_id,state,identity,outcome,base_cost FROM public.routing_execution_attempts
WHERE request_id=$1 ORDER BY created_at,attempt_id FOR UPDATE`, id)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var result []attempt.RecordedAttempt
	for rows.Next() {
		var row attempt.RecordedAttempt
		var identity, outcome, cost []byte
		if err := rows.Scan(&row.ID, &row.State, &identity, &outcome, &cost); err != nil {
			return nil, err
		}
		row.Identity, row.Outcome, row.Cost = identity, outcome, cost
		result = append(result, row)
	}
	return result, rows.Err()
}

func (s *Store) Pending(ctx context.Context, before time.Time, limit int) ([]attempt.PendingAttempt, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT a.identity,a.state,a.created_at FROM public.routing_execution_attempts a
WHERE a.state IN ('started','pending_reconciliation') AND a.created_at<$1
AND NOT EXISTS (SELECT 1 FROM public.routing_adjustments c WHERE c.request_id=a.request_id
 AND (c.original_settlement->'delivered_attempts') ? a.attempt_id)
ORDER BY a.created_at,a.attempt_id LIMIT $2`, before, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var pending []attempt.PendingAttempt
	for rows.Next() {
		var entry attempt.PendingAttempt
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
