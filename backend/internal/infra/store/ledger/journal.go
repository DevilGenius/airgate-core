// Package ledger implements the PostgreSQL execution journal and its atomic
// projections. No SQL transaction, cursor, or driver type crosses its API.
package ledger

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json/v2"
	"errors"
	"fmt"
	"time"

	"github.com/lib/pq"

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
	defer func() { _ = tx.Rollback() }()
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
WHERE k.id=$4 AND u.id=$5 AND k.group_api_keys=$6 AND k.deleted_at IS NULL AND k.status='active' AND u.status='active'
AND u.balance > 0 AND (k.quota_usd <= 0 OR k.used_quota < k.quota_usd)
AND (k.expires_at IS NULL OR k.expires_at > now())
ON CONFLICT(request_id) DO NOTHING`, r.RequestID, r.BundleID, string(identity), r.APIKeyID, r.UserID, r.GroupID)
	}
	var dbErr *pq.Error
	if errors.As(err, &dbErr) && dbErr.Code == "AG001" {
		return attempt.ErrJournalConflict
	}
	return exactlyOne(attempt.ErrJournalConflict, result, err)
}

// Serialize against StartAttempt and Settle on the original request row. The
// second statement gets a fresh snapshot after any competing writer commits.
// A billing state alone is not proof that execution never happened.
func (s *Store) MoveHostRequest(ctx context.Context, r billing.RequestRecord, old, next []byte) error {
	return s.transaction(ctx, func(tx *sql.Tx) error {
		var locked int
		err := tx.QueryRowContext(ctx, `SELECT 1 FROM public.routing_execution_requests
WHERE request_id=$1 AND state='started' AND identity=$2::jsonb FOR UPDATE`, r.RequestID, string(old)).Scan(&locked)
		if errors.Is(err, sql.ErrNoRows) {
			return attempt.ErrJournalConflict
		}
		if err != nil {
			return err
		}
		result, err := tx.ExecContext(ctx, `UPDATE public.routing_execution_requests root SET bundle_id=$2,identity=$3::jsonb
FROM public.users u JOIN public.groups g ON g.id=$5
WHERE root.request_id=$1 AND u.id=$4 AND u.status='active' AND u.balance>0 AND (NOT g.is_exclusive OR EXISTS
 (SELECT 1 FROM public.user_allowed_groups a WHERE a.user_id=u.id AND a.group_id=g.id))
AND NOT EXISTS (SELECT 1 FROM public.routing_execution_attempts a WHERE a.request_id=root.request_id AND
 (a.state<>'not_executed' OR COALESCE((a.identity->>'GroupID')::bigint,0)<=0 OR a.base_cost IS NOT NULL OR a.outcome ? 'usage' OR
 COALESCE(a.outcome->>'evidence','') NOT IN ('not_sent','rejected_before_execution')))`, r.RequestID, r.BundleID, string(next), r.UserID, r.GroupID)
		return exactlyOne(attempt.ErrJournalConflict, result, err)
	})
}

func (s *Store) StartAttempt(ctx context.Context, r attempt.AttemptRecord, identity []byte) error {
	result, err := s.db.ExecContext(ctx, `WITH root AS (
 SELECT request_id,bundle_id FROM public.routing_execution_requests
 WHERE request_id=$2 AND bundle_id=$3 AND state='started' AND identity->>'RequestedModel'=$6 AND (identity->>'GroupID')::bigint=$7 FOR UPDATE
)
INSERT INTO public.routing_execution_attempts(attempt_id,request_id,bundle_id,route_id,identity)
SELECT $1,request_id,bundle_id,$4,$5::jsonb FROM root ON CONFLICT (attempt_id) DO NOTHING`, r.AttemptID, r.RequestID, r.BundleID, r.RouteID, string(identity), r.RequestedModel, r.GroupID)
	return exactlyOne(attempt.ErrJournalConflict, result, err)
}

func (s *Store) CheckpointAttempt(ctx context.Context, id string, identity, outcome []byte) error {
	result, err := s.db.ExecContext(ctx, `UPDATE public.routing_execution_attempts SET outcome=$3::jsonb
