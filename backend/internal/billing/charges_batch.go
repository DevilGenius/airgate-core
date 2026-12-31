package billing

import (
	"context"
	"sort"
	"strconv"

	"github.com/DevilGenius/airgate-core/ent"
	"github.com/DevilGenius/airgate-core/internal/infra/store/usage"
)

func sortedBillingIDs[V any](values map[int]V) []int {
	ids := make([]int, 0, len(values))
	for id := range values {
		ids = append(ids, id)
	}
	sort.Ints(ids)
	return ids
}

func applyUsageChargesBatch(ctx context.Context, tx *ent.Tx, batch []UsageRecord) error {
	deltas := make([]usage.Delta, 0, len(batch))
	for _, rec := range batch {
		// Virtual payer costs are recorded in usage and rollups, not users.
		if rec.SystemProbe {
			continue
		}
		if rec.ActualCost <= 0 && (rec.APIKeyID <= 0 || rec.BilledCost <= 0) {
			continue
		}
		// The recorder only posts positive usage. Refunds require a reviewed
		// adjustment. Do not sum float64 amounts in a Go accumulator.
		deltas = append(deltas, usage.Delta{
			UserID: int64(rec.UserID), KeyID: int64(rec.APIKeyID),
			Debit:  strconv.FormatFloat(max(0, rec.ActualCost), 'f', -1, 64),
			Billed: strconv.FormatFloat(max(0, rec.BilledCost), 'f', -1, 64),
		})
	}
	return usage.PostBalances(ctx, tx.Driver(), deltas)
}
