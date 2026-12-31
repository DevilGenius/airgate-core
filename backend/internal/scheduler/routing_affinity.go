package scheduler

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json/v2"
	"errors"
	"time"

	"github.com/redis/go-redis/v9"
)

// RouteTarget is an identity, not authorization. The resolver must intersect it
// with each live, authorized layer, including on retries. Never persist credentials,
// URLs, session IDs, response IDs or history in the routing cache.
type RouteTarget struct {
	AccountID int    `json:"account"`
	Endpoint  string `json:"endpoint"`
	Anchor    string `json:"anchor,omitempty"`
	HostGroup int64  `json:"host_group,omitzero"`
}

func digest(s string) string {
	sum := sha256.Sum256([]byte(s))
	return hex.EncodeToString(sum[:])
}

func NewRouteTarget(id int, platform, credential, wire, endpoint string) RouteTarget {
	return RouteTarget{AccountID: id, Endpoint: digest(platform + "\x00" + credential + "\x00" + wire + "\x00" + endpoint)}
}

// Native and bridged requests can share a session preference. Opaque state is
// namespaced by its issuing protocol and tied to the exact upstream identity.
type RoutingAffinity struct {
	sessionKey, anchorPrefix string
	target                   RouteTarget
	required, implicit       bool
	hostGroup                int64
	cacheMiss                bool
}

// ForHostGroup scopes the next successful delivery to its actual serving group.
// A required anchor is never allowed to move to another group.
func (a RoutingAffinity) ForHostGroup(id int64) RoutingAffinity {
	a.hostGroup = id
	return a
}
func (a RoutingAffinity) HostGroup() int64 { return a.target.HostGroup }

func (a RoutingAffinity) Preferred() int { return a.target.AccountID }
func (a RoutingAffinity) Required() bool { return a.required }
func (a RoutingAffinity) Allows(t RouteTarget) bool {
	return !a.required || (a.target.HostGroup == a.hostGroup && a.target.AccountID == t.AccountID && a.target.Endpoint == t.Endpoint)
}
func (a RoutingAffinity) ImplicitAnchor() string {
	if a.implicit {
		return a.target.Anchor
	}
	return ""
}

// ResolveHostContinuation looks up the automatic namespace first. For existing
// group-scoped anchors, read only authorized groups in one round trip. Never
// guess between multiple old session bindings, or fall back on Redis errors.
func (s *Scheduler) ResolveHostContinuation(ctx context.Context, scope, wire, session, previous string, implicit bool, groupScopes func() map[int64]string) (RoutingAffinity, error) {
	a, err := s.ResolveAffinity(ctx, scope, wire, session, previous, implicit)
	if err == nil {
		if !a.required || a.target.HostGroup <= 0 {
			return a, ErrContinuationAffinityMissing
		}
		return a.ForHostGroup(a.target.HostGroup), nil
	}
	if !errors.Is(err, ErrContinuationAffinityMissing) || !a.cacheMiss || groupScopes == nil {
		return a, err
	}
	groups := groupScopes()
	ids := make([]int64, 0, len(groups))
	keys := make([]string, 0, len(groups))
	for id, owner := range groups {
		if id <= 0 || owner == "" {
			continue
		}
		_, key := affinityKeys(owner, wire, session, previous, implicit)
		ids = append(ids, id)
		keys = append(keys, key)
	}
	if len(keys) == 0 {
		return a, err
	}
	lookup, cancel := context.WithTimeout(ctx, 500*time.Millisecond)
	defer cancel()
	values, lookupErr := s.rdb.MGet(lookup, keys...).Result()
	if lookupErr != nil {
		return a, ErrContinuationCapacityExceeded
	}
	var match RouteTarget
	for i, value := range values {
		raw, ok := value.(string)
		if !ok {
			continue
		}
		var target RouteTarget
		if json.Unmarshal([]byte(raw), &target) != nil || !target.validAnchor(previous) || target.HostGroup != 0 || match.AccountID != 0 {
			return a, ErrContinuationAffinityMissing
		}
		target.HostGroup = ids[i]
		match = target
	}
	if match.AccountID == 0 {
		return a, ErrContinuationAffinityMissing
	}
	a.target = match
	a.cacheMiss = false
	return a.ForHostGroup(match.HostGroup), nil
}

func (t RouteTarget) validAnchor(previous string) bool {
	return t.AccountID > 0 && t.Endpoint != "" && t.Anchor != "" && (previous == "" || t.Anchor == digest(previous))
}

func affinityKeys(scope, wire, session, previous string, implicit bool) (RoutingAffinity, string) {
	a := RoutingAffinity{required: previous != "" || implicit, implicit: implicit}
	if scope == "" || wire == "" {
		return a, ""
	}
	prefix := "ag:routing:affinity:" + digest(scope) + ":"
	a.anchorPrefix = prefix + "state:" + wire + ":"
	if session != "" {
		a.sessionKey = prefix + "session:" + digest(session)
	}
	if previous != "" {
		return a, a.anchorPrefix + digest(previous)
	}
	return a, a.sessionKey
}

// ResolveAffinity takes one request-local snapshot, never a new identity after
// a failed send. Use Redis directly: stale L1 session bindings across replicas
// are unsafe for implicit tool continuations.
func (s *Scheduler) ResolveAffinity(ctx context.Context, scope, wire, session, previous string, implicit bool) (RoutingAffinity, error) {
	a, key := affinityKeys(scope, wire, session, previous, implicit)
	if key != "" && s.rdb != nil {
		lookup, cancel := context.WithTimeout(ctx, 500*time.Millisecond)
		defer cancel()
		raw, err := s.rdb.Get(lookup, key).Bytes()
		a.cacheMiss = errors.Is(err, redis.Nil)
		if err != nil && !a.cacheMiss && a.required {
			return a, ErrContinuationCapacityExceeded
		}
		var target RouteTarget
		if err == nil && json.Unmarshal(raw, &target) == nil && target.AccountID > 0 && target.Endpoint != "" {
			a.target = target
		}
	}
	if a.required && !a.target.validAnchor(previous) {
		return a, ErrContinuationAffinityMissing
	}
	return a, nil
}

// BindAffinity is called only after the success document/terminal was delivered.
// Keep previous anchors independently so branching a conversation remains safe.
func (s *Scheduler) BindAffinity(ctx context.Context, a RoutingAffinity, target RouteTarget, responseID string) error {
	if s.rdb == nil || a.anchorPrefix == "" || target.AccountID <= 0 || a.sessionKey == "" && responseID == "" {
		return nil
	}
	if !a.Allows(target) {
		return ErrContinuationAffinityMissing
	}
	target.HostGroup = a.hostGroup
	target.Anchor = ""
	if responseID != "" {
		target.Anchor = digest(responseID)
	}
	raw, err := json.Marshal(target)
	if err != nil {
		return err
	}
	// A client may close immediately after the successful terminal flush.
	write, cancel := context.WithTimeout(context.WithoutCancel(ctx), 500*time.Millisecond)
	defer cancel()
	_, err = s.rdb.Pipelined(write, func(pipe redis.Pipeliner) error {
		if target.Anchor != "" {
			// A duplicate upstream ID must not redirect an existing branch.
			pipe.SetNX(write, a.anchorPrefix+target.Anchor, raw, responseAffinityTTL)
		}
		if a.sessionKey != "" {
			pipe.Set(write, a.sessionKey, raw, stickyTTL)
		}
		return nil
	})
	return err
}