WHERE attempt_id=$1 AND identity=$2::jsonb AND state='started'
  AND (NOT coalesce(outcome ? 'usage',false) OR $3::jsonb ? 'usage')`, id, string(identity), string(outcome))
	return exactlyOne(attempt.ErrJournalConflict, result, err)
}

func (s *Store) CompleteAttempt(ctx context.Context, id string, identity []byte, c attempt.AttemptCompletion) error {
	return s.transaction(ctx, func(tx *sql.Tx) error {
		var state string
		var previous []byte
		var same bool
		err := tx.QueryRowContext(ctx, `SELECT state,completion_digest,identity=$2::jsonb FROM public.routing_execution_attempts WHERE attempt_id=$1 FOR UPDATE`, id, string(identity)).Scan(&state, &previous, &same)
		if err != nil {
			return err
		}
		if !same || state != "started" && !bytes.Equal(previous, c.Digest[:]) {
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
 failure=NULLIF($5,''),completion_digest=$6,completed_at=now() WHERE attempt_id=$1 AND state='started'
 AND (NOT coalesce(outcome ? 'usage',false) OR $3::jsonb ? 'usage')`, id, c.State, string(c.Outcome), cost, c.Failure, c.Digest[:])
		return exactlyOne(attempt.ErrJournalConflict, result, err)
	})
}

func lockedAttempts(ctx context.Context, tx *sql.Tx, id string) ([]attempt.RecordedAttempt, error) {
	rows, err := tx.QueryContext(ctx, `SELECT attempt_id,state,identity,outcome,base_cost FROM public.routing_execution_attempts
WHERE request_id=$1 ORDER BY created_at,attempt_id FOR UPDATE`, id)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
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

func (s *Store) PendingStats(ctx context.Context) (attempt.PendingStats, error) {
	var stats attempt.PendingStats
	err := s.db.QueryRowContext(ctx, `SELECT count(*), count(settlement),
 count(*) FILTER (WHERE settlement IS NULL AND pending_debit IS NULL),
 COALESCE(sum(pending_debit),0)::text, min(created_at)
FROM public.routing_execution_requests WHERE state='pending_reconciliation'`).Scan(
		&stats.Requests, &stats.Provisional, &stats.Unpriced, &stats.UnpostedDebit, &stats.Oldest)
	return stats, err
}

func (s *Store) Pending(ctx context.Context, before time.Time, limit int, after attempt.PendingCursor) ([]attempt.PendingAttempt, error) {
	// Include roots left behind by a failed debit or a crash after the last
	// priced attempt. Never assign that root failure to a successful attempt.
	rows, err := s.db.QueryContext(ctx, `WITH pending AS (
 SELECT a.identity,a.state,a.created_at,'attempt' AS scope,'attempt:' || a.attempt_id AS cursor_id,a.request_id
 FROM public.routing_execution_attempts a
 WHERE a.state IN ('started','pending_reconciliation') AND a.created_at<$1
 AND NOT EXISTS (SELECT 1 FROM public.routing_adjustments c WHERE c.request_id=a.request_id
  AND (c.original_settlement->'delivered_attempts') ? a.attempt_id)
 UNION ALL
 SELECT jsonb_build_object('RequestID',r.request_id,'BundleID',r.bundle_id,'RequestedModel',r.identity->>'RequestedModel'),
 r.state,r.created_at,'request','request:' || r.request_id,r.request_id
 FROM public.routing_execution_requests r
 WHERE r.state IN ('started','pending_reconciliation') AND r.created_at<$1
 AND NOT EXISTS (SELECT 1 FROM public.routing_execution_attempts a WHERE a.request_id=r.request_id
  AND a.state IN ('started','pending_reconciliation'))
)
SELECT p.identity,p.state,p.created_at,p.scope,
 CASE WHEN r.state='pending_reconciliation' AND r.settlement IS NOT NULL THEN 'provisional' ELSE r.state END,
 COALESCE(r.pending_debit::text,'')
FROM pending p JOIN public.routing_execution_requests r USING(request_id)
WHERE (p.created_at,p.cursor_id)>($3,$4)
ORDER BY p.created_at,p.cursor_id LIMIT $2`, before, limit, after.CreatedAt, after.ID)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	var pending []attempt.PendingAttempt
	for rows.Next() {
		var entry attempt.PendingAttempt
		var identity []byte
		if err := rows.Scan(&identity, &entry.State, &entry.CreatedAt, &entry.Scope, &entry.BillingState, &entry.PendingDebit); err != nil {
			return nil, err
		}
		if err := json.Unmarshal(identity, &entry.Record, json.RejectUnknownMembers(true)); err != nil {
			return nil, fmt.Errorf("invalid journal identity: %w", err)
		}
		pending = append(pending, entry)
	}
	return pending, rows.Err()
}
