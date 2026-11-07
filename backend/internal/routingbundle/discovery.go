package routingbundle

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"sort"

	"github.com/DevilGenius/airgate-sdk/execution"
	"github.com/DevilGenius/airgate-sdk/metering"
	"github.com/DevilGenius/airgate-sdk/protocol"
)

type discoveredPlatform struct {
	templates map[string]execution.Template
	schemes   map[string]metering.Scheme
}

// Discovery is immutable and created from a single control-plane handshake
// round. No request-time RPC or mutable plugin catalog is used by Compile.
type Discovery struct {
	platforms map[string]discoveredPlatform
	schemes   map[string]metering.Scheme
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
func (d *Discovery) Interfaces(channel Channel, selected protocol.ID) (string, []execution.Endpoint, error) {
	template := channel.ExecutionTemplate
	if template == "" {
		return template, nil, fmt.Errorf("channel %s requires execution_template", channel.Key)
	}
	p, ok := d.platforms[channel.Platform]
	if !ok {
		return template, nil, fmt.Errorf("platform %s executor unavailable", channel.Platform)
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
		return template, nil, fmt.Errorf("channel %s has no implemented permitted interface", channel.Key)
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

func (d *Discovery) ValidateBinding(_ Target, ch Channel, m Model, selected protocol.ID) (metering.Scheme, error) {
	_, endpoints, err := d.ModelInterfaces(ch, m, selected)
	if err != nil {
		return metering.Scheme{}, err
	}
	if _, err := channelEndpoint(ch); err != nil {
		return metering.Scheme{}, err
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
	template, endpoints, err := d.ModelInterfaces(ch, m, selected)
	if err != nil {
		return ExecutionProfile{}, err
	}
	accountType := d.platforms[ch.Platform].templates[template].AccountType
	endpoint, err := channelEndpoint(ch)
	if err != nil {
		return ExecutionProfile{}, err
	}
	signature, _, err := digest(struct {
		Endpoint    string               `json:"endpoint"`
		Template    string               `json:"execution_template"`
		AccountType string               `json:"account_type"`
		Interfaces  []execution.Endpoint `json:"interfaces"`
	}{endpoint, template, accountType, endpoints})
	return ExecutionProfile{Signature: signature, Endpoint: endpoint, AccountType: accountType, Endpoints: endpoints}, err
}

func channelEndpoint(ch Channel) (string, error) {
	if len(ch.EndpointConfig) == 0 {
		return "", nil
	}
	var config struct {
		Endpoint string `json:"endpoint"`
	}
	if bytes.Equal(bytes.TrimSpace(ch.EndpointConfig), []byte("null")) {
		return "", errors.New("endpoint_config must be an object")
	}
	if err := decodeStrict(ch.EndpointConfig, &config); err != nil {
		return "", fmt.Errorf("channel %s endpoint_config: %w", ch.Key, err)
	}
	if config.Endpoint == "" {
		return "", nil
	}
	u, err := url.Parse(config.Endpoint)
	if err != nil || u.Host == "" || u.User != nil || u.RawQuery != "" || u.Fragment != "" || (u.Scheme != "http" && u.Scheme != "https" && u.Scheme != "ws" && u.Scheme != "wss") {
		return "", fmt.Errorf("channel %s: invalid endpoint or embedded credentials", ch.Key)
	}
	return u.String(), nil
}

// ModelInterfaces applies fixed model limits and channel restrictions on the
// control plane. Unsupported feature combinations remove a candidate; they
// never manufacture capabilities absent from the implementation template.
func (d *Discovery) ModelInterfaces(ch Channel, m Model, selected protocol.ID) (string, []execution.Endpoint, error) {
	template, endpoints, err := d.Interfaces(ch, selected)
	if err != nil {
		return template, nil, err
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
		return template, nil, errors.New("no interface satisfies model/channel capability constraints")
	}
	return template, resolved, nil
}
