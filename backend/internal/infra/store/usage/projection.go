package usage

import (
	"context"
	"database/sql"
	"fmt"
	"strconv"

	"entgo.io/ent/dialect"
	entsql "entgo.io/ent/dialect/sql"
	"github.com/lib/pq"

	"github.com/DevilGenius/airgate-core/ent/usagelog"
)

type Row struct {
	Columns []string
	Values  []any
	IsImage bool
}

// Append inserts one root event and both hourly projections. The caller holds
// the root lock and owns the debit and commit. A conflicting billing_event_id
// is an invariant violation, never permission to debit a second time.
func (row Row) Append(ctx context.Context, tx *sql.Tx) error {
	insert, args := entsql.Dialect(dialect.Postgres).Insert(usagelog.Table).Columns(row.Columns...).Values(row.Values...).Query()
	args = append(args, row.IsImage)
	query := `WITH logged AS (` + insert + ` RETURNING *, $` + strconv.Itoa(len(args)) + `::boolean AS is_image), batch AS (` + projection + `), user_rollup AS (` + userHourlyUpsert + `), key_rollup AS (` + keyHourlyUpsert + `)
UPDATE public.accounts AS a SET last_used_at=b.created_at FROM batch b
WHERE a.id=b.account_id AND a.deleted_at IS NULL AND (a.last_used_at IS NULL OR a.last_used_at<b.created_at)`
	if _, err := tx.ExecContext(ctx, query, args...); err != nil {
		return fmt.Errorf("append routing usage: %w", err)
	}
	return nil
}

// Rollup receives only the IDs returned by INSERT ... ON CONFLICT DO NOTHING.
// Read back the stored decimals, not a second rendering of the original floats.
func Rollup(ctx context.Context, tx dialect.ExecQuerier, ids []int64, images []bool) error {
	if len(ids) != len(images) {
		return ErrMismatch
	}
	const query = `WITH logged AS (
 SELECT u.*,i.is_image FROM public.usage_logs u
 JOIN unnest($1::bigint[],$2::boolean[]) AS i(id,is_image) USING (id)
), batch AS (` + projection + `), user_rollup AS (` + userHourlyUpsert + `) ` + keyHourlyUpsert
	return tx.Exec(ctx, query, []any{pq.Array(ids), pq.Array(images)}, nil)
}

const projection = `
 SELECT created_at, user_id_snapshot AS user_id, user_email_snapshot AS user_email,
        COALESCE(api_key_usage_logs,0) AS api_key_id, COALESCE(group_usage_logs,0) AS group_id,
        COALESCE(account_usage_logs,0) AS account_id, platform, model,
        input_tokens, output_tokens, cached_input_tokens, cache_creation_tokens,
        total_cost, actual_cost, billed_cost, duration_ms, first_event_ms, first_token_ms, is_image FROM logged`

