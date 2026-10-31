package routingbundle

import (
	"errors"
	"fmt"
	"sync"
	"sync/atomic"

	"github.com/DevilGenius/airgate-sdk/metering"
	"github.com/DevilGenius/airgate-sdk/pricing"
)

var ErrNotReady = errors.New("routing data plane not ready")

type active struct {
	generation int64
	snapshot   *Snapshot
}

// Runtime is initially unready. The publisher invokes Activate only AFTER the
// database CAS commits. Prepare/compile failures never replace the active root.
type Runtime struct {
	mu      sync.Mutex
	root    atomic.Pointer[active]
	blocked atomic.Pointer[string]
}

func (r *Runtime) Block(reason string) { r.blocked.Store(&reason) }

func (r *Runtime) Activate(generation int64, snapshot *Snapshot) error {
	if generation <= 0 || snapshot == nil {
		return errors.New("invalid activation")
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if old := r.root.Load(); old != nil {
		if generation == old.generation && snapshot.id == old.snapshot.id {
			if snapshot.sourceDigest != old.snapshot.sourceDigest {
				return errors.New("active bundle content changed")
			}
			r.blocked.Store(nil)
			return nil
		}
		if generation <= old.generation {
			return errors.New("stale or conflicting activation")
		}
	}
	r.root.Store(&active{generation: generation, snapshot: snapshot})
	r.blocked.Store(nil)
	return nil
}

// Capture is called once per root request. Retry/fallback retain this pointer.
// expectedBundle is supplied by a version-aware ingress; zero is local mode.
func (r *Runtime) Capture(expectedBundle int64) (*Snapshot, error) {
	if reason := r.blocked.Load(); reason != nil {
		return nil, fmt.Errorf("%w: %s", ErrNotReady, *reason)
	}
	a := r.root.Load()
	if a == nil {
		return nil, ErrNotReady
	}
	if expectedBundle != 0 && expectedBundle != a.snapshot.id {
		return nil, fmt.Errorf("%w: requested bundle %d", ErrNotReady, expectedBundle)
	}
	return a.snapshot, nil
}

type BaseCost struct {
	BundleID       int64
	TargetKey      string
	EffectiveModel string
	Actual         pricing.Cost
	Charge         pricing.Cost
}

// Calculate uses one resolved plan and one selected candidate. Provider amounts
// cannot enter this API. Missing usage yields reconciliation, never zero cost.
func (p Plan) Calculate(candidateIndex int, usage metering.Measurement) (BaseCost, error) {
	if p.ChargePrice == nil || candidateIndex < 0 || candidateIndex >= len(p.Candidates) {
		return BaseCost{}, errors.New("invalid compiled pricing plan")
	}
	target := p.Candidates[candidateIndex]
	if target.ActualPrice == nil {
		return BaseCost{}, errors.New("missing actual price")
	}
	actual, err := target.ActualPrice.Calculate(usage)
	if err != nil {
		return BaseCost{}, err
	}
	charge, err := p.ChargePrice.Calculate(usage)
	if err != nil {
		return BaseCost{}, err
	}
	return BaseCost{BundleID: p.BundleID, TargetKey: target.TargetKey, EffectiveModel: p.EffectiveModel, Actual: actual, Charge: charge}, nil
}
