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
	Accounts       *ent.Client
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
	if err := supportsNative(endpoint.Capabilities, *r.Requirements); err != nil {
		return Selection{}, fmt.Errorf("%w: %v", ErrNoCandidate, err)
	}
	executor := b.Executor()
	if executor == nil {
		return Selection{}, errors.New("captured executor unavailable")
	}
	excludedIDs, err := accountSet(excluded)
	if err != nil {
		return Selection{}, err
	}
	group := routegraph.Group(r.GroupID)
	pool := group.CredentialAccounts(b.Platform, profile.AccountType, b.UpstreamModel)
	eligible := pool[:0]
	for _, account := range pool {
		if !excludedIDs[account.ID] {
			eligible = append(eligible, account)
		}
	}
	pool = eligible
	selected, err := r.Scheduler.SelectAuthorizedAccounts(ctx, b.Platform, b.UpstreamModel, r.UserID, r.GroupID, r.SessionID, scheduler.AccountSelectionOptions{}, pool)
	if errors.Is(err, scheduler.ErrNoAvailableAccount) {
		return Selection{}, ErrNoCandidate
	}
	if err != nil {
		return Selection{}, err
	}
	if r.Accounts != nil {
		selected, err = r.Accounts.Account.Query().Where(entaccount.ID(selected.ID)).WithProxy().Only(ctx)
		if err != nil {
			return Selection{}, err
		}
		if selected.Platform != b.Platform || selected.Type != profile.AccountType {
			return Selection{}, ErrNoCandidate
		}
		if err := r.Scheduler.CheckAuthorizedAccount(ctx, selected, b.UpstreamModel, false); err != nil {
			return Selection{}, ErrNoCandidate
		}
	}
	proxyURL, err := executionProxy(selected)
	if err != nil {
		return Selection{}, err
	}
	return Selection{Executor: executor, AllowCommittedContinuation: endpoint.CommittedContinuation, Request: execution.Request{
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
	p := a.Edges.Proxy
	if p == nil {
		return "", nil
	}
	if p.Status != entproxy.StatusActive || p.Address == "" || p.Port < 1 || p.Port > 65535 {
		return "", errors.New("account proxy unavailable")
	}
	username := p.Username
	if p.Mode == entproxy.ModeGroup {
		if a.ProxySlot == nil {
			return "", errors.New("proxy group account has no slot")
		}
		username = appproxy.FormatSlot(*a.ProxySlot)
	}
	u := url.URL{Scheme: string(p.Protocol), Host: net.JoinHostPort(p.Address, strconv.Itoa(p.Port))}
	if username != "" {
		u.User = url.UserPassword(username, p.Password)
	}
	return u.String(), nil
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
		pool := routegraph.Group(groupID).CredentialAccounts(selected.Platform, selected.Type, req.Model)
		var a *ent.Account
		for _, candidate := range pool {
			if ids[candidate.ID] {
				a = candidate
				break
			}
		}
		if a == nil {
			return Limits{}, errors.New("account membership or model authorization revoked")
		}
		if sched == nil {
			return Limits{}, errors.New("scheduler unavailable")
		}
		if err := sched.CheckAuthorizedAccount(ctx, a, req.Model, req.Continuation != nil); err != nil {
			return Limits{}, err
		}
		return Limits{Concurrency: a.MaxConcurrency, RPM: scheduler.ExtraInt(a.Extra, "max_rpm")}, nil
	}
}
