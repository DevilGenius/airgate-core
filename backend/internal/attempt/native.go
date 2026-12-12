package attempt

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"net"
	"net/url"
	"strconv"

	"github.com/DevilGenius/airgate-core/ent"
	entaccount "github.com/DevilGenius/airgate-core/ent/account"
	entproxy "github.com/DevilGenius/airgate-core/ent/proxy"
	"github.com/DevilGenius/airgate-core/internal/accountweight"
	appproxy "github.com/DevilGenius/airgate-core/internal/app/proxy"
	"github.com/DevilGenius/airgate-core/internal/bridge"
	"github.com/DevilGenius/airgate-core/internal/routegraph"
	"github.com/DevilGenius/airgate-core/internal/routingbundle"
	"github.com/DevilGenius/airgate-core/internal/scheduler"
	"github.com/DevilGenius/airgate-sdk/execution"
	"github.com/DevilGenius/airgate-sdk/protocol"
)

// UpstreamFacts deliberately excludes secrets and mutable account objects.
// A filter can narrow qualified candidates, never widen authorization.
type UpstreamFacts struct {
	GroupID, AccountID        int
	Platform, Target, Model   string
	CognitionTested, Degraded bool
	SuccessRate               float64
	Samples                   uint64
}

// A provider can reject a parameter for its entire endpoint rather than for
// one credential. Only an unambiguously unexecuted request can be rerouted.
func UnsupportedParameter(result execution.Result) bool {
	return result.Status == execution.Failed && result.Failure != nil &&
		result.Failure.Class == execution.Unsupported && result.Failure.Scope == execution.ScopeEndpointParameter &&
		(result.Evidence == execution.NotSent || result.Evidence == execution.Rejected)
}

type endpointScope struct {
	platform, accountType, url string
	iface                      protocol.Interface
}

type preparedInput struct {
	options bridge.Conversion
	raw     bridge.Prepared
	err     error
}

// NativeResolver is request-scoped. Plugins always receive their own wire format.
type NativeResolver struct {
	Filter          func(UpstreamFacts) bool
	Upstream        protocol.ID
	ToolNames       bridge.ToolNames
	SelectionID     uint64
	BridgeError     error
	prepared        map[protocol.ID]preparedInput
	unsupported     map[endpointScope]bool
	Snapshot        *routingbundle.Snapshot
	selectedBinding routingbundle.Binding
	selectedRule    execution.BaseURLRule
	selectedPool    bool
	Scheduler       *scheduler.Scheduler
	GroupID         int
	AdapterVersion  string
	Interface       protocol.Interface
	Input           protocol.RawRequest
	InputEffort     string
	// Nil means ingress has not inspected the request, not "no requirements".
	Requirements *protocol.Requirements
}

func (r *NativeResolver) allows(b *routingbundle.Binding, a *ent.Account) bool {
	if (b.RequireVerified || b.RequireCognitionPassed) && !b.AllowsCredential(a.Extra) {
		return false
	}
	if b.MinSuccessRate == 0 && r.Filter == nil {
		return true
	}
	rate, samples := r.Scheduler.CurrentRate(a.ID, b.UpstreamModel)
	// Cold accounts must be able to acquire a sample. Ignore invalid requests.
	if samples >= scheduler.MinRateSamples && rate < b.MinSuccessRate {
		return false
	}
	if r.Filter == nil {
		return true
	}
	degraded, tested := a.Extra["cognition_degraded"].(bool)
	return r.Filter(UpstreamFacts{GroupID: r.GroupID, AccountID: a.ID, Platform: b.Platform, Target: b.TargetKey, Model: b.UpstreamModel, CognitionTested: tested, Degraded: degraded, SuccessRate: rate, Samples: samples})
}

func (r *NativeResolver) EligibleAccounts(group *routegraph.GroupNode, b routingbundle.Binding) ([]*ent.Account, execution.Endpoint) {
	return r.eligibleAccounts(group, &b, nil)
}

