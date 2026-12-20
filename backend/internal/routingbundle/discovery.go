package routingbundle

import (
	"bytes"
	"encoding/json/jsontext"
	"encoding/json/v2"
	"errors"
	"fmt"
	"maps"
	"slices"
	"sort"

	"github.com/DevilGenius/airgate-core/internal/bridge"
	"github.com/DevilGenius/airgate-sdk/execution"
	"github.com/DevilGenius/airgate-sdk/metering"
	"github.com/DevilGenius/airgate-sdk/protocol"
	"github.com/DevilGenius/airgate-sdk/protocol/generation"
)

type discoveredPlatform struct {
	templates map[string]execution.Template
}

// Discovery is immutable and created from a single control-plane handshake
// round. No request-time RPC or mutable plugin catalog is used by Compile.
type Discovery struct {
	platforms map[string]discoveredPlatform
	schemes   map[string]metering.Scheme
}

func schemeKey(id string, version int) string { return fmt.Sprintf("%s/%d", id, version) }

// A missing platform is dormant. A discovered platform with a missing handle,
// invalid template or incompatible endpoint still fails publication.
func missingPlatform(v Validation, platform string) bool {
	d, ok := v.(*Discovery)
	if !ok || platform == "" {
		return false
	}
	_, loaded := d.platforms[platform]
	return !loaded
}

// The SDK defines standard token prices' metering contracts independently
// of installed gateways. Plugin-specific meters still require discovery.
var standardTokenMeters = func() map[string]metering.Scheme {
	meters := make(map[string]metering.Scheme)
	for _, id := range tokenIngress {
		s := generation.TokenMeter(id)
		meters[schemeKey(s.ID, s.Version)] = s.Canonical()
	}
	return meters
}()

func (d *Discovery) lookupMeter(id string, version int) (metering.Scheme, bool) {
	key := schemeKey(id, version)
	if s, ok := d.schemes[key]; ok {
		return s, true
	}
	s, ok := standardTokenMeters[key]
	return s, ok
}

func NewDiscovery(descriptions map[string]execution.Description) (*Discovery, error) {
	d := &Discovery{platforms: map[string]discoveredPlatform{}, schemes: map[string]metering.Scheme{}}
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
		p := discoveredPlatform{templates: map[string]execution.Template{}}
		if err := d.registerMeters(platform, frozen.MeterSchemes); err != nil {
			return nil, err
		}
		for _, t := range frozen.Templates {
			// API key account names are plugin-specific (e.g. Kiro uses api_key).
			if !validExecutionTemplate(t.ID) ||
				(t.ID == "api_key" && t.AccountType != "apikey" && t.AccountType != "api_key") ||
				(t.ID == "oauth" && t.AccountType != "oauth") {
				return nil, fmt.Errorf("platform %s: unsupported execution template %q for account type %q", platform, t.ID, t.AccountType)
			}
			p.templates[t.ID] = t
		}
		d.platforms[platform] = p
	}
	return d, nil
}

func (d *Discovery) registerMeters(platform string, schemes []metering.Scheme) error {
	for _, s := range schemes {
		s = s.Canonical()
		key := schemeKey(s.ID, s.Version)
		if previous, ok := d.schemes[key]; ok {
			a, _, _ := digest(previous)
			b, _, _ := digest(s)
			if a != b {
				return fmt.Errorf("platform %s: conflicting metering definition %s", platform, key)
			}
		}
		d.schemes[key] = s
	}
	return nil
}

// WithPriceMeters extends the frozen scheme registry without importing
// execution templates or modifying the original discovery.
func (d *Discovery) WithPriceMeters(providers map[string]execution.Description) (*Discovery, error) {
	result := &Discovery{platforms: d.platforms, schemes: maps.Clone(d.schemes)}
	for platform, desc := range providers {
		if err := desc.Validate(); err != nil {
			return nil, fmt.Errorf("platform %s: %w", platform, err)
		}
		if err := result.registerMeters(platform, desc.MeterSchemes); err != nil {
			return nil, err
		}
	}
	return result, nil
}

// ExecutionPlatforms excludes price-only models: declaring a rate card
// does not grant access to the gateway that defines its meter.
func (c Catalog) ExecutionPlatforms() []string {
	seen := make(map[string]bool)
	for target := range c.Routes() {
		if !target.Disabled {
			seen[target.Platform] = true
		}
	}
	return slices.Sorted(maps.Keys(seen))
}

// CoversPrices checks discovery completeness, not rate coverage. Compile
// remains the only place that validates a price against its execution meter.
func (d *Discovery) CoversPrices(c Catalog) bool {
	missing := func(p *Price) bool {
		if p == nil || p.automatic() {
			return false
		}
		_, ok := d.lookupMeter(p.Scheme, p.Version)
		return !ok
	}
	for route := range c.Routes() {
		if missing(route.ActualPricing) {
			return false
		}
	}
	return !slices.ContainsFunc(c.Models, func(m Model) bool { return missing(&m.Pricing) }) &&
		!slices.ContainsFunc(c.Requests, func(r RequestModel) bool { return missing(r.Pricing) })
}

