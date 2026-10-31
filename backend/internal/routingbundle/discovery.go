package routingbundle

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"strconv"

	"github.com/DevilGenius/airgate-sdk/execution"
	"github.com/DevilGenius/airgate-sdk/metering"
	"github.com/DevilGenius/airgate-sdk/protocol"
)

// CredentialScope is published configuration, never credentials. An explicit
// template fixes the account type and upstream interface implementation.
// Empty account sets deny access rather than expanding to every platform account.
type CredentialScope struct {
	Template   string   `json:"template"`
	AccountIDs []string `json:"account_ids"`
}

type AccountIdentity struct {
	ID, Platform, Type string
}

type discoveredPlatform struct {
	templates map[string]execution.Template
	schemes   map[string]metering.Scheme
}

// Discovery is immutable and created from a single control-plane handshake
// round. No request-time RPC or mutable plugin catalog is used by Compile.
type Discovery struct {
	platforms map[string]discoveredPlatform
	schemes   map[string]metering.Scheme
	accounts  map[string]AccountIdentity
}

func (d *Discovery) AccountType(platform, template string) (string, error) {
	p, ok := d.platforms[platform]
	if !ok {
		return "", fmt.Errorf("platform %s executor unavailable", platform)
	}
	t, ok := p.templates[template]
	if !ok {
		return "", fmt.Errorf("unknown execution template %s", template)
	}
	return t.AccountType, nil
}

func schemeKey(id string, version int) string { return fmt.Sprintf("%s/%d", id, version) }

func NewDiscovery(descriptions map[string]execution.Description, accounts []AccountIdentity) (*Discovery, error) {
	d := &Discovery{platforms: map[string]discoveredPlatform{}, schemes: map[string]metering.Scheme{}, accounts: map[string]AccountIdentity{}}
	for _, a := range accounts {
		id, err := strconv.Atoi(a.ID)
		if err != nil || id <= 0 || strconv.Itoa(id) != a.ID || a.Platform == "" || a.Type == "" || d.accounts[a.ID].ID != "" {
			return nil, errors.New("invalid or duplicate discovery account")
		}
		d.accounts[a.ID] = a
	}
	for platform, description := range descriptions {
		if platform == "" {
			return nil, errors.New("empty discovery platform")
		}
		if err := description.Validate(); err != nil {
			return nil, fmt.Errorf("platform %s: %w", platform, err)
		}
		data, err := json.Marshal(description)
		if err != nil {
			return nil, err
		}
		var frozen execution.Description
		if err := json.Unmarshal(data, &frozen); err != nil {
			return nil, err
		}
		p := discoveredPlatform{templates: map[string]execution.Template{}, schemes: map[string]metering.Scheme{}}
		for _, s := range frozen.MeterSchemes {
			s = canonicalScheme(s)
			key := schemeKey(s.ID, s.Version)
			if previous, ok := d.schemes[key]; ok {
				a, _, _ := digest(previous)
				b, _, _ := digest(s)
				if a != b {
					return nil, fmt.Errorf("platform %s: conflicting metering definition %s", platform, key)
				}
			}
			p.schemes[key], d.schemes[key] = s, s
		}
		for _, t := range frozen.Templates {
			p.templates[t.ID] = t
		}
		d.platforms[platform] = p
	}
	return d, nil
}

func canonicalScheme(s metering.Scheme) metering.Scheme {
	sort.Strings(s.Dimensions)
	sort.Strings(s.Observations)
	for _, a := range s.Attributes {
		sort.Strings(a.Values)
	}
	if s.CacheTTL != nil {
		sort.Slice(s.CacheTTL.Values, func(i, j int) bool { return s.CacheTTL.Values[i] < s.CacheTTL.Values[j] })
	}
	return s
}

func (d *Discovery) MeterScheme(id string, version int) (metering.Scheme, error) {
	s, ok := d.schemes[schemeKey(id, version)]
	if !ok {
		return metering.Scheme{}, fmt.Errorf("unimplemented metering scheme %s/%d", id, version)
	}
	data, err := json.Marshal(s)
	if err != nil {
		return metering.Scheme{}, err
	}
	var result metering.Scheme
	err = json.Unmarshal(data, &result)
	return result, err
}

// Interfaces intersects channel restrictions with actually implemented tuples.
// Auto does not mean every protocol string or a Cartesian product of transports.
func (d *Discovery) Interfaces(channel Channel, selected protocol.ID) (CredentialScope, []execution.Endpoint, error) {
	var scope CredentialScope
	if err := decodeStrict(channel.AccountSelector, &scope); err != nil {
		return scope, nil, fmt.Errorf("channel %s selector: %w", channel.Key, err)
	}
	if scope.Template == "" || len(scope.AccountIDs) == 0 {
		return scope, nil, fmt.Errorf("channel %s requires template and explicit account_ids", channel.Key)
	}
	p, ok := d.platforms[channel.Platform]
	if !ok {
		return scope, nil, fmt.Errorf("platform %s executor unavailable", channel.Platform)
	}
	t, ok := p.templates[scope.Template]
	if !ok {
		return scope, nil, fmt.Errorf("unknown execution template %s", scope.Template)
	}
	seen := map[string]bool{}
	for _, id := range scope.AccountIDs {
		a, ok := d.accounts[id]
		if !ok || seen[id] || a.Platform != channel.Platform || a.Type != t.AccountType {
			return scope, nil, fmt.Errorf("channel %s: invalid account %s for template %s", channel.Key, id, scope.Template)
		}
		seen[id] = true
	}
	if selected == "" {
		selected = "auto"
	}
	var endpoints []execution.Endpoint
	for _, e := range t.Interfaces {
		e.Capabilities.Features = append([]string(nil), e.Capabilities.Features...)
		sort.Strings(e.Capabilities.Features)
		if selected != "auto" && e.Protocol != selected {
			continue
		}
		allowed := channel.AllowedProtocols == nil
		for _, id := range channel.AllowedProtocols {
			allowed = allowed || id == e.Protocol
		}
		if allowed {
			endpoints = append(endpoints, e)
		}
	}
	if len(endpoints) == 0 {
		return scope, nil, fmt.Errorf("channel %s has no implemented permitted interface", channel.Key)
	}
	sort.Strings(scope.AccountIDs)
	sort.Slice(endpoints, func(i, j int) bool {
		a, b := endpoints[i], endpoints[j]
		if a.Protocol != b.Protocol {
			return a.Protocol < b.Protocol
		}
		if a.Operation != b.Operation {
			return a.Operation < b.Operation
		}
		return a.Transport < b.Transport
	})
	return scope, endpoints, nil
}