func (r *NativeResolver) eligibleAccounts(group *routegraph.GroupNode, b *routingbundle.Binding, excluded map[int]bool) ([]*ent.Account, execution.Endpoint) {
	endpoint, ok := b.EndpointFor(r.Interface, *r.Requirements)
	if !ok {
		// Preserve the distinction between an unsupported parameter and an
		// empty credential pool. Routing limits apply to all providers alike.
		if len(r.Requirements.Features) != 0 {
			withoutFeatures := *r.Requirements
			withoutFeatures.Features = nil
			if _, supported := b.EndpointFor(r.Interface, withoutFeatures); supported {
				r.BridgeError = protocol.ErrUnsupportedSemantics
			}
		}
		if r.Requirements.MaxOutputTokens != nil {
			withoutLimit := *r.Requirements
			withoutLimit.MaxOutputTokens = nil
			if _, supported := b.EndpointFor(r.Interface, withoutLimit); supported {
				r.BridgeError = errors.New("requested output token limit exceeds the configured model or endpoint limit")
			}
		}
		return nil, execution.Endpoint{}
	}
	accounts := group.CredentialAccounts(b.Platform, b.AccountType(), b.UpstreamModel)
	// The snapshot owns accounts. Copy only on the first request-local rejection.
	var kept []*ent.Account
	for i, account := range accounts {
		if account.State == entaccount.StateDisabled || account.SchedulingWeight <= 0 || !accountweight.Valid(account.SchedulingWeight) || !usableProxy(account) ||
			(excluded != nil && excluded[account.ID]) ||
			(r.unsupported != nil && r.unsupported[endpointScope{b.Platform, b.AccountType(), endpoint.BaseURLRule.Key(account.Credentials["base_url"]), endpoint.Interface}]) ||
			!r.allows(b, account) {
			if kept == nil {
				kept = make([]*ent.Account, i, len(accounts)-1)
				copy(kept, accounts[:i])
			}
			continue
		}
		if kept != nil {
			kept = append(kept, account)
		}
	}
	if kept == nil {
		return accounts, endpoint
	}
	return kept, endpoint
}

func (r *NativeResolver) inputFor(endpoint execution.Endpoint, effort string) preparedInput {
	id := endpoint.Protocol
	opts := bridge.ConversionFor(id, endpoint.Capabilities, *r.Requirements)
	if effort != r.InputEffort {
		opts.Effort = effort
	}
	if r.Interface.Protocol == id && opts.Effort == "" {
		return preparedInput{raw: bridge.Prepared{RawRequest: r.Input}}
	}
	// Bound retained bodies to one per protocol. A retry on another line
	// must derive its own options from the original request, never a prior cap.
	if p, ok := r.prepared[id]; ok && p.options == opts {
		return p
	}
	if r.prepared == nil {
		r.prepared = make(map[protocol.ID]preparedInput)
	}
	raw, err := bridge.Convert(r.Interface.Protocol, id, r.Input, opts)
	p := preparedInput{options: opts, raw: raw, err: err}
	r.prepared[id] = p
	return p
}

// Observe keeps endpoint incompatibilities local to this request. All other
// valid upstream observations go to the scheduler before the next selection.
func (r *NativeResolver) Observe(ctx context.Context, req execution.Request, result execution.Result) {
	if UnsupportedParameter(result) {
		if r.unsupported == nil {
			r.unsupported = make(map[endpointScope]bool)
		}
		r.unsupported[endpointScope{req.Account.Platform, req.Account.Type, r.selectedRule.Key(req.Account.Credentials["base_url"]), req.Interface}] = true
		return
	}
	id, err := strconv.Atoi(req.Account.ID)
	if err == nil {
		r.Scheduler.ObserveExecution(ctx, id, req.Account.Platform, req.Model, r.selectedPool, result)
	}
}

