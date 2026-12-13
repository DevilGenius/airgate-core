package ledger

import (
	"context"
	"database/sql"
	"encoding/json/v2"
	"errors"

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

// Settle returns the log only to the transaction which actually inserted it.
// An identical replay after a lost COMMIT response cannot increment counters.
func (s *Store) Settle(ctx context.Context, r billing.RequestRecord, identity []byte, digest string, project attempt.ProjectRequest) (*billing.UsageRecord, error) {
	var usage *billing.UsageRecord
	err := s.transaction(ctx, func(tx *sql.Tx) error {
		var history attempt.RequestHistory
		var state string
		var previous sql.NullString
		var same bool
		err := tx.QueryRowContext(ctx, `SELECT state,completion_digest,identity=$2::jsonb,created_at,
 GREATEST(0,EXTRACT(EPOCH FROM clock_timestamp()-created_at)*1000)::bigint
FROM public.routing_execution_requests WHERE request_id=$1 FOR UPDATE`, r.RequestID, string(identity)).Scan(&state, &previous, &same, &history.Started, &history.DurationMS)
		if err != nil {
			return err
		}
		if !same || state != "started" && previous.String != digest {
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
		if post.Usage != nil {
			row, err := post.Usage.RoutingRow(post.Amounts)
			if err != nil {
				return err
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
		return w.one(`UPDATE public.routing_execution_requests SET state=$2,settlement=$3::jsonb,completion_digest=$4,
 failure=NULLIF($5,''),completed_at=now() WHERE request_id=$1 AND state='started'`, r.RequestID, post.State, settlement, digest, post.Failure)
	})
	if err != nil {
		return nil, err
	}
	return usage, nil
}
