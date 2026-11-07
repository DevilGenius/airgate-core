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

type runtimeRoot struct {
	bundles  map[int64]*Snapshot
	bindings map[int64]GroupBinding
	failures map[int64]string
}

type GroupBinding struct {
	GroupID  int64 `json:"group_id"`
	BundleID int64 `json:"bundle_id"`
	Revision int64 `json:"revision"`
}

// Runtime captures a binding and immutable bundle together. Independent groups
// can use different published versions; publication never changes a binding.
type Runtime struct {
	mu      sync.Mutex
	root    atomic.Pointer[runtimeRoot]
	blocked atomic.Pointer[string]
}

func (r *Runtime) Block(reason string) { r.blocked.Store(&reason) }

func (r *Runtime) Replace(bundles map[int64]*Snapshot, bindings []GroupBinding) error {
	return r.replace(bundles, bindings, nil)
}

func (r *Runtime) replace(bundles map[int64]*Snapshot, bindings []GroupBinding, failures map[int64]string) error {
	root := &runtimeRoot{bundles: make(map[int64]*Snapshot), bindings: make(map[int64]GroupBinding), failures: make(map[int64]string)}
	for id, reason := range failures {
		root.failures[id] = reason
	}
	for id, s := range bundles {
		if s == nil || id != s.id {
			return errors.New("invalid bundle snapshot")
		}
		root.bundles[id] = s
	}
	for _, b := range bindings {
		if b.GroupID <= 0 || b.Revision <= 0 || (root.bundles[b.BundleID] == nil && root.failures[b.BundleID] == "") {
			return errors.New("invalid group binding")
		}
		if _, exists := root.bindings[b.GroupID]; exists {
			return errors.New("duplicate group binding")
		}
		root.bindings[b.GroupID] = b
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	r.root.Store(root)
	r.blocked.Store(nil)
	return nil
}

func (r *Runtime) CaptureGroup(groupID, expectedBundle int64) (*Snapshot, error) {
	if reason := r.blocked.Load(); reason != nil {
		return nil, fmt.Errorf("%w: %s", ErrNotReady, *reason)
	}
	root := r.root.Load()
	if root == nil {
		return nil, ErrNotReady
	}
	b, ok := root.bindings[groupID]
	if !ok || b.BundleID == 0 {
		return nil, ErrDenied
	}
	if expectedBundle != 0 && b.BundleID != expectedBundle {
		return nil, ErrNotReady
	}
	if reason := root.failures[b.BundleID]; reason != "" {
		return nil, fmt.Errorf("%w: bundle %d: %s", ErrNotReady, b.BundleID, reason)
	}
	s := root.bundles[b.BundleID]
	if s == nil {
		return nil, ErrNotReady
	}
	return s, nil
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
