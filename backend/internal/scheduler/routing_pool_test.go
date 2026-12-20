package scheduler

import (
	"context"
	"errors"
	"testing"

	"github.com/go-redis/redismock/v9"

	"github.com/DevilGenius/airgate-core/internal/routegraph"
)

func TestRoutingPoolReportsOnlySaturatedBindings(t *testing.T) {
	s := newSelectionTestScheduler(Normal)
	b, c := newSelectionTestAccount(2), newSelectionTestAccount(3)
	b.Platform, c.Platform = "claude", "openai"
	b.MaxConcurrency, c.MaxConcurrency = 1, 1
	s.currentLoad = func(context.Context, int) int { return 1 }
	_, err := s.SelectRoutingPool(t.Context(), []RoutingPool{
		{Model: "other", Binding: 0},
		{Model: "shared", Accounts: []*routegraph.AccountNode{b}, Binding: 1},
		{Model: "shared", Accounts: []*routegraph.AccountNode{c}, Binding: 2},
	})
	var full *CapacityBlockedError
	if !errors.As(err, &full) || !errors.Is(err, ErrAccountCapacityExhausted) || len(full.Bindings) != 2 {
		t.Fatalf("blocked bindings: %+v, err=%v", full, err)
	}
	for _, i := range []int{1, 2} {
		if _, ok := full.Bindings[i]; !ok {
			t.Fatalf("missing binding %d: %v", i, full.Bindings)
		}
	}
}

func TestRoutingPoolUsesScopedPriorityAcrossDifferentPlatforms(t *testing.T) {
	sched := newSelectionTestScheduler(Normal)
	first, second := newSelectionTestAccount(1), newSelectionTestAccount(2)
	first.Platform = "one"
	first.Priority = 100
	second.Platform = "two"
	second.Priority = 25
	pools := []RoutingPool{{"model-one", []*routegraph.AccountNode{first}, 0}, {"model-two", []*routegraph.AccountNode{second}, 1}, {"other-path", []*routegraph.AccountNode{second}, 2}}
	for _, test := range []struct {
		override *int
		want     int
	}{{nil, 1}, {new(int), 2}} {
		scoped := *first
		if test.override != nil {
			scoped.Priority = *test.override
		}
		pools[0].Accounts[0] = &scoped
		choice, err := sched.SelectRoutingPool(context.Background(), pools)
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
	pools := []RoutingPool{{Model: "qwen", Accounts: []*routegraph.AccountNode{a, b}, Binding: 7}}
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
		got, err := s.SelectRoutingPool(t.Context(), pools)
		if err != nil || got.Account.ID != tc.want || got.Binding != 7 {
			t.Fatalf("choice %+v, want %d: %v", got, tc.want, err)
		}
	}
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatal(err)
	}
}

func TestRoutingPoolUsesRelativeLoadWithinPriority(t *testing.T) {
	s := newSelectionTestScheduler(Normal)
	a, b := newSelectionTestAccount(1), newSelectionTestAccount(2)
	a.MaxConcurrency, b.MaxConcurrency = 4, 10
	pools := []RoutingPool{{Model: "m", Accounts: []*routegraph.AccountNode{a, b}}}
	for _, tc := range []struct{ priorityA, loadA, loadB, want int }{
		{0, 2, 3, 2}, // 30% beats 50%, despite a larger absolute load.
		{0, 1, 3, 1},
		{1, 2, 0, 1}, // Priority outranks utilization.
		{1, 4, 0, 2}, // Saturated members cannot win.
		{1, 4, 10, 0},
	} {
		a.Priority = tc.priorityA
		s.currentLoad = func(_ context.Context, id int) int { return [3]int{0, tc.loadA, tc.loadB}[id] }
		got, err := s.SelectRoutingPool(t.Context(), pools)
		if tc.want == 0 && errors.Is(err, ErrNoAvailableAccount) {
			continue
		}
		if err != nil || got.Account == nil || got.Account.ID != tc.want {
			t.Fatalf("%+v: choice %+v, error %v", tc, got, err)
		}
	}
}

func TestRoutingPoolEqualMembersGetOneDrawRegardlessOfPathCount(t *testing.T) {
	s := newSelectionTestScheduler(Normal)
	a, b := newSelectionTestAccount(1), newSelectionTestAccount(2)
	pools := []RoutingPool{
		{Model: "first", Accounts: []*routegraph.AccountNode{a, b}},
		{Model: "second", Accounts: []*routegraph.AccountNode{a}, Binding: 1},
	}
	const draws = 2048
	first := 0
	for range draws {
		got, err := s.SelectRoutingPool(t.Context(), pools)
		if err != nil || got.Binding != 0 {
			t.Fatal(got, err)
		}
		if got.Account == a {
			first++
		}
	}
	if first < draws*4/10 || first > draws*6/10 {
		t.Fatalf("expected approximately equal shares, got %d of %d", first, draws)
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
	other.Priority = -1
	pools := []RoutingPool{{Model: "m", Accounts: []*routegraph.AccountNode{other}, Binding: 2}, {Model: "m", Accounts: []*routegraph.AccountNode{first}, Binding: 1}}
	got, err := s.SelectRoutingPool(t.Context(), pools)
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
	accounts := []*routegraph.AccountNode{account}
	pools := []RoutingPool{{Model: "same", Accounts: accounts, Binding: 3}, {Model: "same", Accounts: accounts, Binding: 1}, {Model: "other", Accounts: accounts, Binding: 2}}
	choice, err := sched.SelectRoutingPool(context.Background(), pools)
	if err != nil || choice.Binding != 1 || loadReads != 2 {
		t.Fatalf("expected earliest eligible path and one batch per model: %+v, %v, reads %d", choice, err, loadReads)
	}
}
