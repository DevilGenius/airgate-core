package scheduler

import (
	"context"
	"testing"

	"github.com/go-redis/redismock/v9"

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

func TestRoutingPoolReadsFreshLoadsAndCooldowns(t *testing.T) {
	rdb, mock := redismock.NewClientMock()
	t.Cleanup(func() { _ = rdb.Close() })
	s := NewScheduler(nil, rdb)
	a, b := newSelectionTestAccount(1), newSelectionTestAccount(2)
	a.MaxConcurrency = 1
	a.Priority = 100
	pools := []RoutingPool{{Model: "qwen", Accounts: []*ent.Account{a, b}, Binding: 7}}
	keys := []string{concurrencyCountKey(1), concurrencyCountKey(2), familyCooldownReasonKey(1, "qwen"), familyCooldownReasonKey(2, "qwen")}
	for _, tc := range []struct {
		values []any
		want   int
	}{
		{[]any{nil, nil, nil, nil}, 1},
		{[]any{"1", nil, nil, nil}, 2},
		{[]any{nil, nil, "rate limited", nil}, 2},
		{[]any{nil, nil, nil, nil}, 1},
	} {
		mock.ExpectMGet(keys...).SetVal(tc.values)
		got, err := s.SelectRoutingPool(t.Context(), pools, func(_, base int) int { return base })
		if err != nil || got.Account.ID != tc.want || got.Binding != 7 {
			t.Fatalf("choice %+v, want %d: %v", got, tc.want, err)
		}
	}
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatal(err)
	}
}

func TestSelectionKeysNeverReuseAnotherMembership(t *testing.T) {
	var cache selectionKeyCache
	for _, ids := range [][]int{{1, 2, 3}, {1, 2, 3}, {1, 4, 3}, {1, 2, 3}} {
		args := cache.args(ids, "model")
		if args[2] != concurrencyCountKey(ids[1]) || args[5] != familyCooldownReasonKey(ids[1], "model") {
			t.Fatal("wrong MGET keys", args)
		}
		args[2] = "changed by hook"
	}
}

func TestRoutingPoolPreservesFirstBindingAndAccountWhenMerging(t *testing.T) {
	s := newSelectionTestScheduler(Normal)
	first, other := newSelectionTestAccount(4), newSelectionTestAccount(4)
	other.SchedulingWeight = 0
	pools := []RoutingPool{{Model: "m", Accounts: []*ent.Account{other}, Binding: 2}, {Model: "m", Accounts: []*ent.Account{first}, Binding: 1}}
	got, err := s.SelectRoutingPool(t.Context(), pools, func(_, base int) int { return base })
	if err != nil || got.Account != first || got.Binding != 1 {
		t.Fatal(got, err)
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
