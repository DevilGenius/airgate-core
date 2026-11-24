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

func (s *Scheduler) SelectRoutingPool(ctx context.Context, pools []RoutingPool, priority func(int, int) int) (RouteChoice, error) {
	byModel := make(map[string]map[int]RouteChoice, len(pools))
	for _, pool := range pools {
		if len(pool.Accounts) == 0 {
			continue
		}
		options := byModel[pool.Model]
		if options == nil {
			options = make(map[int]RouteChoice, len(pool.Accounts))
			byModel[pool.Model] = options
		}
		for _, account := range pool.Accounts {
			if previous, ok := options[account.ID]; !ok || pool.Binding < previous.Binding {
				options[account.ID] = RouteChoice{Account: account, Binding: pool.Binding}
			}
		}
	}
	now := time.Now()
	choices := make(map[int]RouteChoice)
	for model, options := range byModel {
		accounts := make([]*ent.Account, 0, len(options))
		for _, option := range options {
			accounts = append(accounts, option.Account)
		}
		snapshot := s.loadedSelectionSnapshot(ctx, accounts, model, now)
		if snapshot.err != nil {
			return RouteChoice{}, snapshot.err
		}
		for id, option := range options {
			account := option.Account
			option.state = s.checkSchedulabilityResult(ctx, account, model, now, false, snapshot).normal
			if option.state == NotSchedulable {
				continue
			}
			option.weight = accountSelectionWeight(account, snapshot.currentLoad(s, ctx, id))
			if option.weight == 0 {
				continue
			}
			option.priority = priority(id, account.Priority)
			option.demoted = s.modelSuccessRate != nil && s.modelSuccessRate.isDemotedAt(id, normalizeSuccessRateModel(model), account.ModelDowngradeThreshold, now)
			previous, ok := choices[id]
			if !ok || option.better(previous) || !previous.better(option) && option.Binding < previous.Binding {
				choices[id] = option
			}
		}
	}
	var best RouteChoice
	var sum weightTotal
	for _, candidate := range choices {
		if best.Account == nil || candidate.better(best) {
			best = candidate
			sum = weightTotal{lo: candidate.weight}
			continue
		}
		if best.better(candidate) {
			continue
		}
		sum.add(candidate.weight)
		if draw := sum.draw(); draw.hi == 0 && draw.lo < candidate.weight {
			best = candidate
		}
	}
	if best.Account == nil {
		return best, ErrNoAvailableAccount
	}
	return best, nil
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
