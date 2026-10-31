package attempt

import (
	"context"
	"errors"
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
	Discovery      *routingbundle.Discovery
	Executors      map[string]execution.Executor
	Scheduler      *scheduler.Scheduler
	GroupID        int
	UserID         int
	SessionID      string
	AdapterVersion string
	Interface      protocol.Interface
	Input          protocol.RawRequest
}

func (r *NativeResolver) Select(ctx context.Context, b routingbundle.Binding, excluded []string) (Selection, error) {
	if r.Discovery == nil || r.Scheduler == nil || r.GroupID <= 0 || r.AdapterVersion == "" {
		return Selection{}, errors.New("native resolver dependencies missing")
	}
	if err := r.Interface.Validate(); err != nil {
		return Selection{}, err
	}
	ch := b.Channel()
	scope, endpoints, err := r.Discovery.Interfaces(ch, b.Protocol)
	if err != nil {
		return Selection{}, err
	}
	signature, err := r.Discovery.BindingSignature(routingbundle.Target{}, ch, routingbundle.Model{}, b.Protocol)
	if err != nil || signature != b.ContractSignature() {
		return Selection{}, errors.New("execution discovery differs from captured binding")
	}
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
	scheme, err := r.Discovery.MeterScheme(endpoint.MeterScheme, endpoint.MeterVersion)
	if err != nil || b.ActualPrice == nil || !b.ActualPrice.Accepts(scheme) {
		return Selection{}, errors.New("executor metering definition differs from captured price")
	}
	executor := r.Executors[b.Platform]
	if executor == nil {
		return Selection{}, errors.New("captured executor unavailable")
	}
	accountType, err := r.Discovery.AccountType(b.Platform, scope.Template)
	if err != nil {
		return Selection{}, err
	}
	allowed, err := accountSet(scope.AccountIDs)
	if err != nil {
		return Selection{}, err
	}
	for _, id := range excluded {
		n, _ := strconv.Atoi(id)
		delete(allowed, n)
	}
	group := routegraph.Group(r.GroupID)
	pool := group.CredentialAccounts(b.Platform, accountType, b.UpstreamModel, allowed)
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
