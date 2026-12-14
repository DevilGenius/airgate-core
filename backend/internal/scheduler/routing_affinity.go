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
}

func (a RoutingAffinity) Preferred() int { return a.target.AccountID }
func (a RoutingAffinity) Required() bool { return a.required }
func (a RoutingAffinity) Allows(t RouteTarget) bool {
	return !a.required || a.target.AccountID == t.AccountID && a.target.Endpoint == t.Endpoint
}
func (a RoutingAffinity) ImplicitAnchor() string {
	if a.implicit {
		return a.target.Anchor
	}
	return ""
}

// ResolveAffinity takes one request-local snapshot, never a new identity after
// a failed send. Use Redis directly: stale L1 session bindings across replicas
// are unsafe for implicit tool continuations.
func (s *Scheduler) ResolveAffinity(ctx context.Context, scope, wire, session, previous string, implicit bool) (RoutingAffinity, error) {
	a := RoutingAffinity{required: previous != "" || implicit, implicit: implicit}
	if scope == "" || wire == "" {
		if a.required {
			return a, ErrContinuationAffinityMissing
		}
		return a, nil
	}
	prefix := "ag:routing:affinity:" + digest(scope) + ":"
	a.anchorPrefix = prefix + "state:" + wire + ":"
	if session != "" {
		a.sessionKey = prefix + "session:" + digest(session)
	}
	key := a.sessionKey
	if previous != "" {
		key = a.anchorPrefix + digest(previous)
	}
	if key != "" && s.rdb != nil {
		lookup, cancel := context.WithTimeout(ctx, 500*time.Millisecond)
		defer cancel()
		raw, err := s.rdb.Get(lookup, key).Bytes()
		if err != nil && !errors.Is(err, redis.Nil) && a.required {
			return a, ErrContinuationCapacityExceeded
		}
		var target RouteTarget
		if err == nil && json.Unmarshal(raw, &target) == nil && target.AccountID > 0 && target.Endpoint != "" {
			a.target = target
		}
	}
	if a.required && (a.target.AccountID == 0 || a.implicit && a.target.Anchor == "" || previous != "" && a.target.Anchor != digest(previous)) {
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
