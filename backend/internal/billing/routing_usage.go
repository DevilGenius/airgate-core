package billing

import (
	"context"
	"database/sql"
	"fmt"
	"strconv"

	"entgo.io/ent/dialect"
	entsql "entgo.io/ent/dialect/sql"

	"github.com/DevilGenius/airgate-core/ent/usagelog"
	"github.com/DevilGenius/airgate-core/internal/pkg/usagemodel"
)

// RoutingAmounts are already rounded by the root ledger. Keep the SQL values
// decimal, including when they are too precise to round-trip through float64.
type RoutingAmounts struct {
	Total, Debit, Billed, Account string
}

// AppendRoutingUsage projects one logical request into the standard usage
// tables. The caller holds the root row lock and owns the debit and commit.
// Unlike Record/RecordSync this must NEVER independently charge the owner.
func AppendRoutingUsage(ctx context.Context, tx *sql.Tx, rec UsageRecord, amounts RoutingAmounts) error {
	rec.Model = usagemodel.Normalize(rec.Model)
	if err := validateUsageRecordForInsert(rec); err != nil {
		return err
	}
	cols := usageLogInsertColumns()
	values, err := usageLogInsertValues(rec, rec.OccurredAt)
	if err != nil {
		return err
	}
	if amounts.Debit != "" {
		for i, name := range cols {
			switch name {
			case usagelog.FieldTotalCost:
				values[i] = amounts.Total
			case usagelog.FieldActualCost:
				values[i] = amounts.Debit
			case usagelog.FieldBilledCost:
				values[i] = amounts.Billed
			case usagelog.FieldAccountCost:
				values[i] = amounts.Account
			}
		}
	}
	// Only the root transition started -> terminal can insert. A conflicting
	// billing_event_id is an invariant violation, never permission to debit.
	insert, args := entsql.Dialect(dialect.Postgres).Insert(usagelog.Table).Columns(cols...).Values(values...).Query()
	args = append(args, usagemodel.IsImageGen(rec.Model))
	query := `WITH logged AS (` + insert + ` RETURNING *), batch AS (
 SELECT created_at, user_id_snapshot AS user_id, user_email_snapshot AS user_email,
        COALESCE(api_key_usage_logs,0) AS api_key_id, COALESCE(group_usage_logs,0) AS group_id,
        COALESCE(account_usage_logs,0) AS account_id, platform, model,
        input_tokens, output_tokens, cached_input_tokens, cache_creation_tokens,
        total_cost, actual_cost, billed_cost, duration_ms, first_event_ms, first_token_ms,
        $` + strconv.Itoa(len(args)) + `::boolean AS is_image FROM logged
), user_rollup AS (` + usageHourlyUpsert + `), key_rollup AS (` + usageKeyHourlyUpsert + `)
UPDATE public.accounts AS a SET last_used_at=b.created_at FROM batch b
WHERE a.id=b.account_id AND a.deleted_at IS NULL AND (a.last_used_at IS NULL OR a.last_used_at<b.created_at)`
	if _, err := tx.ExecContext(ctx, query, args...); err != nil {
		return fmt.Errorf("append routing usage: %w", err)
	}
	return nil
}

// RoutingUsageCommitted runs only for the transaction that inserted the log.
func (r *Recorder) RoutingUsageCommitted(ctx context.Context, rec UsageRecord) {
	if r == nil {
		return
	}
	batch := []UsageRecord{rec}
	r.updateAccountStatsCache(ctx, batch)
	r.scheduleAPIKeyBalanceAlertCheck(batch)
}
