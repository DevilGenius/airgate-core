package attempt

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"strconv"

	"github.com/DevilGenius/airgate-core/internal/routegraph"
	"github.com/DevilGenius/airgate-core/internal/routingbundle"
	"github.com/DevilGenius/airgate-core/internal/scheduler"
	"github.com/DevilGenius/airgate-sdk/execution"
	"github.com/DevilGenius/airgate-sdk/protocol"
)

// NativeResolver is request-scoped. It never converts protocols or reads model
// registries from plugins. Cross-protocol candidates require a bridge resolver.
type NativeResolver struct {
	// Exact process handles captured by the discovery used to compile the
	// active bundle. Never populate this with request-time platform lookups.
	Executors      map[string]execution.Executor
	Scheduler      *scheduler.Scheduler
	GroupID        int
	UserID         int
	SessionID      string
	AdapterVersion string
	Interface      protocol.Interface
	Input          protocol.RawRequest
	// Nil means ingress has not inspected the request, not "no requirements".
	Requirements *protocol.Requirements
}

func (r *NativeResolver) Select(ctx context.Context, b routingbundle.Binding, excluded []string) (Selection, error) {
	if r.Scheduler == nil || r.GroupID <= 0 || r.AdapterVersion == "" || r.Requirements == nil {
		return Selection{}, errors.New("native resolver dependencies missing")
	}
	if err := r.Interface.Validate(); err != nil {
		return Selection{}, err
	}
	profile := b.ExecutionProfile()
	endpoints := profile.Endpoints
	var endpoint *execution.Endpoint
	for i := range endpoints {
		if endpoints[i].Interface == r.Interface {
			endpoint = &endpoints[i]
			break
		}
	}
	if endpoint == nil {
		return Selection{}, ErrNoCandidate
	}
	if err := r.Requirements.Validate(); err != nil {
		return Selection{}, err
	}
	if err := endpoint.Capabilities.Supports(*r.Requirements); err != nil {
		return Selection{}, fmt.Errorf("%w: %v", ErrNoCandidate, err)
	}
	executor := r.Executors[b.Platform]
	if executor == nil {
		return Selection{}, errors.New("captured executor unavailable")
	}
	allowed, err := accountSet(profile.AccountIDs)
	if err != nil {
		return Selection{}, err
	}
	for _, id := range excluded {
		n, _ := strconv.Atoi(id)
		delete(allowed, n)
	}
	group := routegraph.Group(r.GroupID)
	pool := group.CredentialAccounts(b.Platform, profile.AccountType, b.UpstreamModel, allowed)
	selected, err := r.Scheduler.SelectAuthorizedAccounts(ctx, b.Platform, b.UpstreamModel, r.UserID, r.GroupID, r.SessionID, scheduler.AccountSelectionOptions{}, pool)
	if errors.Is(err, scheduler.ErrNoAvailableAccount) {
		return Selection{}, ErrNoCandidate
	}
	if err != nil {
		return Selection{}, err
	}
	return Selection{Executor: executor, AllowCommittedContinuation: endpoint.CommittedContinuation, Request: execution.Request{
		Interface: endpoint.Interface, AdapterVersion: r.AdapterVersion,
		Account: execution.Account{ID: strconv.Itoa(selected.ID), Platform: selected.Platform, Type: selected.Type, Credentials: maps.Clone(selected.Credentials)},
		Model:   b.UpstreamModel, Input: protocol.Input{Native: &protocol.RawRequest{Body: r.Input.Body}},
	}}, nil
}

func accountSet(ids []string) (map[int]bool, error) {
	set := make(map[int]bool, len(ids))
	for _, id := range ids {
		n, err := strconv.Atoi(id)
		if err != nil || n <= 0 || strconv.Itoa(n) != id || set[n] {
			return nil, errors.New("invalid or duplicate credential account id")
		}
		set[n] = true
	}
	return set, nil
}

// GroupLimits is injected into the request's admission controller. It checks
// current membership/revocation for every physical send, including repairs.
func GroupLimits(groupID int, sched *scheduler.Scheduler) LimitsLookup {
	return func(ctx context.Context, req execution.Request) (Limits, error) {
		selected := req.Account
		if err := ctx.Err(); err != nil {
			return Limits{}, err
		}
		ids, err := accountSet([]string{selected.ID})
		if err != nil {
			return Limits{}, err
		}
		pool := routegraph.Group(groupID).CredentialAccounts(selected.Platform, selected.Type, req.Model, ids)
		if len(pool) != 1 {
			return Limits{}, errors.New("account membership or model authorization revoked")
		}
		a := pool[0]
		if sched == nil {
			return Limits{}, errors.New("scheduler unavailable")
		}
		if err := sched.CheckAuthorizedAccount(ctx, a, req.Model, req.Continuation != nil); err != nil {
			return Limits{}, err
		}
		return Limits{Concurrency: a.MaxConcurrency, RPM: scheduler.ExtraInt(a.Extra, "max_rpm")}, nil
	}
}
