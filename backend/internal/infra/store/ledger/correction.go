package ledger

import (
	"context"
	"database/sql"
	"encoding/json/v2"
	"errors"
	"time"

	"github.com/DevilGenius/airgate-core/internal/billing"
)

func decodePosting(identity, settlement []byte) (billing.PostedRequest, error) {
	var p billing.PostedRequest
	if json.Unmarshal(identity, &p.Record) != nil || json.Unmarshal(settlement, &p.Posted) != nil {
		return p, billing.ErrAdjustmentConflict
	}
	return p, nil
}

func (s *Store) Provisional(ctx context.Context, id string, version int64) (billing.PostedRequest, error) {
	var identity, settlement []byte
	err := s.db.QueryRowContext(ctx, `SELECT identity,settlement FROM public.routing_execution_requests
WHERE request_id=$1 AND bundle_id=$2 AND state='pending_reconciliation' AND settlement IS NOT NULL`, id, version).Scan(&identity, &settlement)
	if err != nil {
		return billing.PostedRequest{}, err
	}
	return decodePosting(identity, settlement)
}

// Serialize reviews by request. The independent unique operation ID also
// excludes concurrent reuse on a different root, without a read-before-write race.
func (s *Store) Correct(ctx context.Context, id string, version int64, c billing.Correction, review func(billing.PostedRequest) (billing.Revision, error)) (*billing.AdjustmentEffect, error) {
	var effect *billing.AdjustmentEffect
	err := s.transaction(ctx, func(tx *sql.Tx) error {
		var identity, original []byte
		var state string
		err := tx.QueryRowContext(ctx, `SELECT identity,settlement,state FROM public.routing_execution_requests
WHERE request_id=$1 AND bundle_id=$2 FOR UPDATE`, id, version).Scan(&identity, &original, &state)
		// After expiry the immutable adjustment is the authoritative receipt.
		// Replaying a matching confirmation never needs the temporary rows.
		if errors.Is(err, sql.ErrNoRows) || err == nil && state == "settled" {
			var same bool
			err = tx.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM public.routing_adjustments
WHERE operation_id=$1 AND request_id=$2 AND actor=$3 AND reason=$4 AND corrected_base=$5::numeric
 AND user_delta::text=$6 AND key_delta::text=$7 AND bundle_id=$8)`, c.OperationID, id, c.Actor, c.Reason, c.Base, c.Expected.UserDebit, c.Expected.KeyBilled, version).Scan(&same)
			if err != nil {
				return err
			}
			if !same {
				return billing.ErrAdjustmentConflict
			}
			return nil
		}
		if err != nil {
			return err
		}
		if state != "pending_reconciliation" {
			return billing.ErrAdjustmentConflict
		}
		p, err := decodePosting(identity, original)
		if err != nil {
			return err
		}
		revision, err := review(p)
		if err != nil {
			return err
		}
		updated, err := json.Marshal(revision.Final)
		if err != nil {
			return err
		}
		w := writer{ctx, tx, billing.ErrAdjustmentConflict}
		err = w.one(`INSERT INTO public.routing_adjustments(operation_id,request_id,actor,reason,corrected_base,user_delta,key_delta,original_settlement,bundle_id,identity,final_settlement)
VALUES ($1,$2,$3,$4,$5,$6,$7,$8::jsonb,$9,$10::jsonb,$11::jsonb) ON CONFLICT DO NOTHING`, c.OperationID, id, c.Actor, c.Reason, c.Base, revision.Delta.UserDebit, revision.Delta.KeyBilled, string(original), version, string(identity), string(updated))
		if err != nil {
			return err
		}
		effect = &billing.AdjustmentEffect{APIKeyID: int(p.Record.APIKeyID)}
		if err = w.reviseUsage(p, revision, c.OperationID, effect); err != nil {
			return err
		}
		if err = w.postBalances(p.Record, revision.Delta); err != nil {
			return err
		}
		return w.one(`UPDATE public.routing_execution_requests SET state='settled',settlement=$2::jsonb,expires_at=now()+interval '168 hours'
WHERE request_id=$1 AND state='pending_reconciliation'`, id, string(updated))
	})
	if err != nil {
		return nil, err
	}
	return effect, nil
}

// Use the original event's dimensions and UTC bucket. Counts, tokens, timing
// and upstream cost must not change when correcting the sale.
func (w writer) reviseUsage(p billing.PostedRequest, v billing.Revision, operation string, effect *billing.AdjustmentEffect) error {
	r := p.Record
	var bucket time.Time
	var model, platform, previousBase string
	event := "routing:" + r.RequestID
	err := w.tx.QueryRowContext(w.ctx, `SELECT created_at,date_trunc('hour',created_at,'UTC'),model,platform,COALESCE(account_usage_logs,0),total_cost::text
FROM public.usage_logs WHERE billing_event_id=$1 AND user_id_snapshot=$2 AND COALESCE(api_key_usage_logs,0)=$3 AND group_usage_logs=$4
 AND actual_cost=$5::numeric AND billed_cost=$6::numeric AND usage_metadata->>'routing.billing_state'='provisional' FOR UPDATE`, event, r.UserID, r.APIKeyID, r.GroupID, p.Posted.Debit, p.Posted.Billed).Scan(&effect.OccurredAt, &bucket, &model, &platform, &effect.AccountID, &previousBase)
	if errors.Is(err, sql.ErrNoRows) {
		return billing.ErrAdjustmentConflict
	}
	if err != nil {
		return err
	}
	if err = w.one(`UPDATE public.usage_logs SET actual_cost=$2::numeric,billed_cost=$3::numeric,total_cost=$4::numeric,
 usage_metadata=usage_metadata || jsonb_build_object('routing.billing_state','settled','routing.adjustment_id',$5::text)
WHERE billing_event_id=$1`, event, v.Final.Debit, v.Final.Billed, v.BaseAmount, operation); err != nil {
		return err
	}
	if err = w.one(`UPDATE public.usage_hourly_rollups SET actual_cost=actual_cost+$4::numeric,
 total_cost=total_cost+($5::numeric-$6::numeric),updated_at=now()
WHERE bucket_start=$1 AND user_id=$2 AND model=$3`, bucket, r.UserID, model, v.Delta.UserDebit, v.BaseAmount, previousBase); err != nil {
		return err
	}
	return w.one(`UPDATE public.usage_api_key_hourly_rollups SET actual_cost=actual_cost+$8::numeric,billed_cost=billed_cost+$9::numeric,
 total_cost=total_cost+($10::numeric-$11::numeric),updated_at=now()
WHERE bucket_start=$1 AND api_key_id=$2 AND user_id=$3 AND group_id=$4 AND account_id=$5 AND platform=$6 AND model=$7`, bucket, r.APIKeyID, r.UserID, r.GroupID, effect.AccountID, platform, model, v.Delta.UserDebit, v.Delta.KeyBilled, v.BaseAmount, previousBase)
}