func (d *Discovery) MeterScheme(id string, version int) (metering.Scheme, error) {
	s, ok := d.lookupMeter(id, version)
	if !ok {
		return metering.Scheme{}, fmt.Errorf("unimplemented metering scheme %s/%d", id, version)
	}
	return s.Canonical(), nil
}

// Auto is the built-in HTTP generation bridge. Other tuples are opt-in.
func (d *Discovery) Interfaces(target Route, selected protocol.ID) (string, []execution.Endpoint, error) {
	template := target.ExecutionTemplate
	if template == "" {
		return template, nil, fmt.Errorf("target %s requires execution_template", target.Key)
	}
	p, ok := d.platforms[target.Platform]
	if !ok {
		return template, nil, fmt.Errorf("platform %s executor unavailable", target.Platform)
	}
	t, ok := p.templates[template]
	if !ok {
		return template, nil, fmt.Errorf("unknown execution template %s", template)
	}
	if selected == "" {
		selected = "auto"
	}
	var endpoints []execution.Endpoint
	for _, e := range t.Interfaces {
		e.HTTPPaths = append([]string(nil), e.HTTPPaths...)
		e.Capabilities.Features = append([]string(nil), e.Capabilities.Features...)
		sort.Strings(e.Capabilities.Features)
		if selected == "auto" && !bridge.Standard(e.Interface) || selected != "auto" && e.Protocol != selected {
			continue
		}
		endpoints = append(endpoints, e)
	}
	if len(endpoints) == 0 {
		return template, nil, fmt.Errorf("target %s has no implemented permitted interface", target.Key)
	}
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
	return template, endpoints, nil
}

func (d *Discovery) ResolveBinding(target Route, m Model) (ExecutionProfile, metering.Scheme, error) {
	template, endpoints, err := d.ModelInterfaces(target, m, target.Protocol)
	if err != nil {
		return ExecutionProfile{}, metering.Scheme{}, err
	}
	accountType := d.platforms[target.Platform].templates[template].AccountType
	first := endpoints[0]
	for _, e := range endpoints[1:] {
		if e.MeterScheme != first.MeterScheme || e.MeterVersion != first.MeterVersion {
			return ExecutionProfile{}, metering.Scheme{}, errors.New("target interfaces have different metering schemes; register separate targets")
		}
	}
	schema, err := d.MeterScheme(first.MeterScheme, first.MeterVersion)
	if err != nil {
		return ExecutionProfile{}, metering.Scheme{}, err
	}
	signature, _, err := digest(struct {
		Template    string               `json:"execution_template"`
		AccountType string               `json:"account_type"`
		Interfaces  []execution.Endpoint `json:"interfaces"`
	}{template, accountType, endpoints})
	return ExecutionProfile{Signature: signature, AccountType: accountType, Endpoints: endpoints}, schema, err
}

// ModelInterfaces applies fixed model limits and target restrictions on the
// control plane. Unsupported feature combinations remove a candidate; they
// never manufacture capabilities absent from the implementation template.
func (d *Discovery) ModelInterfaces(target Route, m Model, selected protocol.ID) (string, []execution.Endpoint, error) {
	template, endpoints, err := d.Interfaces(target, selected)
	if err != nil {
		return template, nil, err
	}
	var model, override protocol.Capabilities
	for _, entry := range []struct {
		raw jsontext.Value
		dst *protocol.Capabilities
	}{{m.Capabilities, &model}, {target.CapabilityOverrides, &override}} {
		if len(entry.raw) == 0 {
			continue
		}
		if bytes.Equal(bytes.TrimSpace(entry.raw), []byte("null")) {
			return template, nil, errors.New("capabilities must be an object")
		}
		if err := decodeStrict(entry.raw, entry.dst); err != nil {
			return template, nil, err
		}
		if err := entry.dst.Validate(); err != nil {
			return template, nil, err
		}
	}
	// Model limits have dedicated columns; do not introduce competing sources.
	if model.ContextWindow != 0 || model.MaxOutputTokens != 0 {
		return template, nil, errors.New("model limits belong in context_window/max_output_tokens columns")
	}
	if m.ContextWindow != nil {
		model.ContextWindow = *m.ContextWindow
	}
	if m.MaxOutputTokens != nil {
		model.MaxOutputTokens = *m.MaxOutputTokens
	}
	if (m.ContextWindow != nil && *m.ContextWindow <= 0) || (m.MaxOutputTokens != nil && *m.MaxOutputTokens <= 0) {
		return template, nil, errors.New("model limits must be positive")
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
		return template, nil, errors.New("no interface satisfies model/target capability constraints")
	}
	return template, resolved, nil
}
