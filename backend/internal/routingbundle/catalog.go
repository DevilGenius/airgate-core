// Package routingbundle compiles catalog and group rules as one immutable root.
// No request-time database lookup or plugin-provided pricing is permitted here.
package routingbundle

import (
	"encoding/json"
	"github.com/DevilGenius/airgate-sdk/execution"

	"github.com/DevilGenius/airgate-sdk/pricing"
	"github.com/DevilGenius/airgate-sdk/protocol"
)

// Price is the complete rate card owned by one model. Currency, meter scheme
// and total coverage are part of that model's registration, so a model can
// never be published without the price it charges.
type Price struct {
	Currency string           `json:"currency"`
	Scheme   string           `json:"meter_scheme"`
	Version  int              `json:"meter_scheme_version"`
	Rates    []pricing.Rate   `json:"rates"`
	Tiering  *pricing.Tiering `json:"tiering,omitempty"`
}

type Model struct {
	DisplayName     string          `json:"display_name,omitempty"`
	Description     string          `json:"description,omitempty"`
	ContextWindow   *int64          `json:"context_window,omitempty"`
	MaxOutputTokens *int64          `json:"max_output_tokens,omitempty"`
	Capabilities    json.RawMessage `json:"capabilities,omitempty"`
	Key             string          `json:"key"`
	Enabled         bool            `json:"enabled"`
	Requestable     bool            `json:"requestable"`
	Pricing         Price           `json:"pricing"`
}

type Channel struct {
	DisplayName         string          `json:"display_name,omitempty"`
	ExecutionTemplate   string          `json:"execution_template"`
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
	// ActualPricing optionally overrides the actual cost of this execution
	// target. Nil means the target is priced by the model it executes.
	ActualPricing *Price `json:"actual_pricing,omitempty"`
}

// Catalog is one independently publishable bundle. Groups are external bindings.
type Catalog struct {
	ID                int64           `json:"bundle_id"`
	Models            []Model         `json:"models"`
	Channels          []Channel       `json:"channels"`
	Targets           []Target        `json:"targets"`
	DSL               json.RawMessage `json:"dsl"`
	PolicySnapshot    json.RawMessage `json:"policy_snapshot,omitempty"`
	AuthorizedTargets []string        `json:"authorized_targets"`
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
	executor          execution.Executor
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

func (b Binding) Executor() execution.Executor { return b.executor }

// ExecutionProfile is resolved at publication, not reconstructed from JSON or
// plugin handshakes during routing. It contains no credentials or prices.
type ExecutionProfile struct {
	Signature   string
	Endpoint    string
	AccountType string
	Endpoints   []execution.Endpoint
}

func cloneProfile(p ExecutionProfile) ExecutionProfile {
	p.Endpoints = append([]execution.Endpoint(nil), p.Endpoints...)
	for i := range p.Endpoints {
		p.Endpoints[i].HTTPPaths = append([]string(nil), p.Endpoints[i].HTTPPaths...)
		p.Endpoints[i].Capabilities.Features = append([]string(nil), p.Endpoints[i].Capabilities.Features...)
	}
	return p
}

func (b Binding) ExecutionProfile() ExecutionProfile { return cloneProfile(b.profile) }

func (b Binding) ContractSignature() string { return b.contractSignature }

// Channel returns detached configuration, never the snapshot's backing slices.
func (b Binding) Channel() Channel {
	c := b.channel
	c.EndpointConfig = append(json.RawMessage(nil), c.EndpointConfig...)
	c.CapabilityOverrides = append(json.RawMessage(nil), c.CapabilityOverrides...)
	if c.AllowedProtocols != nil {
		c.AllowedProtocols = append([]protocol.ID{}, c.AllowedProtocols...)
	}
	return c
}

type Plan struct {
	Policy         Policy
	BundleID       int64
	RequestedModel string
	MappedModel    string
	EffectiveModel string
	ChargePrice    *pricing.Plan
	Candidates     []Binding
}

type Request struct {
	Operation protocol.Operation
	Model     string
	Protocol  protocol.ID
	Method    string
	Path      string
}

type compiledRule struct {
	when  when
	deny  bool
	plans map[string]Plan
}

type bundlePlan struct {
	rules []compiledRule
	auto  map[string]Plan
}

type Snapshot struct {
	nativeHTTP   map[string]protocol.Interface
	executors    map[string]execution.Executor
	priceSchemas map[string]string
	id           int64
	plan         bundlePlan
	sourceDigest string
}

func (s *Snapshot) ID() int64 { return s.id }
