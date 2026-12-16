package attempt

import (
	"context"
	"errors"
	"strconv"
	"sync"
	"time"

	"github.com/DevilGenius/airgate-core/internal/scheduler"
	"github.com/DevilGenius/airgate-sdk/execution"
)

var ErrRPM = errors.New("account RPM exhausted")

// Limits must be loaded from current account authorization, not plugin fields.
// Lookup also checks dynamic revocation immediately before each repair/retry.
type Limits struct {
	Concurrency int
	RPM         int
}

type LimitsLookup func(context.Context, execution.Request) (Limits, error)

type AccountSlots interface {
	Distributed() bool
	AcquireSlot(context.Context, int, string, int, time.Duration) error
	RenewSlot(context.Context, int, string, time.Duration) (bool, error)
	ReleaseSlot(context.Context, int, string)
}

type AccountRPM interface {
	TryIncrementRPM(context.Context, int, int, ...*scheduler.RPMReservation) (bool, error)
	DecrementRPM(context.Context, int, ...*scheduler.RPMReservation)
}

// SchedulerAdmission reuses the scheduler's Redis primitives, but never takes
// a user/root-request slot: holding those while repairing must not deadlock.
type SchedulerAdmission struct {
	Slots         AccountSlots
	RPM           AccountRPM
	Lookup        LimitsLookup
	TTL           time.Duration
	CapacityQueue *scheduler.CapacityQueue
	GroupID       int
}

func (a *SchedulerAdmission) Acquire(ctx context.Context, req execution.Request) (context.Context, Permit, error) {
	if a.Slots == nil || !a.Slots.Distributed() || a.RPM == nil || a.Lookup == nil {
		return nil, nil, errors.New("distributed admission unavailable")
	}
	id, err := strconv.Atoi(req.Account.ID)
	if err != nil || id <= 0 || req.AttemptID == "" {
		return nil, nil, errors.New("invalid account or attempt identity")
	}
	limits, err := a.Lookup(ctx, req)
	if err != nil {
		return nil, nil, err
	}
	if limits.Concurrency < 0 || limits.RPM < 0 {
		return nil, nil, errors.New("invalid account limits")
	}
	ttl := scheduler.SlotTTL(a.TTL)
	if err := a.Slots.AcquireSlot(ctx, id, req.AttemptID, limits.Concurrency, ttl); err != nil {
		return nil, nil, err
	}
	p := &accountPermit{owner: a, accountID: id, attemptID: req.AttemptID, platform: req.Account.Platform, model: req.Model}
	leaseCtx := ctx
	if limits.Concurrency > 0 {
		leaseCtx, p.stop = scheduler.MaintainLease(ctx, ttl, func(ctx context.Context) (bool, error) {
			return a.Slots.RenewSlot(ctx, id, req.AttemptID, ttl)
		})
	}
	allowed, err := a.RPM.TryIncrementRPM(leaseCtx, id, limits.RPM, &p.reservation)
	if err != nil || !allowed {
		// An ambiguous Redis increment must not be refunded or retried here.
		p.Finish(execution.PossiblyExecuted)
		if err == nil {
			err = ErrRPM
		}
		return nil, nil, err
	}
	p.reserved = true
	return leaseCtx, p, nil
}

type accountPermit struct {
	once        sync.Once
	owner       *SchedulerAdmission
	accountID   int
	attemptID   string
	platform    string
	model       string
	reservation scheduler.RPMReservation
	reserved    bool
	stop        func()
}

func (p *accountPermit) Finish(evidence execution.Evidence) {
	p.once.Do(func() {
		if p.stop != nil {
			p.stop()
		}
		// Caller cancellation must not prevent releasing a distributed permit.
		ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		defer cancel()
		p.owner.Slots.ReleaseSlot(ctx, p.accountID, p.attemptID)
		if p.owner.CapacityQueue != nil {
			p.owner.CapacityQueue.Notify(scheduler.NewCapacityPoolKey(
				p.owner.GroupID,
				p.platform,
				scheduler.ModelFamily(p.platform, p.model),
			))
		}
		if p.reserved && evidence == execution.NotSent {
			p.owner.RPM.DecrementRPM(ctx, p.accountID, &p.reservation)
		}
	})
}