func (d *Discovery) ValidateBinding(_ Target, ch Channel, m Model, selected protocol.ID) (metering.Scheme, error) {
	_, endpoints, err := d.ModelInterfaces(ch, m, selected)
	if err != nil {
		return metering.Scheme{}, err
	}
	// Until a field has an executable schema, reject it instead of publishing a
	// configuration that silently ignores endpoint or capability requirements.
	for name, raw := range map[string]json.RawMessage{"endpoint_config": ch.EndpointConfig} {
		if len(raw) > 0 {
			var object map[string]json.RawMessage
			if err := json.Unmarshal(raw, &object); err != nil || object == nil || len(object) != 0 {
				return metering.Scheme{}, fmt.Errorf("%s requires an implemented execution schema", name)
			}
		}
	}
	if (m.ContextWindow != nil && *m.ContextWindow <= 0) || (m.MaxOutputTokens != nil && *m.MaxOutputTokens <= 0) {
		return metering.Scheme{}, errors.New("model limits must be positive")
	}
	first := endpoints[0]
	for _, e := range endpoints[1:] {
		if e.MeterScheme != first.MeterScheme || e.MeterVersion != first.MeterVersion {
			return metering.Scheme{}, errors.New("target interfaces have different metering schemes; register separate targets")
		}
	}
	return d.MeterScheme(first.MeterScheme, first.MeterVersion)
}

func (d *Discovery) ResolveExecution(_ Target, ch Channel, m Model, selected protocol.ID) (ExecutionProfile, error) {
	scope, endpoints, err := d.ModelInterfaces(ch, m, selected)
	if err != nil {
		return ExecutionProfile{}, err
	}
	accountType := d.platforms[ch.Platform].templates[scope.Template].AccountType
	signature, _, err := digest(struct {
		Scope       CredentialScope      `json:"scope"`
		AccountType string               `json:"account_type"`
		Interfaces  []execution.Endpoint `json:"interfaces"`
	}{scope, accountType, endpoints})
	return ExecutionProfile{Signature: signature, AccountType: accountType, AccountIDs: scope.AccountIDs, Endpoints: endpoints}, err
}

// ModelInterfaces applies fixed model limits and channel restrictions on the
// control plane. Unsupported feature combinations remove a candidate; they
// never manufacture capabilities absent from the implementation template.
func (d *Discovery) ModelInterfaces(ch Channel, m Model, selected protocol.ID) (CredentialScope, []execution.Endpoint, error) {
	scope, endpoints, err := d.Interfaces(ch, selected)
	if err != nil {
		return scope, nil, err
	}
	var model, override protocol.Capabilities
	for _, entry := range []struct {
		raw json.RawMessage
		dst *protocol.Capabilities
	}{{m.Capabilities, &model}, {ch.CapabilityOverrides, &override}} {
		if len(entry.raw) == 0 {
			continue
		}
		if bytes.Equal(bytes.TrimSpace(entry.raw), []byte("null")) {
			return scope, nil, errors.New("capabilities must be an object")
		}
		if err := decodeStrict(entry.raw, entry.dst); err != nil {
			return scope, nil, err
		}
		if err := entry.dst.Validate(); err != nil {
			return scope, nil, err
		}
	}
	// Model limits have dedicated columns; do not introduce competing sources.
	if model.ContextWindow != 0 || model.MaxOutputTokens != 0 {
		return scope, nil, errors.New("model limits belong in context_window/max_output_tokens columns")
	}
	if m.ContextWindow != nil {
		model.ContextWindow = *m.ContextWindow
	}
	if m.MaxOutputTokens != nil {
		model.MaxOutputTokens = *m.MaxOutputTokens
	}
	if (m.ContextWindow != nil && *m.ContextWindow <= 0) || (m.MaxOutputTokens != nil && *m.MaxOutputTokens <= 0) {
		return scope, nil, errors.New("model limits must be positive")
	}
	var resolved []execution.Endpoint
	for _, endpoint := range endpoints {
		caps, err := endpoint.Capabilities.Restrict(model)
		if err != nil {
			continue
		}
		caps, err = caps.Restrict(override)
		if err != nil {
			continue
		}
		sort.Strings(caps.Features)
		endpoint.Capabilities = caps
		resolved = append(resolved, endpoint)
	}
	if len(resolved) == 0 {
		return scope, nil, errors.New("no interface satisfies model/channel capability constraints")
	}
	return scope, resolved, nil
}