func (r *NativeResolver) Select(ctx context.Context, bindings []routingbundle.Binding, excluded []string) (Selection, error) {
	if r.Scheduler == nil || r.GroupID <= 0 || r.AdapterVersion == "" || r.Requirements == nil || r.Snapshot == nil {
		return Selection{}, errors.New("native resolver dependencies missing")
	}
	if err := r.Interface.Validate(); err != nil {
		return Selection{}, err
	}
	if err := r.Requirements.Validate(); err != nil {
		return Selection{}, err
	}
	excludedIDs, err := accountSet(excluded)
	if err != nil {
		return Selection{}, err
	}
	group := routegraph.Group(r.GroupID)
	var inlinePools [2]scheduler.RoutingPool
	var inlineEndpoints [2]execution.Endpoint
	pools := inlinePools[:0]
	endpoints := inlineEndpoints[:]
	if len(bindings) > len(inlineEndpoints) {
		endpoints = make([]execution.Endpoint, len(bindings))
		pools = make([]scheduler.RoutingPool, 0, len(bindings))
	}
	for index := range bindings {
		binding := &bindings[index]
		accounts, endpoint := r.eligibleAccounts(group, binding, excludedIDs)
		endpoints[index] = endpoint
		if len(accounts) > 0 {
			pools = append(pools, scheduler.RoutingPool{Binding: index, Model: binding.UpstreamModel, Accounts: accounts})
		}
	}
	var choice scheduler.RouteChoice
	var input protocol.RawRequest
	for {
		choice, err = r.Scheduler.SelectRoutingPool(ctx, pools, r.Snapshot.EffectivePriority)
		if errors.Is(err, scheduler.ErrNoAvailableAccount) {
			return Selection{}, ErrNoCandidate
		}
		if err != nil {
			return Selection{}, err
		}
		id := endpoints[choice.Binding].Protocol
		prepared := r.inputFor(endpoints[choice.Binding], bindings[choice.Binding].Effort)
		if prepared.err == nil {
			input = prepared.raw.RawRequest
			r.Upstream = id
			r.ToolNames = prepared.raw.Names
			r.SelectionID++
			break
		}
		// Reject only this wire format. Another pool or fallback layer may
		// preserve the request. No admission or physical attempt was made.
		r.BridgeError = prepared.err
		kept := pools[:0]
		for _, p := range pools {
			if endpoints[p.Binding].Protocol != id || bindings[p.Binding].Effort != bindings[choice.Binding].Effort {
				kept = append(kept, p)
			}
		}
		pools = kept
	}
	selected := choice.Account
	b := bindings[choice.Binding]
	endpoint := endpoints[choice.Binding]
	executor := b.Executor()
	if executor == nil {
		return Selection{}, errors.New("captured executor unavailable")
	}
	r.selectedBinding = b
	r.selectedRule = endpoint.BaseURLRule
	r.selectedPool = selected.UpstreamIsPool
	proxyURL, err := executionProxy(selected)
	if err != nil {
		return Selection{}, err
	}
	return Selection{BindingIndex: choice.Binding, Executor: executor, AllowCommittedContinuation: endpoint.CommittedContinuation, Request: execution.Request{
		Interface: endpoint.Interface, AdapterVersion: r.AdapterVersion,
		Account: execution.Account{ID: strconv.Itoa(selected.ID), Platform: selected.Platform, Type: selected.Type, Credentials: maps.Clone(selected.Credentials), ProxyURL: proxyURL},
		Model:   b.UpstreamModel, Input: protocol.Input{Native: &protocol.RawRequest{Body: input.Body, Headers: maps.Clone(input.Headers)}},
	}}, nil
}

func executionProxy(a *ent.Account) (string, error) {
	if !usableProxy(a) {
		return "", errors.New("account proxy unavailable")
	}
	p := a.Edges.Proxy
	if p == nil {
		return "", nil
	}
	username := p.Username
	if p.Mode == entproxy.ModeGroup {
		username = appproxy.FormatSlot(*a.ProxySlot)
	}
	u := url.URL{Scheme: string(p.Protocol), Host: net.JoinHostPort(p.Address, strconv.Itoa(p.Port))}
	if username != "" {
		u.User = url.UserPassword(username, p.Password)
	}
	return u.String(), nil
}

func usableProxy(account *ent.Account) bool {
	proxy := account.Edges.Proxy
	return proxy == nil || proxy.Status == entproxy.StatusActive && proxy.Address != "" && proxy.Port >= 1 && proxy.Port <= 65535 &&
		(proxy.Mode != entproxy.ModeGroup || account.ProxySlot != nil)
}

func accountSet(ids []string) (map[int]bool, error) {
	if len(ids) == 0 {
		return nil, nil
	}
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

// Limits is injected into the request's admission controller. It checks
// current membership/revocation for every physical send, including repairs.
func (r *NativeResolver) Limits(ctx context.Context, req execution.Request) (Limits, error) {
	if err := ctx.Err(); err != nil {
		return Limits{}, err
	}
	selected := req.Account
	id, err := strconv.Atoi(selected.ID)
	if err != nil || id <= 0 || strconv.Itoa(id) != selected.ID {
		return Limits{}, errors.New("invalid credential account id")
	}
	account := routegraph.Group(r.GroupID).CredentialAccount(id, selected.Platform, selected.Type, req.Model)
	if account == nil {
		return Limits{}, fmt.Errorf("%w: account membership or model authorization revoked", ErrNoCandidate)
	}
	if !maps.Equal(account.Credentials, selected.Credentials) {
		return Limits{}, fmt.Errorf("%w: credential changed before admission", ErrNoCandidate)
	}
	proxy, err := executionProxy(account)
	if err != nil || proxy != selected.ProxyURL {
		return Limits{}, fmt.Errorf("%w: credential proxy changed before admission", ErrNoCandidate)
	}
	if !r.allows(&r.selectedBinding, account) {
		return Limits{}, fmt.Errorf("%w: credential verification revoked", ErrNoCandidate)
	}
	if err := r.Scheduler.CheckAuthorizedAccount(ctx, account, req.Model, req.Continuation != nil); err != nil {
		if errors.Is(err, scheduler.ErrNoAvailableAccount) {
			return Limits{}, ErrNoCandidate
		}
		return Limits{}, err
	}
	return Limits{Concurrency: account.MaxConcurrency, RPM: scheduler.ExtraInt(account.Extra, "max_rpm")}, nil
}
