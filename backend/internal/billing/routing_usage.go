package billing

import (
	"context"

	"github.com/DevilGenius/airgate-core/ent/usagelog"
	"github.com/DevilGenius/airgate-core/internal/infra/store/usage"
	"github.com/DevilGenius/airgate-core/internal/pkg/usagemodel"
)

// RoutingAmounts are already rounded by the root ledger. Do not round-trip
// them through the floating-point fields used by the reporting API.
type RoutingAmounts struct {
	Total, Debit, Billed, Account string
}

// RoutingRow shares the recorder's field mapping but never posts a debit or
// starts a transaction. Only the journal may persist this projection.
func (rec UsageRecord) RoutingRow(amounts RoutingAmounts) (usage.Row, error) {
	rec.Model = usagemodel.Normalize(rec.Model)
	if err := validateUsageRecordForInsert(rec); err != nil {
		return usage.Row{}, err
	}
	cols := usageLogInsertColumns()
	values, err := usageLogInsertValues(rec, rec.OccurredAt)
	if err != nil {
		return usage.Row{}, err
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
	return usage.Row{Columns: cols, Values: values, IsImage: usagemodel.IsImageGen(rec.Model)}, nil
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
