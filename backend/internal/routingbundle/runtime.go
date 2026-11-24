package routingbundle

import (
	"errors"
	"fmt"
	"maps"
	"sync/atomic"

	"github.com/DevilGenius/airgate-sdk/metering"
	"github.com/DevilGenius/airgate-sdk/pricing"
)

var ErrNotReady = errors.New("routing data plane not ready")

type runtimeRoot struct {
	groups  map[int64]groupRoute
	blocked string
}

type groupRoute struct {
	bundleID int64
	snapshot *Snapshot
	failure  string
}

type GroupBinding struct {
	GroupID    int64       `json:"group_id"`
	BundleID   int64       `json:"bundle_id"`
	Revision   int64       `json:"revision"`
	Priorities map[int]int `json:"-"`
}

// Runtime captures a binding and immutable bundle together. Independent groups
// can use different published versions; publication never changes a binding.
type Runtime struct {
	root atomic.Pointer[runtimeRoot]
}

func (r *Runtime) Block(reason string) { r.root.Store(&runtimeRoot{blocked: reason}) }

func (r *Runtime) Replace(bundles map[int64]*Snapshot, bindings []GroupBinding) error {
	return r.replace(bundles, bindings, nil)
}

func (r *Runtime) replace(bundles map[int64]*Snapshot, bindings []GroupBinding, failures map[int64]string) error {
	root := &runtimeRoot{groups: make(map[int64]groupRoute, len(bindings))}
	for id, s := range bundles {
		if s == nil || id != s.id {
			return errors.New("invalid bundle snapshot")
		}
	}
	for _, b := range bindings {
		view, failure := bundles[b.BundleID], failures[b.BundleID]
		if b.GroupID <= 0 || b.Revision <= 0 || (view == nil && failure == "") {
			return errors.New("invalid group binding")
		}
		if _, exists := root.groups[b.GroupID]; exists {
			return errors.New("duplicate group binding")
		}
		if view != nil && len(b.Priorities) > 0 {
			groupView := *view
			groupView.priorities = maps.Clone(b.Priorities)
			view = &groupView
		}
		root.groups[b.GroupID] = groupRoute{bundleID: b.BundleID, snapshot: view, failure: failure}
	}
	r.root.Store(root)
	return nil
}

func (r *Runtime) CaptureGroup(groupID, expectedBundle int64) (*Snapshot, error) {
	root := r.root.Load()
	if root == nil {
		return nil, ErrNotReady
	}
	if root.blocked != "" {
		return nil, fmt.Errorf("%w: %s", ErrNotReady, root.blocked)
	}
	group, ok := root.groups[groupID]
	if !ok {
		return nil, ErrDenied
	}
	if expectedBundle != 0 && group.bundleID != expectedBundle {
		return nil, ErrNotReady
	}
	if group.failure != "" {
		return nil, fmt.Errorf("%w: bundle %d: %s", ErrNotReady, group.bundleID, group.failure)
	}
	return group.snapshot, nil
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
	if candidateIndex < 0 || candidateIndex >= len(p.Candidates) {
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
	charge, err := target.ChargePrice.Calculate(usage)
	if err != nil {
		return BaseCost{}, err
	}
	return BaseCost{BundleID: p.BundleID, TargetKey: target.TargetKey, EffectiveModel: target.RegisteredModel, Actual: actual, Charge: charge}, nil
}
