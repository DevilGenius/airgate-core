// Package routingbundle compiles catalog and group rules as one immutable root.
// No request-time database lookup or plugin-provided pricing is permitted here.
package routingbundle

import (
	"encoding/json"
	"github.com/DevilGenius/airgate-sdk/execution"

	"github.com/DevilGenius/airgate-sdk/pricing"
	"github.com/DevilGenius/airgate-sdk/protocol"
)

type Model struct {
	DisplayName     string          `json:"display_name,omitempty"`
	Description     string          `json:"description,omitempty"`
	ContextWindow   *int64          `json:"context_window,omitempty"`
	MaxOutputTokens *int64          `json:"max_output_tokens,omitempty"`
	Capabilities    json.RawMessage `json:"capabilities,omitempty"`
	Key             string          `json:"key"`
	Enabled         bool            `json:"enabled"`
	Requestable     bool            `json:"requestable"`
	ChargePrice     string          `json:"charge_price_key"`
}

type Channel struct {
	DisplayName         string          `json:"display_name,omitempty"`
	AccountSelector     json.RawMessage `json:"account_selector"`
	EndpointConfig      json.RawMessage `json:"endpoint_config,omitempty"`
	CapabilityOverrides json.RawMessage `json:"capability_overrides,omitempty"`
	Key                 string          `json:"key"`
	Enabled             bool            `json:"enabled"`
	Platform            string          `json:"platform"`
	AllowedProtocols    []protocol.ID   `json:"allowed_protocols"`
}

type Target struct {
	Key           string      `json:"key"`
	Enabled       bool        `json:"enabled"`
	Model         string      `json:"model_key"`
	Channel       string      `json:"channel_key"`
	UpstreamModel string      `json:"upstream_model"`
	Protocol      protocol.ID `json:"protocol"`
	ActualPrice   string      `json:"actual_price_key"`
}

type Group struct {
	Authorization  json.RawMessage `json:"authorization,omitempty"`
	Enabled        *bool           `json:"enabled,omitempty"`
	PolicySnapshot json.RawMessage `json:"policy_snapshot,omitempty"`
	ID             int64           `json:"group_id"`
	DSL            json.RawMessage `json:"dsl"`
	// AuthorizedTargets is expanded by the authorization compiler. It is not a
	// replacement for runtime credential membership and revocation checks.
	AuthorizedTargets []string `json:"authorized_targets"`
}

type Catalog struct {
	ID       int64          `json:"bundle_id"`
	Models   []Model        `json:"models"`
	Prices   []pricing.Spec `json:"prices"`
	Channels []Channel      `json:"channels"`
	Targets  []Target       `json:"targets"`
	Groups   []Group        `json:"groups"`
}

type defaults struct {
	UseMappedModel bool `json:"use_mapped_model"`
}

type when struct {
	Models          []string      `json:"models,omitempty"`
	ModelPrefixes   []string      `json:"model_prefixes,omitempty"`
	ModelSuffixes   []string      `json:"model_suffixes,omitempty"`
	ClientProtocols []protocol.ID `json:"client_protocols,omitempty"`
	Methods         []string      `json:"methods,omitempty"`
	Paths           []string      `json:"paths,omitempty"`
	PathPrefixes    []string      `json:"path_prefixes,omitempty"`
}

type candidate struct {
	Ref      string      `json:"ref"`
	Priority int         `json:"priority,omitempty"`
	Protocol protocol.ID `json:"protocol,omitempty"`
}

type rule struct {
	ID             string      `json:"id"`
	Enabled        *bool       `json:"enabled,omitempty"`
	Action         string      `json:"action,omitempty"`
	When           when        `json:"when"`
	MapTo          string      `json:"map_to,omitempty"`
	UseMappedModel *bool       `json:"use_mapped_model,omitempty"`
	Targets        []candidate `json:"targets,omitempty"`
	Pricing        *struct {
		PriceRef string `json:"price_ref"`
	} `json:"pricing,omitempty"`
}

type dsl struct {
	Version   int      `json:"version"`
	Defaults  defaults `json:"defaults"`
	Unmatched string   `json:"unmatched"`
	Rules     []rule   `json:"rules"`
}

// Binding contains resolved, same-bundle references. Price pointers are opaque
// immutable compiled values, never provider execution request fields.
type Binding struct {
	contractSignature string
	profile           ExecutionProfile
	channel           Channel
	TargetKey         string
	RegisteredModel   string
	ChannelKey        string
	Platform          string
	UpstreamModel     string
	Protocol          protocol.ID
	Priority          int
	ActualPrice       *pricing.Plan
}

// ExecutionProfile is resolved at publication, not reconstructed from JSON or
// plugin handshakes during routing. It contains no credentials or prices.
type ExecutionProfile struct {
	Signature   string
	AccountType string
	AccountIDs  []string
	Endpoints   []execution.Endpoint
}

func cloneProfile(p ExecutionProfile) ExecutionProfile {
	p.AccountIDs = append([]string(nil), p.AccountIDs...)
	p.Endpoints = append([]execution.Endpoint(nil), p.Endpoints...)
	for i := range p.Endpoints {
		p.Endpoints[i].Capabilities.Features = append([]string(nil), p.Endpoints[i].Capabilities.Features...)
	}
	return p
}

func (b Binding) ExecutionProfile() ExecutionProfile { return cloneProfile(b.profile) }

func (b Binding) ContractSignature() string { return b.contractSignature }

// Channel returns detached configuration, never the snapshot's backing slices.
func (b Binding) Channel() Channel {
	c := b.channel
	c.AccountSelector = append(json.RawMessage(nil), c.AccountSelector...)
	c.EndpointConfig = append(json.RawMessage(nil), c.EndpointConfig...)
	c.CapabilityOverrides = append(json.RawMessage(nil), c.CapabilityOverrides...)
	if c.AllowedProtocols != nil {
		c.AllowedProtocols = append([]protocol.ID{}, c.AllowedProtocols...)
	}
	return c
}

type Plan struct {
	BundleID       int64
	RequestedModel string
	MappedModel    string
	EffectiveModel string
	ChargePrice    *pricing.Plan
	Candidates     []Binding
}

type Request struct {
	Model    string
	Protocol protocol.ID
	Method   string
	Path     string
}

type compiledRule struct {
	when  when
	deny  bool
	plans map[string]Plan
}

type groupPlan struct {
	rules []compiledRule
	auto  map[string]Plan
}

type Snapshot struct {
	priceSchemas map[string]string
	id           int64
	groups       map[int64]groupPlan
	sourceDigest string
}

func (s *Snapshot) ID() int64 { return s.id }
