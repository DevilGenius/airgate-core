package billing

import (
	"context"
	"log/slog"
	"math/big"
	"strings"
	"time"

	"github.com/google/uuid"

	"github.com/DevilGenius/airgate-core/internal/infra/accountcache"
)

// Correction is a reviewed final sale base for the delivered chain, not a
// plugin quote. OperationID identifies one immutable review across all requests.
type Correction struct {
	OperationID string     `json:"operation_id"`
	Actor       string     `json:"actor"`
	Reason      string     `json:"reason"`
	Base        string     `json:"corrected_base"`
	Expected    Adjustment `json:"expected_delta"`
}

// AdjustmentEffect identifies derived state that can be refreshed after commit.
type AdjustmentEffect struct {
	APIKeyID, AccountID int
	OccurredAt          time.Time
}

// The store invokes review under the root lock. Exact replays return no effect.
type CorrectionStore interface {
	Provisional(context.Context, string, int64) (PostedRequest, error)
	Correct(context.Context, string, int64, Correction, func(PostedRequest) (Revision, error)) (*AdjustmentEffect, error)
}

type Reconciliation struct {
	Store    CorrectionStore
	Recorder *Recorder
}

func (s Reconciliation) PreviewAdjustment(ctx context.Context, id string, version int64, base *big.Rat) (Adjustment, error) {
	if s.Store == nil || id == "" || version <= 0 {
		return Adjustment{}, ErrAdjustmentConflict
	}
	p, err := s.Store.Provisional(ctx, id, version)
	if err != nil {
		return Adjustment{}, err
	}
	revision, err := p.reprice(id, version, base)
	return revision.Delta, err
}

func (s Reconciliation) ConfirmAdjustment(ctx context.Context, id string, version int64, c Correction) (Adjustment, error) {
	op, err := uuid.Parse(c.OperationID)
	if err != nil || op == uuid.Nil || s.Store == nil || id == "" || version <= 0 || strings.TrimSpace(c.Actor) == "" || len(c.Actor) > 128 || strings.TrimSpace(c.Reason) == "" || len(c.Reason) > 1024 || len(c.Base) > 32 || !settlementDecimal.MatchString(c.Base) {
		return Adjustment{}, ErrAdjustmentConflict
	}
	c.OperationID = op.String()
	base, ok := new(big.Rat).SetString(c.Base)
	if !ok {
		return Adjustment{}, ErrAdjustmentConflict
	}
	effect, err := s.Store.Correct(ctx, id, version, c, func(p PostedRequest) (Revision, error) {
		revision, err := p.reprice(id, version, base)
		if err != nil || revision.Delta != c.Expected {
			return Revision{}, ErrAdjustmentConflict
		}
		return revision, nil
	})
	if err != nil {
		return Adjustment{}, err
	}
	if effect != nil && s.Recorder != nil {
		s.Recorder.adjustmentCommitted(ctx, *effect, c.Expected)
	}
	return c.Expected, nil
}

// A review is not another request. Invalidate the original account/day so the
// next read can rebuild from SQL; never add tokens or increment request counts.
func (r *Recorder) adjustmentCommitted(ctx context.Context, e AdjustmentEffect, delta Adjustment) {
	if e.APIKeyID > 0 && delta.KeyBilled != "0.00000000" {
		r.scheduleKeyAlerts([]int{e.APIKeyID})
	}
	if r.rdb == nil || e.AccountID <= 0 || delta.UserDebit == "0.00000000" {
		return
	}
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), time.Second)
	defer cancel()
	key := accountcache.TodayStatsKey(accountcache.Day(e.OccurredAt))
	if err := r.rdb.HDel(ctx, key, accountcache.TodayStatsFields(e.AccountID)...).Err(); err != nil {
		slog.WarnContext(ctx, "adjustment_cache_invalidation_failed", "account_id", e.AccountID, "error", err)
	}
}
