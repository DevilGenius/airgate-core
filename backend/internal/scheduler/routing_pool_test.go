package scheduler

import (
	"context"
	"testing"

	"github.com/DevilGenius/airgate-core/ent"
)

func TestRoutingPoolUsesScopedPriorityAcrossDifferentPlatforms(t *testing.T) {
	sched := newSelectionTestScheduler(Normal)
	first, second := newSelectionTestAccount(1), newSelectionTestAccount(2)
	first.Platform = "one"
	first.Priority = 100
	second.Platform = "two"
	second.Priority = 25
	pools := []RoutingPool{{"model-one", []*ent.Account{first}, 0}, {"model-two", []*ent.Account{second}, 1}, {"other-path", []*ent.Account{second}, 2}}
	for _, test := range []struct {
		override *int
		want     int
	}{{nil, 1}, {new(int), 2}} {
		choice, err := sched.SelectRoutingPool(context.Background(), pools, func(id, base int) int {
			if id == 1 && test.override != nil {
				return *test.override
			}
			return base
		})
		if err != nil || choice.Account.ID != test.want || choice.Binding != test.want-1 || first.Priority != 100 {
			t.Fatalf("invalid cross-platform selection: %+v, %v", choice, err)
		}
	}
}

func TestRoutingPoolChecksDuplicatePathsOncePerExecutionModel(t *testing.T) {
	sched := newSelectionTestScheduler(Normal)
	account := newSelectionTestAccount(1)
	loadReads := 0
	sched.currentLoad = func(context.Context, int) int {
		loadReads++
		return 0
	}
	accounts := []*ent.Account{account}
	pools := []RoutingPool{{Model: "same", Accounts: accounts, Binding: 3}, {Model: "same", Accounts: accounts, Binding: 1}, {Model: "other", Accounts: accounts, Binding: 2}}
	choice, err := sched.SelectRoutingPool(context.Background(), pools, func(_, base int) int { return base })
	if err != nil || choice.Binding != 1 || loadReads != 2 {
		t.Fatalf("expected earliest eligible path and one batch per model: %+v, %v, reads %d", choice, err, loadReads)
	}
}
