package ledger

import (
	"context"
	"errors"

	"github.com/DevilGenius/airgate-core/internal/attempt"
)

// PruneExpired locks a bounded prefix BEFORE checking receipts and attempts.
// Otherwise a large protected prefix could time out every batch indefinitely.
// Move protected roots out of the queue until the last monitor event expires
// or, for missing evidence, until the next hourly check. Never delete a child
// independently: the FK removes the entire eligible tree in this statement.
func (s *Store) PruneExpired(ctx context.Context, limit int) (attempt.PruneResult, error) {
	var result attempt.PruneResult
	if limit < 1 || limit > 1000 {
		return result, errors.New("invalid execution journal cleanup batch size")
	}
	err := s.db.QueryRowContext(ctx, `WITH due AS MATERIALIZED (
 SELECT request_id,state,completion_digest FROM public.routing_execution_requests
 WHERE expires_at <= now() AND state IN ('settled','not_executed')
 ORDER BY expires_at,request_id LIMIT $1 FOR UPDATE SKIP LOCKED
), checked AS MATERIALIZED (
 SELECT r.request_id, COALESCE(
  (SELECT max(m.expires_at) FROM public.monitor_chains m WHERE m.request_id=r.request_id AND m.expires_at>now()),
  CASE WHEN (r.state='settled' AND NOT EXISTS (
   SELECT 1 FROM public.usage_logs u WHERE u.billing_event_id='routing:' || r.request_id
    AND u.routing_receipt=r.completion_digest AND u.usage_metadata->>'routing.billing_state'='settled'))
  OR (r.request_id LIKE 'task:%' AND NOT EXISTS (
   SELECT 1 FROM public.routing_task_receipts t WHERE t.request_id=r.request_id AND t.receipt=r.completion_digest))
  OR EXISTS (
   SELECT 1 FROM public.routing_execution_attempts a WHERE a.request_id=r.request_id AND (
    a.state='started' OR
    (r.state='not_executed' AND a.state<>'not_executed' AND NOT
     (a.state='priced' AND coalesce(a.outcome->>'status','') IN ('failed','repair_required'))) OR
    (a.state='pending_reconciliation' AND NOT EXISTS (
     SELECT 1 FROM public.routing_adjustments c WHERE c.request_id=a.request_id
      AND (c.original_settlement->'delivered_attempts') ? a.attempt_id))))
  THEN now()+interval '1 hour' END
 ) AS retry_at FROM due r
), deferred AS (
 UPDATE public.routing_execution_requests r SET expires_at=c.retry_at FROM checked c
 WHERE c.retry_at IS NOT NULL AND r.request_id=c.request_id RETURNING 1
), removed AS (
 DELETE FROM public.routing_execution_requests r USING checked c
 WHERE c.retry_at IS NULL AND r.request_id=c.request_id RETURNING 1
)
SELECT (SELECT count(*) FROM removed),(SELECT count(*) FROM deferred)`, limit).Scan(&result.Removed, &result.Deferred)
	return result, err
}
