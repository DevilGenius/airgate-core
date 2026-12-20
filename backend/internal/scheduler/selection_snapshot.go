package scheduler

import (
	"context"
	"time"

	"github.com/DevilGenius/airgate-core/internal/routegraph"

	"github.com/redis/go-redis/v9"

	"github.com/DevilGenius/airgate-core/ent"
)

type selectionSnapshot struct {
	err               error
	loads             map[int]int
	hasLoads          bool
	familyCooldown    map[int]bool
	hasFamilyCooldown bool
	windowCost        map[int]Schedulability
	hasWindowCost     bool
	rpm               map[int]Schedulability
	hasRPM            bool
	session           map[int]Schedulability
	hasSession        bool
}

type familyCooldownInCooldownBatchTracker interface {
	InCooldownBatch(ctx context.Context, accountIDs []int, family string) map[int]bool
}

type batchSchedulabilityTracker interface {
	GetSchedulabilityBatch(ctx context.Context, accounts []*ent.Account) map[int]Schedulability
}

func (s *Scheduler) newSelectionSnapshot(ctx context.Context, candidates []*routegraph.AccountNode, model string, now time.Time) *selectionSnapshot {
	runtimeCandidates := runtimeConstraintCandidates(candidates, now)
	snap := &selectionSnapshot{hasLoads: true}

	familyLoaded := false
	if s.currentLoad == nil && s.rdb != nil {
		familyLoaded = s.loadRedisSelectionSnapshot(ctx, runtimeCandidates, model, snap)
	} else {
		snap.loads = s.selectionCurrentLoads(ctx, runtimeCandidates)
	}
	if !familyLoaded {
		s.loadFamilyCooldownSnapshot(ctx, runtimeCandidates, model, snap)
	}

	return snap
}

func (s *Scheduler) loadRedisSelectionSnapshot(ctx context.Context, candidates []*routegraph.AccountNode, model string, snap *selectionSnapshot) bool {
	ids := accountIDsFromCandidates(candidates)
	_, familyLoaded := s.familyCooldown.(*FamilyCooldown)
	snap.hasFamilyCooldown = familyLoaded
	if len(ids) == 0 {
		return familyLoaded
	}
	var args []any
	var cooldownIDs []int
	if family := ModelFamily("", model); familyLoaded && family != "" {
		args = s.selectionKeys.args(ids, family)
		cooldownIDs = ids
	} else {
		// With no specific model the cooldown family depends on platform.
		args = loadArgs(ids)
		if familyLoaded {
			for _, acc := range candidates {
				if acc == nil || acc.ID <= 0 {
					continue
				}
				if family := ModelFamily(acc.Platform, model); family != "" {
					args = append(args, familyCooldownReasonKey(acc.ID, family))
					cooldownIDs = append(cooldownIDs, acc.ID)
				}
			}
		}
	}
	readCtx, cancel := context.WithTimeout(ctx, redisAdmissionTimeout)
	defer cancel()
	cmd := redis.NewSliceCmd(readCtx, args...)
	if err := s.rdb.Process(readCtx, cmd); err != nil || cmd.Err() != nil {
		snap.err = ErrSchedulingUnavailable
		return familyLoaded
	}
	for index, value := range cmd.Val() {
		if value == nil {
			continue
		}
		if index < len(ids) {
			if count, ok := redisIntValue(value); ok && count > 0 {
				if snap.loads == nil {
					snap.loads = make(map[int]int)
				}
				snap.loads[ids[index]] = count
			}
		} else if i := index - len(ids); i < len(cooldownIDs) {
			if snap.familyCooldown == nil {
				snap.familyCooldown = make(map[int]bool)
			}
			snap.familyCooldown[cooldownIDs[i]] = true
		}
	}
	return familyLoaded
}

func (s *Scheduler) loadFamilyCooldownSnapshot(ctx context.Context, candidates []*routegraph.AccountNode, model string, snap *selectionSnapshot) {
	if batch, ok := s.familyCooldown.(familyCooldownInCooldownBatchTracker); ok {
		snap.familyCooldown = make(map[int]bool)
		snap.hasFamilyCooldown = true
		idsByFamily := make(map[string][]int)
		for _, acc := range candidates {
			if acc == nil {
				continue
			}
			family := ModelFamily(acc.Platform, model)
			if family == "" {
				continue
			}
			idsByFamily[family] = append(idsByFamily[family], acc.ID)
		}
		for family, ids := range idsByFamily {
			hits := batch.InCooldownBatch(ctx, ids, family)
			for accountID, inCooldown := range hits {
				if inCooldown {
					snap.familyCooldown[accountID] = true
				}
			}
		}
	}
}

func (s *Scheduler) loadedSelectionSnapshot(ctx context.Context, candidates []*routegraph.AccountNode, model string, now time.Time) *selectionSnapshot {
	snapshot := s.newSelectionSnapshot(ctx, candidates, model, now)
	if snapshot.err != nil {
		return snapshot
	}
	// Built-in optional limits are disabled by default. Do not build three
	// batches for groups that do not configure any of them. Custom trackers
	// may have policy outside Extra and must still run.
	_, window := s.windowCost.(*WindowCostChecker)
	_, rpm := s.rpm.(*RPMCounter)
	_, session := s.session.(*SessionManager)
	if window && rpm && session && !hasOptionalLimits(candidates) {
		return snapshot
	}
	snapshot.loadSchedulability(ctx, s, s.deferredConstraintCandidates(ctx, candidates, model, now, snapshot))
	return snapshot
}

