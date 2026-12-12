package routingbundle

import (
	"errors"
	"fmt"
	"maps"
	"sync"
	"sync/atomic"

	"github.com/DevilGenius/airgate-core/internal/pricing"
	"github.com/DevilGenius/airgate-sdk/metering"
)

var ErrNotReady = errors.New("routing data plane not ready")

type runtimeRoot struct {
	groups map[int64]groupRoute
	// Keyed by immutable execution version, including unbound publications.
	// Missing means not checked yet; an empty message means success.
	checks  map[int64]string
	blocked string
}

type groupRoute struct {
	bundleID   int64
	snapshot   *Snapshot
	failure    string
	priorities map[int]int
}

func (g *groupRoute) install(snapshot *Snapshot) {
	g.snapshot, g.failure = snapshot, ""
	if len(g.priorities) != 0 {
		view := *snapshot
		view.priorities = g.priorities
		g.snapshot = &view
	}
}

type GroupBinding struct {
	GroupID    int64       `json:"group_id"`
	BundleID   int64       `json:"bundle_id"`
	Revision   int64       `json:"revision"`
	VersionID  int64       `json:"-"` // immutable execution identity, not the editor ID
	Priorities map[int]int `json:"-"`
}

func (b GroupBinding) version() int64 {
	if b.VersionID != 0 {
		return b.VersionID
	}
	return b.BundleID
}

// Runtime captures a binding and immutable bundle together. Independent groups
// can use different published versions; publication never changes a binding.
type Runtime struct {
	// All publishers targeting this data plane must serialize the complete
	// load/commit/install sequence. Readers only load root, never this mutex.
	writer sync.Mutex
	root   atomic.Pointer[runtimeRoot]
}

func (r *Runtime) Block(reason string) { r.root.Store(&runtimeRoot{blocked: reason}) }

// Validated checks the exact version observed under the binding transaction lock.
func (r *Runtime) Validated(version int64) bool {
	if r == nil {
		return false
	}
	root := r.root.Load()
	if root == nil || root.blocked != "" {
		return false
	}
	reason, checked := root.checks[version]
	return checked && reason == ""
}

// Annotate reads one coherent validation result set for an admin page. Never
// attach a prior revision's failure to a newly saved configuration.
func (r *Runtime) Annotate(items []DraftSummary) {
	root := r.root.Load()
	for i := range items {
		item := &items[i]
		item.ValidationStatus, item.ValidationError = "pending", ""
		if root == nil || root.blocked != "" {
			continue
		}
		if reason, ok := root.checks[item.VersionID]; ok {
			item.ValidationStatus = "passed"
			if reason != "" {
				item.ValidationStatus, item.ValidationError = "failed", reason
			}
		}
	}
}

func (r *Runtime) Replace(bundles map[int64]*Snapshot, bindings []GroupBinding) error {
	r.writer.Lock()
	defer r.writer.Unlock()
	return r.replace(bundles, bindings, nil)
}

func (r *Runtime) replace(bundles map[int64]*Snapshot, bindings []GroupBinding, checks map[int64]string) error {
	root := &runtimeRoot{groups: make(map[int64]groupRoute, len(bindings)), checks: make(map[int64]string, len(checks))}
	maps.Copy(root.checks, checks)
	for id, s := range bundles {
		if s == nil || id != s.id || checks[id] != "" {
			return errors.New("invalid bundle snapshot")
		}
		root.checks[id] = ""
	}
	for _, b := range bindings {
		view, failure := bundles[b.version()], checks[b.version()]
		if b.GroupID <= 0 || b.Revision <= 0 || (view == nil && failure == "") {
			return errors.New("invalid group binding")
		}
		if _, exists := root.groups[b.GroupID]; exists {
			return errors.New("duplicate group binding")
		}
		route := groupRoute{bundleID: b.BundleID, failure: failure, priorities: maps.Clone(b.Priorities)}
		if view != nil && failure == "" {
			route.install(view)
		}
		root.groups[b.GroupID] = route
	}
	r.root.Store(root)
	return nil
}

// swapPublished runs under the runtime writer lock after commit. Rebuild from
// the winning root on contention; never resurrect a blocked runtime. Readers
// see all bound groups switch together and in-flight snapshots stay immutable.
func (r *Runtime) swapPublished(id int64, next *Snapshot) {
	for {
		current := r.root.Load()
		if current == nil || current.blocked != "" {
			return
		}
		groups := maps.Clone(current.groups)
		for groupID, route := range groups {
			if route.bundleID != id {
				continue
			}
			route.install(next)
			groups[groupID] = route
		}
		checks := maps.Clone(current.checks)
		if checks == nil {
			checks = make(map[int64]string)
		}
		checks[next.ID()] = ""
		if r.root.CompareAndSwap(current, &runtimeRoot{groups: groups, checks: checks}) {
			return
		}
	}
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
// cannot enter this API. Missing counters yield a provisional cost for known usage.
func (p Plan) Calculate(candidateIndex int, usage metering.Measurement) (BaseCost, error) {
	if candidateIndex < 0 || candidateIndex >= len(p.Candidates) {
		return BaseCost{}, errors.New("invalid compiled pricing plan")
	}
	target := p.Candidates[candidateIndex]
	if p.chargePrice == nil || target.actualPrice == nil {
		return BaseCost{}, errors.New("missing compiled request or target price")
	}
	charge, err := p.chargePrice.Calculate(usage)
	if err != nil {
		return BaseCost{}, err
	}
	actual := charge
	if target.actualPrice != p.chargePrice {
		actual, err = target.actualPrice.Calculate(usage)
		if err != nil {
			return BaseCost{}, err
		}
	}
	return BaseCost{BundleID: p.BundleID, TargetKey: target.TargetKey, EffectiveModel: target.RegisteredModel, Actual: actual, Charge: charge}, nil
}