// Both the Ent recorder batch and the root transaction define a batch CTE.
// Share its projections so column semantics and lock ordering cannot diverge.
const userHourlyUpsert = `
INSERT INTO public.usage_hourly_rollups AS h (
 bucket_start,user_id,user_email,model,requests,input_tokens,output_tokens,cached_input_tokens,cache_creation_tokens,
 actual_cost,total_cost,image_requests,non_image_requests,non_image_duration_ms,first_event_requests,first_event_ms,
 first_token_requests,first_token_ms,image_duration_ms,updated_at
)
SELECT date_trunc('hour',created_at,'UTC'),user_id,COALESCE(MAX(NULLIF(user_email,'')),''),model,COUNT(*)::bigint,
 COALESCE(SUM(input_tokens),0)::bigint,COALESCE(SUM(output_tokens),0)::bigint,
 COALESCE(SUM(cached_input_tokens),0)::bigint,COALESCE(SUM(cache_creation_tokens),0)::bigint,
 COALESCE(SUM(actual_cost),0),COALESCE(SUM(total_cost),0),
 COUNT(*) FILTER (WHERE is_image), COUNT(*) FILTER (WHERE NOT is_image),
 COALESCE(SUM(duration_ms) FILTER (WHERE NOT is_image),0)::bigint,
 COUNT(*) FILTER (WHERE NOT is_image AND first_event_ms>0),
 COALESCE(SUM(first_event_ms) FILTER (WHERE NOT is_image AND first_event_ms>0),0)::bigint,
 COUNT(*) FILTER (WHERE NOT is_image AND first_token_ms>0),
 COALESCE(SUM(first_token_ms) FILTER (WHERE NOT is_image AND first_token_ms>0),0)::bigint,
 COALESCE(SUM(duration_ms) FILTER (WHERE is_image),0)::bigint,now()
FROM batch GROUP BY 1,user_id,model ORDER BY 1,user_id,model
ON CONFLICT (bucket_start,user_id,model) DO UPDATE SET
 user_email=COALESCE(NULLIF(EXCLUDED.user_email,''),h.user_email),
 requests=h.requests+EXCLUDED.requests,
 input_tokens=h.input_tokens+EXCLUDED.input_tokens,
 output_tokens=h.output_tokens+EXCLUDED.output_tokens,
 cached_input_tokens=h.cached_input_tokens+EXCLUDED.cached_input_tokens,
 cache_creation_tokens=h.cache_creation_tokens+EXCLUDED.cache_creation_tokens,
 actual_cost=h.actual_cost+EXCLUDED.actual_cost,total_cost=h.total_cost+EXCLUDED.total_cost,
 image_requests=h.image_requests+EXCLUDED.image_requests,
 non_image_requests=h.non_image_requests+EXCLUDED.non_image_requests,
 non_image_duration_ms=h.non_image_duration_ms+EXCLUDED.non_image_duration_ms,
 first_event_requests=h.first_event_requests+EXCLUDED.first_event_requests,
 first_event_ms=h.first_event_ms+EXCLUDED.first_event_ms,
 first_token_requests=h.first_token_requests+EXCLUDED.first_token_requests,
 first_token_ms=h.first_token_ms+EXCLUDED.first_token_ms,
 image_duration_ms=h.image_duration_ms+EXCLUDED.image_duration_ms,updated_at=now()`

const keyHourlyUpsert = `
INSERT INTO public.usage_api_key_hourly_rollups AS h (
 bucket_start,api_key_id,user_id,group_id,account_id,platform,model,
 requests,input_tokens,output_tokens,cached_input_tokens,cache_creation_tokens,
 total_cost,actual_cost,billed_cost,updated_at
)
SELECT date_trunc('hour',created_at,'UTC'),api_key_id,user_id,group_id,account_id,platform,model,
 COUNT(*)::bigint,COALESCE(SUM(input_tokens),0)::bigint,COALESCE(SUM(output_tokens),0)::bigint,
 COALESCE(SUM(cached_input_tokens),0)::bigint,COALESCE(SUM(cache_creation_tokens),0)::bigint,
 COALESCE(SUM(total_cost),0),COALESCE(SUM(actual_cost),0),COALESCE(SUM(billed_cost),0),now()
FROM batch
GROUP BY 1,api_key_id,user_id,group_id,account_id,platform,model
ORDER BY 1,api_key_id,user_id,group_id,account_id,platform,model
ON CONFLICT (bucket_start,api_key_id,user_id,group_id,account_id,platform,model) DO UPDATE SET
 requests=h.requests+EXCLUDED.requests,
 input_tokens=h.input_tokens+EXCLUDED.input_tokens,
 output_tokens=h.output_tokens+EXCLUDED.output_tokens,
 cached_input_tokens=h.cached_input_tokens+EXCLUDED.cached_input_tokens,
 cache_creation_tokens=h.cache_creation_tokens+EXCLUDED.cache_creation_tokens,
 total_cost=h.total_cost+EXCLUDED.total_cost,actual_cost=h.actual_cost+EXCLUDED.actual_cost,
 billed_cost=h.billed_cost+EXCLUDED.billed_cost,updated_at=now()`
