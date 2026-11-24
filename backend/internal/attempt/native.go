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
	"github.com/DevilGenius/airgate-core/internal/routegraph"
	"github.com/DevilGenius/airgate-core/internal/routingbundle"
	"github.com/DevilGenius/airgate-core/internal/scheduler"
	"github.com/DevilGenius/airgate-sdk/execution"
	"github.com/DevilGenius/airgate-sdk/protocol"
)

// NativeResolver is request-scoped. It never converts protocols or reads model
// registries from plugins. Cross-protocol candidates require a bridge resolver.
type NativeResolver struct {
	Snapshot        *routingbundle.Snapshot
	selectedBinding routingbundle.Binding
	Scheduler       *scheduler.Scheduler
	GroupID         int
	AdapterVersion  string
	Interface       protocol.Interface
	Input           protocol.RawRequest
	// Nil means ingress has not inspected the request, not "no requirements".
	Requirements *protocol.Requirements
}

func EligibleAccounts(group *routegraph.GroupNode, b routingbundle.Binding, iface protocol.Interface, requirements protocol.Requirements) ([]*ent.Account, *execution.Endpoint) {
	profile := b.ExecutionProfile()
	for _, endpoint := range profile.Endpoints {
		if endpoint.Interface != iface || supportsNative(endpoint.Capabilities, requirements) != nil {
			continue
		}
		accounts := group.CredentialAccounts(b.Platform, profile.AccountType, b.UpstreamModel)
		kept := accounts[:0]
		for _, account := range accounts {
			if account.State != entaccount.StateDisabled && account.SchedulingWeight > 0 && accountweight.Valid(account.SchedulingWeight) &&
				usableProxy(account) && b.AllowsCredential(account.Extra) {
				kept = append(kept, account)
			}
		}
		return kept, &endpoint
	}
	return nil, nil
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
	var pools []scheduler.RoutingPool
	endpoints := make([]*execution.Endpoint, len(bindings))
	for index, binding := range bindings {
		accounts, endpoint := EligibleAccounts(group, binding, r.Interface, *r.Requirements)
		endpoints[index] = endpoint
		kept := accounts[:0]
		for _, account := range accounts {
			if !excludedIDs[account.ID] {
				kept = append(kept, account)
			}
		}
		if len(kept) > 0 {
			pools = append(pools, scheduler.RoutingPool{Binding: index, Model: binding.UpstreamModel, Accounts: kept})
		}
	}
	choice, err := r.Scheduler.SelectRoutingPool(ctx, pools, r.Snapshot.EffectivePriority)
	if errors.Is(err, scheduler.ErrNoAvailableAccount) {
		return Selection{}, ErrNoCandidate
	}
	if err != nil {
		return Selection{}, err
	}
	selected := choice.Account
	b := bindings[choice.Binding]
	profile := b.ExecutionProfile()
	endpoint := endpoints[choice.Binding]
	executor := b.Executor()
	if executor == nil {
		return Selection{}, errors.New("captured executor unavailable")
	}
	r.selectedBinding = b
	proxyURL, err := executionProxy(selected)
	if err != nil {
		return Selection{}, err
	}
	return Selection{BindingIndex: choice.Binding, Executor: executor, AllowCommittedContinuation: endpoint.CommittedContinuation, Request: execution.Request{
		Interface: endpoint.Interface, AdapterVersion: r.AdapterVersion,
		Endpoint: profile.Endpoint,
		Account:  execution.Account{ID: strconv.Itoa(selected.ID), Platform: selected.Platform, Type: selected.Type, Credentials: maps.Clone(selected.Credentials), ProxyURL: proxyURL},
		Model:    b.UpstreamModel, Input: protocol.Input{Native: &protocol.RawRequest{Body: r.Input.Body, Headers: maps.Clone(r.Input.Headers)}},
	}}, nil
}

// Native requests retain provider tokenization. Unknown token counts are not
// fabricated bounds: check known limits and let the upstream enforce context.
func supportsNative(c protocol.Capabilities, r protocol.Requirements) error {
	if err := r.Validate(); err != nil {
		return err
	}
	if r.MaxOutputTokens != nil && c.MaxOutputTokens > 0 && *r.MaxOutputTokens > c.MaxOutputTokens {
		return errors.New("output token limit exceeded")
	}
	if c.ContextWindow > 0 && r.InputTokens != nil {
		if *r.InputTokens > c.ContextWindow || (r.MaxOutputTokens != nil && *r.MaxOutputTokens > c.ContextWindow-*r.InputTokens) {
			return errors.New("context token limit exceeded")
		}
	}
	c.ContextWindow, c.MaxOutputTokens = 0, 0
	return c.Supports(r)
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
	if !r.selectedBinding.AllowsCredential(account.Extra) {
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
