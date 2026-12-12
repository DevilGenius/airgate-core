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
	Profile         ModelProfile    `json:"profile"`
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
}

type Target struct {
	Key           string      `json:"key"`
	Enabled       bool        `json:"enabled"`
	Model         string      `json:"model_key"`
	Channel       string      `json:"channel_key"`
	UpstreamModel string      `json:"upstream_model"`
	Protocol      protocol.ID `json:"protocol,omitempty"`
	Verified      bool        `json:"verified,omitempty"`
	MaxEffort     string      `json:"max_effort,omitempty"`
	// ActualPricing optionally overrides the actual cost of this execution
	// target. Nil means the target is priced by the model it executes.
	ActualPricing *Price `json:"actual_pricing,omitempty"`
}

// Catalog is one independently publishable bundle. Groups are external bindings.
type Catalog struct {
	ID             int64           `json:"bundle_id"`
	Models         []Model         `json:"models"`
	Channels       []Channel       `json:"channels"`
	Targets        []Target        `json:"targets"`
	Requests       []RequestModel  `json:"requests"`
	Contracts      []Contract      `json:"contracts"`
	PolicySnapshot json.RawMessage `json:"policy_snapshot,omitempty"`
}
type ModelProfile struct {
	Series    string   `json:"series,omitempty"`
	Edition   string   `json:"edition,omitempty"`
	MaxEffort string   `json:"max_effort,omitempty"`
	Tags      []string `json:"tags,omitempty"`
}
type Contract struct {
	Key             string   `json:"key"`
	Series          string   `json:"series,omitempty"`
	Edition         string   `json:"edition,omitempty"`
	MinEffort       string   `json:"min_effort,omitempty"`
	Tags            []string `json:"tags,omitempty"`
	Verified        bool     `json:"verified,omitempty"`
	MinSuccessRate  float64  `json:"min_success_rate,omitempty"`
	CognitionPassed bool     `json:"cognition_passed,omitempty"`
}
type RequestModel struct {
	Key             string   `json:"key"`
	Contract        string   `json:"contract,omitempty"`
	Models          []string `json:"models,omitempty"`
	CredentialTypes []string `json:"credential_types,omitempty"`
}

// Binding contains resolved, same-bundle references. Price pointers are opaque
// immutable compiled values, never provider execution request fields.
type Binding struct {
	executor               execution.Executor
	profile                ExecutionProfile
	TargetKey              string
	RegisteredModel        string
	ChannelKey             string
	Platform               string
	UpstreamModel          string
	Protocol               protocol.ID
	Layer                  int
	RequireVerified        bool
	RequireCognitionPassed bool
	MinSuccessRate         float64
	Effort                 string
	MaxEffort              string
	ChargePrice            *pricing.Plan
	ActualPrice            *pricing.Plan
}

func (b Binding) Executor() execution.Executor { return b.executor }

func (b Binding) AllowsCredential(extra map[string]any) bool {
	verified, _ := extra["routing_verified"].(bool)
	degraded, tested := extra["cognition_degraded"].(bool)
	return (!b.RequireVerified || verified) && (!b.RequireCognitionPassed || tested && !degraded)
}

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

type Plan struct {
	Policy         Policy
	BundleID       int64
	RequestedModel string
	MinEffort      string
	Candidates     []Binding
}

type Request struct {
	Operation protocol.Operation
	Model     string
	Protocol  protocol.ID
	Method    string
	Path      string
	Effort    string
}

type Snapshot struct {
	nativeHTTP   map[string]protocol.Interface
	executors    map[string]execution.Executor
	priceSchemas map[string]string
	id           int64
	priorities   map[int]int
	plans        map[string]Plan
	byIngress    map[ingressKey][]int
}

func (s *Snapshot) ID() int64 { return s.id }

func (s *Snapshot) EffectivePriority(accountID, base int) int {
	if s != nil {
		if priority, ok := s.priorities[accountID]; ok {
			return priority
		}
	}
	return base
}
