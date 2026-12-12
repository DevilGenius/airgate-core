package scheduler

import (
	"context"
	"time"

	"github.com/DevilGenius/airgate-core/ent"
)

type RoutingPool struct {
	Model    string
	Accounts []*ent.Account
	Binding  int
}
type RouteChoice struct {
	Account  *ent.Account
	Binding  int
	priority int
	weight   uint64
	state    Schedulability
	demoted  bool
}

// Each account gets exactly one draw, even if multiple templates or execution
// models can reach it. A single sorted pool is already unique and needs no map.
func (s *Scheduler) SelectRoutingPool(ctx context.Context, pools []RoutingPool, priority func(int, int) int) (RouteChoice, error) {
	if len(pools) == 0 {
		return RouteChoice{}, ErrNoAvailableAccount
	}
	var draw routeDraw
	now := time.Now()
	if len(pools) == 1 && strictlyIncreasingIDs(pools[0].Accounts) {
		pool := pools[0]
		if len(pool.Accounts) == 0 {
			return RouteChoice{}, ErrNoAvailableAccount
		}
		err := s.scorePool(ctx, pool, nil, now, priority, draw.add)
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
				RoutingPool: RoutingPool{Model: pool.Model, Accounts: make([]*ent.Account, 0, len(pool.Accounts))},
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
		if err := s.scorePool(ctx, group.RoutingPool, group.bindings, now, priority, accept); err != nil {
			return RouteChoice{}, err
		}
	}
	for _, candidate := range choices {
		draw.add(candidate)
	}
	return draw.result()
}

func strictlyIncreasingIDs(accounts []*ent.Account) bool {
	for i := 1; i < len(accounts); i++ {
		if accounts[i-1].ID >= accounts[i].ID {
			return false
		}
	}
	return true
}

func (s *Scheduler) scorePool(ctx context.Context, pool RoutingPool, bindings []int, now time.Time, priority func(int, int) int, accept func(RouteChoice)) error {
	snapshot := s.loadedSelectionSnapshot(ctx, pool.Accounts, pool.Model, now)
	if snapshot.err != nil {
		return snapshot.err
	}
	normalized := normalizeSuccessRateModel(pool.Model)
	for i, account := range pool.Accounts {
		state := s.checkSchedulabilityResult(ctx, account, pool.Model, now, false, snapshot).normal
		if state == NotSchedulable {
			continue
		}
		id := account.ID
		weight := accountSelectionWeight(account, snapshot.currentLoad(s, ctx, id))
		if weight == 0 {
			continue
		}
		binding := pool.Binding
		if bindings != nil {
			binding = bindings[i]
		}
		accept(RouteChoice{
			Account: account, Binding: binding, state: state, weight: weight,
			priority: priority(id, account.Priority),
			demoted:  s.modelSuccessRate != nil && s.modelSuccessRate.isDemotedAt(id, normalized, account.ModelDowngradeThreshold, now),
		})
	}
	return nil
}

type routeDraw struct {
	best RouteChoice
	sum  weightTotal
}

func (d *routeDraw) add(candidate RouteChoice) {
	if d.best.Account == nil || candidate.better(d.best) {
		d.best = candidate
		d.sum = weightTotal{lo: candidate.weight}
		return
	}
	if d.best.better(candidate) {
		return
	}
	d.sum.add(candidate.weight)
	if draw := d.sum.draw(); draw.hi == 0 && draw.lo < candidate.weight {
		d.best = candidate
	}
}

func (d *routeDraw) result() (RouteChoice, error) {
	if d.best.Account == nil {
		return RouteChoice{}, ErrNoAvailableAccount
	}
	return d.best, nil
}

func (c RouteChoice) better(other RouteChoice) bool {
	if c.priority != other.priority {
		return c.priority > other.priority
	}
	if c.state != other.state {
		return c.state < other.state
	}
	return !c.demoted && other.demoted
}
