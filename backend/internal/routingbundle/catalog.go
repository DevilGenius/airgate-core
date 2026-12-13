// Package routingbundle compiles catalog and group rules as one immutable root.
// No request-time database lookup or plugin-provided pricing is permitted here.
package routingbundle

import (
	"encoding/json"
	"iter"

	"github.com/DevilGenius/airgate-core/internal/pricing"
	"github.com/DevilGenius/airgate-sdk/execution"
	"github.com/DevilGenius/airgate-sdk/protocol"
)

// Price is a complete rate card. Model cards provide default execution costs
// and can be referenced by requests; inline request/route cards are private.
type Price struct {
	Currency string           `json:"currency"`
	Scheme   string           `json:"meter_scheme,omitempty"`
	Version  int              `json:"meter_scheme_version,omitempty"`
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

// Route is local to one request. IDs are unique within the request and are
// independent of the layer position, including after edits and reordering.
type Route struct {
	Key                 string          `json:"id,omitempty"`
	Pool                string          `json:"pool"`
	Disabled            bool            `json:"disabled,omitempty"`
	Model               string          `json:"model"`
	Platform            string          `json:"platform"`
	ExecutionTemplate   string          `json:"execution_template"`
	CapabilityOverrides json.RawMessage `json:"capability_overrides,omitempty"`
	UpstreamModel       string          `json:"upstream_model,omitempty"`
	Protocol            protocol.ID     `json:"protocol,omitempty"`
	Verified            bool            `json:"verified,omitempty"`
	MaxEffort           string          `json:"max_effort,omitempty"`
	// ActualPricing optionally overrides the actual cost of this execution
	// route. Nil means the route is priced by the model it executes.
	ActualPricing *Price `json:"actual_pricing,omitempty"`
}

// Catalog is one independently publishable bundle. Groups are external bindings.
type Catalog struct {
	ID             int64           `json:"bundle_id"`
	Models         []Model         `json:"models"`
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
	Key string `json:"key"`
	// Omit both to reference the model named by Key. Neither routing order
	// nor the execution result participates in resolving the sale price.
	PriceModel string       `json:"price_model,omitempty"`
	Pricing    *Price       `json:"pricing,omitempty"`
	Contract   string       `json:"contract,omitempty"`
	Layers     []RouteLayer `json:"layers"`
}

type RouteLayer struct {
	MaxAttempts int     `json:"max_attempts"`
	Routes      []Route `json:"routes"`
}

// Routes iterates the source in declaration order without flattening or copying it.
func (c Catalog) Routes() iter.Seq[*Route] {
	return func(yield func(*Route) bool) {
		for _, request := range c.Requests {
			for _, layer := range request.Layers {
				for i := range layer.Routes {
					if !yield(&layer.Routes[i]) {
						return
					}
				}
			}
		}
	}
}

// Binding freezes the physical execution meter and the two prices it feeds.
type Binding struct {
	executor               execution.Executor
	profile                ExecutionProfile
	RouteID                string
	Pool                   string
	LayerAttempts          int
	RegisteredModel        string
	Platform               string
	UpstreamModel          string
	Protocol               protocol.ID
	Layer                  int
	RequireVerified        bool
	RequireCognitionPassed bool
	effortMask             uint16
	MinSuccessRate         float64
	Effort                 string
	MaxEffort              string
	prices                 pricing.Binding
	ingressPrices          map[protocol.ID]pricing.Binding
}

func (b Binding) CostMeter() string            { return b.prices.ActualMeter() }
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
	cursor         layerCursor
	RuntimeDigest  string
	chargePriceKey string
	chargeMeter    string
	saleMeters     map[protocol.ID]string
	Policy         Policy
	BundleID       int64
	RequestedModel string
	MinEffort      string
	Candidates     []Binding
}

// ChargePriceKey identifies the frozen sale card in this execution version.
func (p Plan) ChargePriceKey() string {
	return p.chargePriceKey
}

// ChargeMeter is fixed by the ingress, regardless of which candidate runs.
func (p Plan) ChargeMeter() string { return p.chargeMeter }

type Request struct {
	Operation protocol.Operation
	Model     string
	Protocol  protocol.ID
	Method    string
	Path      string
	Effort    string
}

type Snapshot struct {
	digest       string // fingerprint of the validated runtime plan, not the publication receipt
	nativeHTTP   map[string]protocol.Interface
	executors    map[string]execution.Executor
	priceSchemas map[string]string
	id           int64
	plans        map[string]Plan
	byIngress    map[ingressKey][]int
}

func (s *Snapshot) ID() int64 { return s.id }