func hasOptionalLimits(accounts []*routegraph.AccountNode) bool {
	for _, a := range accounts {
		if a != nil && (a.Extra["max_rpm"] != nil || a.Extra["max_sessions"] != nil || a.Extra["max_window_cost"] != nil) {
			return true
		}
	}
	return false
}

func (snap *selectionSnapshot) loadSchedulability(ctx context.Context, s *Scheduler, candidates []*ent.Account) {
	if snap == nil {
		return
	}
	if batch, ok := s.windowCost.(batchSchedulabilityTracker); ok {
		snap.windowCost = batch.GetSchedulabilityBatch(ctx, candidates)
		snap.hasWindowCost = true
	}
	if batch, ok := s.rpm.(batchSchedulabilityTracker); ok {
		snap.rpm = batch.GetSchedulabilityBatch(ctx, candidates)
		snap.hasRPM = true
	}
	if batch, ok := s.session.(batchSchedulabilityTracker); ok {
		snap.session = batch.GetSchedulabilityBatch(ctx, candidates)
		snap.hasSession = true
	}
}

func (s *Scheduler) deferredConstraintCandidates(ctx context.Context, candidates []*routegraph.AccountNode, model string, now time.Time, snapshot *selectionSnapshot) []*ent.Account {
	if len(candidates) == 0 {
		return nil
	}
	out := make([]*ent.Account, 0, len(candidates))
	for _, acc := range candidates {
		if acc == nil {
			continue
		}
		if schedulabilityWithTransientAvoidance(acc.Account, now) == NotSchedulable {
			continue
		}
		if family := ModelFamily(acc.Platform, model); family != "" && s.familyCooldown != nil {
			inCooldown, fromSnapshot := snapshot.inFamilyCooldown(acc.ID)
			if !fromSnapshot {
				_, inCooldown = s.familyCooldown.Until(ctx, acc.ID, family)
			}
			if inCooldown {
				continue
			}
		}
		if s.concurrencySchedulability(ctx, acc.Account, snapshot) == NotSchedulable {
			continue
		}
		out = append(out, acc.Account)
	}
	return out
}

func runtimeConstraintCandidates(candidates []*routegraph.AccountNode, now time.Time) []*routegraph.AccountNode {
	if len(candidates) == 0 {
		return nil
	}
	for i, acc := range candidates {
		if acc == nil || hardAffinitySchedulabilityWithTransientAvoidance(acc.Account, now) == NotSchedulable {
			out := make([]*routegraph.AccountNode, i, len(candidates)-1)
			copy(out, candidates[:i])
			for _, other := range candidates[i+1:] {
				if other != nil && hardAffinitySchedulabilityWithTransientAvoidance(other.Account, now) != NotSchedulable {
					out = append(out, other)
				}
			}
			return out
		}
	}
	return candidates
}

func (s *Scheduler) selectionCurrentLoads(ctx context.Context, candidates []*routegraph.AccountNode) map[int]int {
	ids := accountIDsFromCandidates(candidates)
	result := make(map[int]int, len(ids))
	if len(ids) == 0 {
		return result
	}
	if s.currentLoad != nil {
		for _, id := range ids {
			result[id] = s.currentLoad(ctx, id)
		}
		return result
	}
	if s.rdb == nil {
		return result
	}
	return loadConcurrencyCounts(ctx, s.rdb, ids, true)
}

func accountIDsFromCandidates(candidates []*routegraph.AccountNode) []int {
	ids := make([]int, 0, len(candidates))
	ordered := true
	for _, acc := range candidates {
		if acc != nil && acc.ID > 0 {
			if len(ids) > 0 && ids[len(ids)-1] >= acc.ID {
				ordered = false
			}
			ids = append(ids, acc.ID)
		}
	}
	if ordered {
		return ids
	}
	return uniqueAccountIDs(ids)
}

func (snap *selectionSnapshot) currentLoad(s *Scheduler, ctx context.Context, accountID int) int {
	if snap != nil && snap.hasLoads {
		return snap.loads[accountID]
	}
	return s.getCurrentLoad(ctx, accountID)
}

func (snap *selectionSnapshot) inFamilyCooldown(accountID int) (bool, bool) {
	if snap == nil || !snap.hasFamilyCooldown {
		return false, false
	}
	return snap.familyCooldown[accountID], true
}

func (snap *selectionSnapshot) windowCostSchedulability(accountID int) (Schedulability, bool) {
	if snap == nil || !snap.hasWindowCost {
		return Normal, false
	}
	sched, ok := snap.windowCost[accountID]
	if !ok {
		return Normal, false
	}
	return sched, true
}

func (snap *selectionSnapshot) rpmSchedulability(accountID int) (Schedulability, bool) {
	if snap == nil || !snap.hasRPM {
		return Normal, false
	}
	sched, ok := snap.rpm[accountID]
	if !ok {
		return Normal, false
	}
	return sched, true
}

func (snap *selectionSnapshot) sessionSchedulability(accountID int) (Schedulability, bool) {
	if snap == nil || !snap.hasSession {
		return Normal, false
	}
	sched, ok := snap.session[accountID]
	if !ok {
		return Normal, false
	}
	return sched, true
}
