package scheduler

import (
	"context"

	"github.com/DevilGenius/airgate-core/internal/routegraph"
)

// No scheduling factors are stored on a credential. Capacity is a physical
// account limit, shared across every group to which the account belongs.
func utilization(member *routegraph.AccountNode, load int) float64 {
	capacity := member.MaxConcurrency
	if capacity <= 0 {
		capacity = DefaultAccountMaxConcurrency
	}
	return float64(max(load, 0)) / float64(capacity)
}

func (s *Scheduler) selectLeastBusy(ctx context.Context, candidates []*routegraph.AccountNode, snapshot *selectionSnapshot) *routegraph.AccountNode {
	var draw routeDraw
	for _, member := range candidates {
		if member == nil || member.Account == nil {
			continue
		}
		load := utilization(member, snapshot.currentLoad(s, ctx, member.ID))
		if load < 1 {
			draw.add(RouteChoice{Account: member, load: load})
		}
	}
	return draw.best.Account
}
