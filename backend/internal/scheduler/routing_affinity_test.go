package scheduler

import (
	"context"
	"encoding/json/v2"
	"errors"
	"testing"

	"github.com/go-redis/redismock/v9"

	"github.com/DevilGenius/airgate-core/internal/routegraph"
)

func TestRoutePreferenceNeverBypassesEligibility(t *testing.T) {
	s := newSelectionTestScheduler(Normal)
	a, b := newSelectionTestAccount(1), newSelectionTestAccount(2)
	a.MaxConcurrency = 4
	pools := []RoutingPool{{Model: "m", Accounts: []*routegraph.AccountNode{a, b}}}
	for _, tc := range []struct{ load, priority, want int }{
		{3, 0, 1}, {4, 0, 2}, {1, -1, 2},
	} {
		a.Priority = tc.priority
		s.currentLoad = func(_ context.Context, id int) int {
			if id == 1 {
				return tc.load
			}
			return 0
		}
		choice, err := s.SelectRoutingPoolPreferred(t.Context(), pools, 1)
		if err != nil || choice.Account.ID != tc.want {
			t.Fatal(tc, choice, err)
		}
	}
}

func TestAutomaticHostContinuationAcrossGroups(t *testing.T) {
	rdb, mock := redismock.NewClientMock()
	t.Cleanup(func() { _ = rdb.Close() })
	s := NewScheduler(nil, rdb)
	ctx := t.Context()
	const owner, session, anchor = "auto-owner", "sid:chat", "resp-b"
	a, anchorKey := affinityKeys(owner, "responses", session, anchor, false)
	soft, _ := affinityKeys(owner, "responses", session, "", false)
	target := NewRouteTarget(42, "openai", "oauth", "responses", "api")
	stored := target
	stored.HostGroup = 19
	stored.Anchor = digest(anchor)
	raw, _ := json.Marshal(stored)
	mock.ExpectSetNX(anchorKey, raw, responseAffinityTTL).SetVal(true)
	mock.ExpectSet(a.sessionKey, raw, stickyTTL).SetVal("OK")
	if err := s.BindAffinity(ctx, soft.ForHostGroup(19), target, anchor); err != nil {
		t.Fatal(err)
	}
	for _, implicit := range []bool{false, true} {
		key, previous := anchorKey, anchor
		if implicit {
			key, previous = a.sessionKey, ""
		}
		mock.ExpectGet(key).SetVal(string(raw))
		pinned, err := s.ResolveHostContinuation(ctx, owner, "responses", session, previous, implicit)
		if err != nil || !pinned.Required() || pinned.HostGroup() != 19 || !pinned.Allows(target) || pinned.ForHostGroup(18).Allows(target) {
			t.Fatal(pinned, err)
		}
		mock.ExpectGet(key).RedisNil()
		if _, err := s.ResolveHostContinuation(ctx, owner, "responses", session, previous, implicit); !errors.Is(err, ErrContinuationAffinityMissing) {
			t.Fatal(err)
		}
	}
	stored.HostGroup = 0
	raw, _ = json.Marshal(stored)
	for _, invalid := range []string{string(raw), `{}`, `{"account":42,"host_group":19,"anchor":"abc"}`, `{"endpoint":"api","host_group":19,"anchor":"abc"}`} {
		mock.ExpectGet(a.sessionKey).SetVal(invalid)
		if _, err := s.ResolveHostContinuation(ctx, owner, "responses", session, "", true); !errors.Is(err, ErrContinuationAffinityMissing) {
			t.Fatalf("invalid binding %s: %v", invalid, err)
		}
	}
	mock.ExpectGet(anchorKey).SetErr(errors.New("offline"))
	if _, err := s.ResolveHostContinuation(ctx, owner, "responses", session, anchor, false); !errors.Is(err, ErrContinuationCapacityExceeded) {
		t.Fatal(err)
	}
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatal(err)
	}
}

func TestRoutingAffinityAcrossWiresAndOwners(t *testing.T) {
	rdb, mock := redismock.NewClientMock()
	t.Cleanup(func() { _ = rdb.Close() })
	s := NewScheduler(nil, rdb)
	ctx := t.Context()
	const scope, session, anchor = "owner-one", "sid:private", "resp_private"
	prefix := "ag:routing:affinity:" + digest(scope) + ":"
	sessionKey := prefix + "session:" + digest(session)
	anchorKey := prefix + "state:responses:" + digest(anchor)
	mock.ExpectGet(sessionKey).RedisNil()
	a, err := s.ResolveAffinity(ctx, scope, "responses", session, "", false)
	if err != nil || a.Required() || a.Preferred() != 0 {
		t.Fatal(a, err)
	}
	target := NewRouteTarget(42, "one", "oauth", "responses", "https://private.invalid")
	stored := target
	stored.Anchor = digest(anchor)
	raw, _ := json.Marshal(stored)
	mock.ExpectSetNX(anchorKey, raw, responseAffinityTTL).SetVal(true)
	mock.ExpectSet(sessionKey, raw, stickyTTL).SetVal("OK")
	if err := s.BindAffinity(ctx, a, target, anchor); err != nil {
		t.Fatal(err)
	}
	// A different ingress protocol can reuse the preference, not the opaque ID.
	mock.ExpectGet(sessionKey).SetVal(string(raw))
	soft, err := s.ResolveAffinity(ctx, scope, "messages", session, "", false)
	if err != nil || soft.Required() || soft.Preferred() != 42 || soft.ImplicitAnchor() != "" {
		t.Fatal(soft, err)
	}
	mock.ExpectGet(anchorKey).SetVal(string(raw))
	fixed, err := s.ResolveAffinity(ctx, scope, "responses", "sid:other", anchor, false)
	if err != nil || !fixed.Required() || !fixed.Allows(target) || fixed.ImplicitAnchor() != "" {
		t.Fatal(fixed, err)
	}
	for _, other := range []RouteTarget{
		NewRouteTarget(43, "one", "oauth", "responses", "https://private.invalid"),
		NewRouteTarget(42, "two", "oauth", "responses", "https://private.invalid"),
		NewRouteTarget(42, "one", "apikey", "responses", "https://private.invalid"),
		NewRouteTarget(42, "one", "oauth", "chat", "https://private.invalid"),
		NewRouteTarget(42, "one", "oauth", "responses", "https://other.invalid"),
	} {
		if fixed.Allows(other) {
			t.Fatal("opaque state escaped its target", other)
		}
	}
	mock.ExpectGet(sessionKey).SetVal(string(raw))
	implicit, err := s.ResolveAffinity(ctx, scope, "responses", session, "", true)
	if err != nil || !implicit.Required() || implicit.ImplicitAnchor() != digest(anchor) {
		t.Fatal(implicit, err)
	}
	for _, tc := range []struct{ owner, wire string }{{"owner-two", "responses"}, {scope, "chat"}} {
		mock.ExpectGet("ag:routing:affinity:" + digest(tc.owner) + ":state:" + tc.wire + ":" + digest(anchor)).RedisNil()
		if _, err := s.ResolveAffinity(ctx, tc.owner, tc.wire, session, anchor, false); !errors.Is(err, ErrContinuationAffinityMissing) {
			t.Fatal("fell back to session for unknown anchor", err)
		}
	}
	mock.ExpectGet(anchorKey).SetErr(errors.New("offline"))
	if _, err := s.ResolveAffinity(ctx, scope, "responses", session, anchor, false); !errors.Is(err, ErrContinuationCapacityExceeded) {
		t.Fatal(err)
	}
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatal(err)
	}
}
