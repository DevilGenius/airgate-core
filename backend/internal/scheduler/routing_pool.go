package scheduler

import (
	"context"
	"math/rand/v2"
	"time"

	"github.com/DevilGenius/airgate-core/internal/routegraph"
)

type RoutingPool struct {
	Model    string
	Accounts []*routegraph.AccountNode
	Binding  int
}
type RouteChoice struct {
	Account   *routegraph.AccountNode
	Binding   int
	load      float64
	state     Schedulability
	demoted   bool
	preferred bool
}

// Each account gets exactly one draw, even if multiple templates or execution
// models can reach it. A single sorted pool is already unique and needs no map.
func (s *Scheduler) SelectRoutingPool(ctx context.Context, pools []RoutingPool) (RouteChoice, error) {
	return s.SelectRoutingPoolPreferred(ctx, pools, 0)
}

// A soft preference breaks ties before load, never before priority, health or
// model quality. Every candidate still passes saturation and cooldown checks.
func (s *Scheduler) SelectRoutingPoolPreferred(ctx context.Context, pools []RoutingPool, preferred int) (RouteChoice, error) {
	if len(pools) == 0 {
		return RouteChoice{}, ErrNoAvailableAccount
	}
	draw := routeDraw{preferred: preferred}
	now := time.Now()
	if len(pools) == 1 && strictlyIncreasingIDs(pools[0].Accounts) {
		pool := pools[0]
		if len(pool.Accounts) == 0 {
			return RouteChoice{}, ErrNoAvailableAccount
		}
		err := s.scorePool(ctx, pool, nil, now, draw.add, &draw.blocked)
		if err != nil {
			return RouteChoice{}, err
		}
		return draw.result()
	}

	// Merge overlapping paths before reading runtime state. Store only the
	// earliest binding per ID, not an entire RouteChoice for every path.
	type mergedPool struct {
		RoutingPool
		indexes  map[int]int
		bindings []int
	}
	byModel := make(map[string]*mergedPool)
	for _, pool := range pools {
		if len(pool.Accounts) == 0 {
			continue
		}
		group := byModel[pool.Model]
		if group == nil {
			group = &mergedPool{
				RoutingPool: RoutingPool{Model: pool.Model, Accounts: make([]*routegraph.AccountNode, 0, len(pool.Accounts))},
				indexes:     make(map[int]int, len(pool.Accounts)),
				bindings:    make([]int, 0, len(pool.Accounts)),
			}
			byModel[pool.Model] = group
		}
		for _, a := range pool.Accounts {
			if index, ok := group.indexes[a.ID]; ok {
				if pool.Binding < group.bindings[index] {
					group.bindings[index] = pool.Binding
					group.Accounts[index] = a
				}
				continue
			}
			group.indexes[a.ID] = len(group.Accounts)
			group.Accounts = append(group.Accounts, a)
			group.bindings = append(group.bindings, pool.Binding)
		}
	}
	var choices map[int]RouteChoice
	accept := draw.add
	if len(byModel) > 1 {
		choices = make(map[int]RouteChoice)
		accept = func(option RouteChoice) {
			id := option.Account.ID
			previous, ok := choices[id]
			if !ok || option.better(previous) || !previous.better(option) && option.Binding < previous.Binding {
				choices[id] = option
			}
		}
	}
	for _, group := range byModel {
		if err := s.scorePool(ctx, group.RoutingPool, group.bindings, now, accept, &draw.blocked); err != nil {
			return RouteChoice{}, err
		}
	}
	for _, candidate := range choices {
		draw.add(candidate)
	}
	return draw.result()
}

func strictlyIncreasingIDs(accounts []*routegraph.AccountNode) bool {
	for i := 1; i < len(accounts); i++ {
		if accounts[i-1].ID >= accounts[i].ID {
			return false
		}
	}
	return true
}

func (s *Scheduler) scorePool(ctx context.Context, pool RoutingPool, bindings []int, now time.Time, accept func(RouteChoice), blocked *CapacityBlockedError) error {
	snapshot := s.loadedSelectionSnapshot(ctx, pool.Accounts, pool.Model, now)
	if snapshot.err != nil {
		return snapshot.err
	}
	normalized := normalizeSuccessRateModel(pool.Model)
	for i, account := range pool.Accounts {
		binding := pool.Binding
		if bindings != nil {
			binding = bindings[i]
		}
		res := s.checkSchedulabilityResult(ctx, account.Account, pool.Model, now, false, snapshot)
		if res.normal == NotSchedulable {
			if res.capacityBlocked {
				blocked.add(binding)
			}
			continue
		}
		id := account.ID
		load := utilization(account, snapshot.currentLoad(s, ctx, id))
		if load >= 1 {
			blocked.add(binding)
			continue
		}
		accept(RouteChoice{
			Account: account, Binding: binding, state: res.normal, load: load,
			demoted: s.modelSuccessRate != nil && s.modelSuccessRate.isDemotedAt(id, normalized, account.ModelDowngradeThreshold, now),
		})
	}
	return nil
}

// CapacityBlockedError identifies the saturated bindings in the caller's layer.
type CapacityBlockedError struct {
	Bindings map[int]struct{}
}

func (e *CapacityBlockedError) Error() string { return ErrAccountCapacityExhausted.Error() }
func (e *CapacityBlockedError) Unwrap() error { return ErrAccountCapacityExhausted }

func (e *CapacityBlockedError) add(binding int) {
	if e.Bindings == nil {
		e.Bindings = make(map[int]struct{})
	}
	e.Bindings[binding] = struct{}{}
}

type routeDraw struct {
	best      RouteChoice
	ties      int
	preferred int
	blocked   CapacityBlockedError
}

func (d *routeDraw) add(candidate RouteChoice) {
	candidate.preferred = d.preferred > 0 && candidate.Account.ID == d.preferred
	if d.best.Account == nil || candidate.better(d.best) {
		d.best = candidate
		d.ties = 1
		return
	}
	if d.best.better(candidate) {
		return
	}
	// Uniform reservoir sampling among equally eligible, equally busy members.
	d.ties++
	if rand.IntN(d.ties) == 0 {
		d.best = candidate
	}
}

func (d *routeDraw) result() (RouteChoice, error) {
	if d.best.Account == nil {
		if len(d.blocked.Bindings) > 0 {
			return RouteChoice{}, &d.blocked
		}
		return RouteChoice{}, ErrNoAvailableAccount
	}
	return d.best, nil
}

func (c RouteChoice) better(other RouteChoice) bool {
	if c.Account.Priority != other.Account.Priority {
		return c.Account.Priority > other.Account.Priority
	}
	if c.state != other.state {
		return c.state < other.state
	}
	if c.demoted != other.demoted {
		return !c.demoted
	}
	if c.preferred != other.preferred {
		return c.preferred
	}
	return c.load < other.load
}
