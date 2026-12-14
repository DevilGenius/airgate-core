package ledger

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json/v2"
	"errors"
	"strings"

	entsql "entgo.io/ent/dialect/sql"

	"github.com/DevilGenius/airgate-core/internal/attempt"
	"github.com/DevilGenius/airgate-core/internal/billing"
	"github.com/DevilGenius/airgate-core/internal/infra/store/usage"
)

// Each mutation must match exactly one row. A missing projection or a changed
// key owner rolls back the whole posting, including the audit/operation ID.
type writer struct {
	ctx      context.Context
	tx       *sql.Tx
	mismatch error
}

func (w writer) one(query string, args ...any) error {
	result, err := w.tx.ExecContext(w.ctx, query, args...)
	return exactlyOne(w.mismatch, result, err)
}

// One lock order and one decimal mutation for first posting, top-up and refund.
// A host request has no key: never attribute its debit to another credential.
func (w writer) postBalances(r billing.RequestRecord, delta billing.Adjustment) error {
	err := usage.PostBalances(w.ctx, entsql.Conn{ExecQuerier: w.tx}, []usage.Delta{{UserID: r.UserID, KeyID: r.APIKeyID, Debit: delta.UserDebit, Billed: delta.KeyBilled}})
	if errors.Is(err, usage.ErrMismatch) {
		return w.mismatch
	}
	return err
}

// A terminal root may have expired between two identical FinishRequest calls.
// Missing evidence is a conflict, never an invitation to post again.
func verifyReceipt(ctx context.Context, tx *sql.Tx, id string, digest attempt.CompletionDigest) error {
	var same bool
	err := tx.QueryRowContext(ctx, `SELECT EXISTS (
 SELECT 1 FROM public.usage_logs WHERE billing_event_id='routing:' || $1 AND routing_receipt=$2
 UNION ALL
 SELECT 1 FROM public.routing_task_receipts WHERE request_id=$1 AND receipt=$2
)`, id, digest[:]).Scan(&same)
	if err != nil {
		return err
	}
	if !same {
		return attempt.ErrJournalConflict
	}
	return nil
}

// Settle returns the log only to the transaction which actually inserted it.
// An identical replay after a lost COMMIT response cannot increment counters.
func (s *Store) Settle(ctx context.Context, r billing.RequestRecord, identity []byte, digest attempt.CompletionDigest, project attempt.ProjectRequest) (*billing.UsageRecord, error) {
	var usage *billing.UsageRecord
	err := s.transaction(ctx, func(tx *sql.Tx) error {
		var history attempt.RequestHistory
		var state string
		var previous []byte
		var same bool
		err := tx.QueryRowContext(ctx, `SELECT state,completion_digest,identity=$2::jsonb,created_at,
 GREATEST(0,EXTRACT(EPOCH FROM clock_timestamp()-created_at)*1000)::bigint
FROM public.routing_execution_requests WHERE request_id=$1 FOR UPDATE`, r.RequestID, string(identity)).Scan(&state, &previous, &same, &history.Started, &history.DurationMS)
		if errors.Is(err, sql.ErrNoRows) {
			return verifyReceipt(ctx, tx, r.RequestID, digest)
		}
		if err != nil {
			return err
		}
		if !same || state != "started" && !bytes.Equal(previous, digest[:]) {
			return attempt.ErrJournalConflict
		}
		if state != "started" {
			return nil
		}
		history.Attempts, err = lockedAttempts(ctx, tx, r.RequestID)
		if err != nil {
			return err
		}
		post, err := project(history)
		if err != nil {
			return err
		}
		receipt := digest[:]
		if strings.HasPrefix(r.RequestID, "task:") {
			// Tasks may be replayed even after the task or usage row is gone.
			w := writer{ctx, tx, attempt.ErrJournalConflict}
			if err := w.one(`INSERT INTO public.routing_task_receipts(request_id,receipt) VALUES($1,$2) ON CONFLICT DO NOTHING`, r.RequestID, receipt); err != nil {
				return err
			}
		}
		if post.Usage != nil {
			row, err := post.Usage.RoutingRow(post.Amounts)
			if err != nil {
				return err
			}
			// Internal columns only: neither the receipt nor upstream currency
			// totals belong in user-visible usage_metadata. The common single
			// USD cost is already stored in account_cost.
			row.Columns = append(row.Columns, "routing_receipt")
			row.Values = append(row.Values, receipt)
			if p := post.Settlement; p != nil && len(p.Actual) > 0 && (len(history.Attempts) > 1 || len(p.Actual) > 1 || p.Actual["USD"] == "") {
				totals, err := json.Marshal(p.Actual)
				if err != nil {
					return err
				}
				row.Columns = append(row.Columns, "routing_extra_costs")
				row.Values = append(row.Values, string(totals))
			}
			if err = row.Append(ctx, tx); err != nil {
				return err
			}
			usage = post.Usage
		}
		// A posting failure must permit a later usage-only transaction. It is
		// distinct from a conflicting request identity or completion digest.
		w := writer{ctx, tx, errors.New("settlement projection or owner mismatch")}
		var settlement any
		if p := post.Settlement; p != nil {
			if usage == nil || p.Debit != post.Amounts.Debit || p.Billed != post.Amounts.Billed {
				return attempt.ErrJournalConflict
			}
			data, err := json.Marshal(p)
			if err != nil {
				return err
			}
			settlement = string(data)
			if err = w.postBalances(r, billing.Adjustment{UserDebit: p.Debit, KeyBilled: p.Billed}); err != nil {
				return err
			}
		}
		// Only a single, fully priced delivery gets the short retention window.
		// Keep diagnostics for retries, continuations and confirmed non-execution.
		ordinary := post.State == "settled" && len(history.Attempts) == 1 && history.Attempts[0].State == "priced"
		return w.one(`UPDATE public.routing_execution_requests SET state=$2,settlement=$3::jsonb,completion_digest=$4,
 pending_debit=NULLIF($6,'')::numeric, failure=NULLIF($5,''),completed_at=now(),
 expires_at=CASE WHEN $7 THEN now()+interval '1 hour'
                 WHEN $2 IN ('settled','not_executed') THEN now()+interval '168 hours' END
 WHERE request_id=$1 AND state='started'`, r.RequestID, post.State, settlement, receipt, post.Failure, post.PendingDebit, ordinary)
	})
	if err != nil {
		return nil, err
	}
	return usage, nil
}
