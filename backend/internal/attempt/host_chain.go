package attempt

import (
	"context"
	"errors"
	"strconv"
	"time"

	"github.com/DevilGenius/airgate-core/internal/billing"
	"github.com/DevilGenius/airgate-sdk/execution"
)

// Admission races do not consume sends, but each creates a journal row. Bound
// both a saturated group and the whole chain, including capacity wakeups.
const (
	maxBlockedPerGroup = 8
	maxBlockedPerChain = 16
)

// HostChain belongs to one automatic Host invocation, never a task queue or
// process. There is one root, one receipt and at most one sale, even if two
// groups bind different price plans. Empty groups need no journal round trip.
type HostChain struct {
	Remaining int
	More      bool
	Next      bool
	current   *billing.RequestRecord
	journal   Journal
	failed    map[failedTarget]int64
	unsafe    bool
	blocked   int
}

type failedTarget struct {
	account int
	model   string
}

func (h *HostChain) excluded(group int, account int, model string) bool {
	if h == nil || h.failed == nil {
		return false
	}
	for _, target := range [2]failedTarget{{account, model}, {account, ""}} {
		if previous, ok := h.failed[target]; ok && previous != int64(group) {
			return true
		}
	}
	return false
}

func (h *HostChain) observe(record AttemptRecord, result execution.Result, dispatched bool) {
	if !dispatched {
		h.blocked++
		return
	}
	h.Remaining--
	if result.Usage != nil || (result.Evidence != execution.NotSent && result.Evidence != execution.Rejected) {
		h.unsafe = true
		return
	}
	id, err := strconv.Atoi(record.AccountID)
	if err != nil {
		return
	}
	model := record.ExecutionModel
	if f := result.Failure; f != nil && (f.Class == execution.Authentication || f.Class == execution.AccountDisabled || f.Class == execution.RefreshRequired) {
		model = ""
	}
	if h.failed == nil {
		h.failed = make(map[failedTarget]int64)
	}
	h.failed[failedTarget{id, model}] = record.GroupID
}

func (h *HostChain) begin(ctx context.Context, j Journal, root billing.RequestRecord) error {
	if root.HostPlugin == "" || root.APIKeyID != 0 || h.unsafe {
		return ErrJournalConflict
	}
	if h.current == nil {
		if err := j.BeginRequest(ctx, root); err != nil {
			return err
		}
	} else {
		mover, ok := j.(interface {
			MoveHostRequest(context.Context, billing.RequestRecord, billing.RequestRecord) error
		})
		if !ok {
			return ErrJournalConflict
		}
		if err := mover.MoveHostRequest(ctx, *h.current, root); err != nil {
			return err
		}
	}
	h.current, h.journal = &root, j
	return nil
}

// Close finalizes an exhausted prefix if every later group was empty, failed
// validation or the caller canceled between groups. A successful run clears it.
func (h *HostChain) Close(ctx context.Context) error {
	if h.current == nil {
		return nil
	}
	persist, cancel := context.WithTimeout(context.WithoutCancel(ctx), 10*time.Second)
	defer cancel()
	return h.journal.FinishRequest(persist, *h.current, nil, false, errors.Join(ErrNoCandidate, ctx.Err()))
}

func (j *DurableJournal) MoveHostRequest(ctx context.Context, prior, next billing.RequestRecord) error {
	if prior.RequestID != next.RequestID || prior.UserID != next.UserID || prior.HostPlugin == "" || prior.HostPlugin != next.HostPlugin || prior.OriginName != next.OriginName || prior.APIKeyID != 0 || next.APIKeyID != 0 || prior.GroupID == next.GroupID || prior.RequestedModel != next.RequestedModel {
		return ErrJournalConflict
	}
	old, err := prior.Identity()
	if err != nil {
		return err
	}
	identity, err := next.Identity()
	if err != nil {
		return err
	}
	return j.Store.MoveHostRequest(ctx, next, old, identity)
}
