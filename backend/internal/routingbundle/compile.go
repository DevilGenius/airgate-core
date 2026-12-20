package routingbundle

import (
	"errors"
	"fmt"
	"math/bits"
	"slices"
	"strings"

	"github.com/DevilGenius/airgate-core/internal/bridge"
	"github.com/DevilGenius/airgate-core/internal/pricing"
	"github.com/DevilGenius/airgate-sdk/execution"
	"github.com/DevilGenius/airgate-sdk/metering"
	"github.com/DevilGenius/airgate-sdk/protocol"
)

var ErrDenied = errors.New("model or route not authorized")

type Validation interface {
	MeterScheme(string, int) (metering.Scheme, error)
	ResolveBinding(Route, Model) (ExecutionProfile, metering.Scheme, error)
}

type ingressKey struct{ model, path string }

var efforts = []string{"", "none", "minimal", "low", "medium", "high", "xhigh", "max", "ultra"}

func EffortLevel(value string) int { return slices.Index(efforts, value) }

// An absent ceiling imposes no limit. Explicit "none" is a real ceiling,
// and an inherited ceiling is not evidence for a minimum-effort contract.
func effortCeiling(model, target string) string {
	if model == "" || target != "" && EffortLevel(target) < EffortLevel(model) {
		return target
	}
	return model
}
func canonicalModel(value string) string { return strings.ToLower(strings.TrimSpace(value)) }

var standardPaths = bridge.StandardPaths()

// Freeze the set of representable levels once per target. A protocol gap
// (e.g. Messages has high and max but no xhigh) is not a model rejection.
func effortMask(profile ExecutionProfile, ceiling string) uint16 {
	var mask uint16
	for level, effort := range efforts {
		if len(profile.Endpoints) == 0 || slices.ContainsFunc(profile.Endpoints, func(e execution.Endpoint) bool { return bridge.SupportsEffort(e.Interface, e.Capabilities, effort) }) {
			mask |= 1 << level
		}
		if ceiling != "" && effort == ceiling {
			break
		}
	}
	return mask
}

// Choose the highest supported level at or below the preference, without
// violating a contract floor or silently disabling unsupported reasoning.
func (b *Binding) resolveEffort(preferred, floor int) bool {
	if preferred == 0 {
		return true
	}
	level := bits.Len16(b.effortMask&((1<<(preferred+1))-1)) - 1
	if level < floor || level <= 0 || (efforts[level] == "none" && efforts[preferred] != "none" && b.MaxEffort != "none") {
		return false
	}
	b.Effort = efforts[level]
	return true
}

// An exact match wins. Otherwise prefer Responses (including OAuth) over
// Chat, but only if the concrete endpoint can carry this request.
func (b Binding) EndpointFor(in protocol.Interface, req protocol.Requirements) (execution.Endpoint, error) {
	var best execution.Endpoint
	// If no endpoint qualifies, retain the concrete capability failure instead
	// of guessing the missing feature by dropping requirements and retrying.
	var rejection error
	for _, e := range b.profile.Endpoints {
		compatible := e.Interface == in || bridge.Standard(in) && bridge.Standard(e.Interface)
		if !compatible || !bridge.SupportsEffort(e.Interface, e.Capabilities, b.Effort) {
			continue
		}
		if err := e.Capabilities.Supports(req); err != nil {
			if rejection == nil || e.Interface == in {
				rejection = err
			}
			continue
		}
		if e.Interface == in {
			best = e
			break
		}
		if best.Protocol == "" || e.Protocol == "responses" {
			best = e
		}
	}
	if best.Protocol == "" {
		if rejection != nil {
			return execution.Endpoint{}, rejection
		}
		return execution.Endpoint{}, ErrDenied
	}
	best.HTTPPaths = nil
	best.Capabilities.Features = nil // Never export snapshot-owned slices.
	return best, nil
}

func (b Binding) AccountType() string { return b.profile.AccountType }

func (s *Snapshot) indexBinding(plan Plan, binding Binding) error {
	i := len(plan.Candidates) - 1
	register := func(path string, iface protocol.Interface, allowed bool) error {
		if prev, ok := s.nativeHTTP[path]; ok && prev != iface {
			return fmt.Errorf("conflicting interfaces for %s", path)
		}
		s.nativeHTTP[path] = iface
		if allowed {
			key := ingressKey{plan.RequestedModel, path}
			indices := s.byIngress[key]
			if len(indices) == 0 || indices[len(indices)-1] != i {
				s.byIngress[key] = append(indices, i)
			}
		}
		return nil
	}
	for _, e := range binding.profile.Endpoints {
		allowed := bridge.SupportsEffort(e.Interface, e.Capabilities, plan.MinEffort)
		if bridge.Standard(e.Interface) {
			for path, id := range standardPaths {
				if err := register(path, protocol.Interface{Protocol: id, Operation: "generate", Transport: "http"}, allowed); err != nil {
					return err
				}
			}
		}
		for _, path := range e.HTTPPaths {
			if id, reserved := standardPaths[path]; reserved && (!bridge.Standard(e.Interface) || id != e.Protocol) {
				return fmt.Errorf("reserved interface for %s", path)
			}
			if err := register(path, e.Interface, allowed); err != nil {
				return err
			}
		}
	}
	return nil
}

func validKey(value string) bool {
	return value != "" && len(value) <= 256 && value == canonicalModel(value)
}
func validSet(values []string) bool {
	seen := map[string]bool{}
	for _, value := range values {
		if !validKey(value) || seen[value] {
			return false
		}
		seen[value] = true
	}
	return true
}

func (c Contract) accepts(m Model) bool {
	if c.Series != "" && c.Series != m.Profile.Series || c.Edition != "" && c.Edition != m.Profile.Edition || EffortLevel(m.Profile.MaxEffort) < EffortLevel(c.MinEffort) {
		return false
	}
	for _, tag := range c.Tags {
		if !slices.Contains(m.Profile.Tags, tag) {
			return false
		}
	}
	return true
}

func Compile(catalog Catalog, validation Validation) (*Snapshot, error) {
	if catalog.ID <= 0 || validation == nil {
		return nil, errors.New("bundle and execution discovery required")
	}
	if catalog.Requests == nil {
		return nil, errors.New("requests array is required")
	}
	if len(catalog.Requests) > 4096 || len(catalog.Models) > 4096 || len(catalog.Contracts) > 4096 {
		return nil, errors.New("routing catalog exceeds compilation limits")
	}
	policy, err := compilePolicy(catalog.PolicySnapshot)
	if err != nil {
		return nil, err
	}
	snapshot := &Snapshot{id: catalog.ID, plans: map[string]Plan{}, priceSchemas: map[string]string{}, nativeHTTP: map[string]protocol.Interface{}, byIngress: map[ingressKey][]int{}}
	var cards []*priceCard
	price := func(key string, spec Price) (*priceCard, error) {
		if err := spec.normalizeMeter(); err != nil {
			return nil, err
		}
		card := &priceCard{key: key, spec: spec, compiled: map[string]*pricing.Plan{}, schemas: snapshot.priceSchemas}
		cards = append(cards, card)
		if !spec.automatic() {
			schema, err := validation.MeterScheme(spec.Scheme, spec.Version)
			if err != nil {
				return nil, err
			}
			if schema.ID != spec.Scheme || schema.Version != spec.Version {
				return nil, errors.New("manual meter does not match its definition")
			}
			card.manual, err = card.compile(schema)
			if err != nil {
				return nil, err
			}
		}
		return card, nil
	}
	toolDefaults, err := compileTools(catalog.ToolPolicies, nil)
	if err != nil {
		return nil, fmt.Errorf("tool_policies: %w", err)
	}
	toolCosts := map[string]map[string]pricing.ToolRate{}
	models := map[string]Model{}
	prices := map[string]*priceCard{}
	contracts := map[string]Contract{}
	for _, model := range catalog.Models {
		if !validKey(model.Key) || prices[model.Key] != nil || EffortLevel(model.Profile.MaxEffort) < 0 || !validSet(model.Profile.Tags) {
			return nil, fmt.Errorf("invalid or duplicate model %q", model.Key)
		}
		plan, err := price("model:"+model.Key, model.Pricing)
		if err != nil {
			return nil, fmt.Errorf("models.%s.pricing: %w", model.Key, err)
		}
		toolCosts[model.Key], err = compileToolCosts(model.ToolCosts)
		if err != nil {
			return nil, fmt.Errorf("models.%s.tool_costs: %w", model.Key, err)
		}
		models[model.Key] = model
		prices[model.Key] = plan
	}
	for _, contract := range catalog.Contracts {
		_, exists := contracts[contract.Key]
		empty := contract.MinSuccessRate == 0 && contract.Series == "" && contract.Edition == "" && len(contract.Tags) == 0 && contract.MinEffort == "" && !contract.CognitionPassed
		if empty || !validKey(contract.Key) || exists || EffortLevel(contract.MinEffort) < 0 || !validSet(contract.Tags) || !(contract.MinSuccessRate >= 0 && contract.MinSuccessRate <= 1) {
			return nil, fmt.Errorf("invalid or empty capability contract %q", contract.Key)
		}
		contracts[contract.Key] = contract
	}
	const maxCompiledBindings = 65536
	size := 0
	for _, request := range catalog.Requests {
		if _, exists := snapshot.plans[request.Key]; exists || !validKey(request.Key) {
			return nil, fmt.Errorf("invalid or duplicate request model %q", request.Key)
		}
		contract, exists := contracts[request.Contract]
		if request.Contract != "" && !exists {
			return nil, fmt.Errorf("requests.%s: unknown contract %q", request.Key, request.Contract)
		}
		if len(request.Layers) == 0 || len(request.Layers) > 32 {
			return nil, fmt.Errorf("requests.%s: 1 to 32 layers required", request.Key)
		}
		// Resolve the sale once even if hard constraints remove every route.
		var charge *priceCard
		if request.Pricing != nil {
			if request.PriceModel != "" {
				return nil, fmt.Errorf("requests.%s: specify only one of pricing or price_model", request.Key)
			}
			charge, err = price("request:"+request.Key, *request.Pricing)
			if err != nil {
				return nil, fmt.Errorf("requests.%s.pricing: %w", request.Key, err)
			}
		} else {
			key := request.PriceModel
			if key == "" {
				key = request.Key
			}
			charge = prices[key]
			if charge == nil {
				return nil, fmt.Errorf("requests.%s: price model %q not found; set price_model or pricing", request.Key, key)
			}
		}
		if charge.spec.Currency != "USD" {
			return nil, fmt.Errorf("requests.%s: user ledger requires a USD sale price", request.Key)
		}
		sales, err := charge.sales()
		if err != nil {
			return nil, fmt.Errorf("requests.%s: %w", request.Key, err)
		}
		plan := Plan{chargePriceKey: charge.key, saleMeters: map[protocol.ID]string{}, BundleID: catalog.ID, RequestedModel: request.Key, Policy: policy, MinEffort: contract.MinEffort}
		plan.tools = toolDefaults
		if len(request.ToolPolicies) > 0 {
			plan.tools, err = compileTools(catalog.ToolPolicies, request.ToolPolicies)
			if err != nil {
				return nil, fmt.Errorf("requests.%s.tool_policies: %w", request.Key, err)
			}
		}
		for id, card := range sales {
			plan.saleMeters[id] = card.MeterID()
		}
		seen := map[string]bool{}
		for index, layer := range request.Layers {
			if layer.MaxAttempts < 1 || layer.MaxAttempts > 32 || len(layer.Routes) == 0 || len(layer.Routes) > 128 {
				return nil, fmt.Errorf("requests.%s.layers[%d]: require max_attempts 1..32 and 1..128 routes", request.Key, index)
			}
			size += len(layer.Routes)
			if size > maxCompiledBindings {
				return nil, errors.New("compiled routing catalog too large")
			}
			for pos, route := range layer.Routes {
				location := fmt.Sprintf("requests.%s.layers[%d].routes[%d]", request.Key, index, pos)
				if err := route.normalize(); err != nil {
					return nil, fmt.Errorf("%s: %w", location, err)
				}
				if seen[route.Key] {
					return nil, fmt.Errorf("%s: duplicate route id %q", location, route.Key)
				}
				seen[route.Key] = true
				model, ok := models[route.Model]
				if !ok {
					return nil, fmt.Errorf("%s: unknown model %q", location, route.Model)
				}
				actual := prices[model.Key]
				if route.ActualPricing != nil {
					actual, err = price("route:"+request.Key+":"+route.Key, *route.ActualPricing)
					if err != nil {
						return nil, fmt.Errorf("%s.actual_pricing: %w", location, err)
					}
				}
				routeCosts, err := compileToolCosts(route.ToolCosts)
				if err != nil {
					return nil, fmt.Errorf("%s.tool_costs: %w", location, err)
				}
				if route.Disabled {
					continue
				}
				if !model.Enabled {
					return nil, fmt.Errorf("%s: disabled model %q", location, model.Key)
				}
				if missingPlatform(validation, route.Platform) || !contract.accepts(model) || EffortLevel(route.MaxEffort) < EffortLevel(contract.MinEffort) {
					continue
				}
				profile, schema, err := validation.ResolveBinding(route, model)
				if err != nil {
					return nil, fmt.Errorf("%s: %w", location, err)
				}
				if profile.Signature == "" {
					return nil, fmt.Errorf("%s: missing execution signature", location)
				}
				cost, err := actual.compile(schema)
				if err != nil {
					return nil, fmt.Errorf("%s: cost: %w", location, err)
				}
				bound, err := pricing.BindCost(schema, cost)
				if err != nil {
					return nil, fmt.Errorf("%s: cost %s: %w", location, cost.Key(), err)
				}
				bound, err = plan.tools.bind(bound, profile, schema, toolCosts[model.Key], routeCosts)
				if err != nil {
					return nil, fmt.Errorf("%s: %w", location, err)
				}
				ceiling := effortCeiling(model.Profile.MaxEffort, route.MaxEffort)
				binding := Binding{RouteID: route.Key, Pool: route.Pool, Layer: index, LayerAttempts: layer.MaxAttempts,
					RegisteredModel: model.Key, Platform: route.Platform, UpstreamModel: route.UpstreamModel, Protocol: route.Protocol,
					profile: cloneProfile(profile), MaxEffort: ceiling, effortMask: effortMask(profile, ceiling), prices: bound}
				if err := sales.bind(&binding); err != nil {
					return nil, fmt.Errorf("%s: route %s: %w", location, route.Key, err)
				}
				binding.RequireCognitionPassed = contract.CognitionPassed
				binding.MinSuccessRate = contract.MinSuccessRate
				plan.Candidates = append(plan.Candidates, binding)
				if err := snapshot.indexBinding(plan, binding); err != nil {
					return nil, err
				}
			}
		}
		snapshot.plans[request.Key] = plan
	}
	for _, card := range cards {
		if err := card.validateUnused(); err != nil {
			return nil, err
		}
	}
	return snapshot, nil
}

// Resolve materializes all eligible layers for preview and inspection.
func (s *Snapshot) Resolve(request Request) (Plan, error) { return s.resolve(request, false) }

// ResolveFirst pins the same plan and sale card as Resolve, but does not copy
// fallback bindings or resolve their efforts until the runner reaches them.
func (s *Snapshot) ResolveFirst(request Request) (Plan, error) { return s.resolve(request, true) }

type layerCursor struct {
	pool                          []Binding
	indices                       []int
	executors                     map[string]execution.Executor
	protocol                      protocol.ID
	preferred, floor, next, limit int
}

func (s *Snapshot) resolve(request Request, lazy bool) (Plan, error) {
	plan, ok := s.plans[canonicalModel(request.Model)]
	requestedLevel := EffortLevel(request.Effort)
	if !ok || !plan.Policy.Allows(request.Operation) || requestedLevel < 0 {
		return Plan{}, ErrDenied
	}
	plan.chargeMeter = plan.saleMeters[""]
	if plan.chargeMeter == "" {
		plan.chargeMeter = plan.saleMeters[request.Protocol]
		if plan.chargeMeter == "" {
			return Plan{}, ErrDenied
		}
	}
	pool := plan.Candidates
	var indices []int
	n := len(pool)
	if request.Path != "" {
		iface, found := s.nativeHTTP[request.Path]
		if !found || request.Method != "POST" || request.Protocol != iface.Protocol || request.Operation != iface.Operation {
			return Plan{}, ErrDenied
		}
		indices = s.byIngress[ingressKey{plan.RequestedModel, request.Path}]
		n = len(indices)
	}
	floor := EffortLevel(plan.MinEffort)
	plan.cursor = layerCursor{pool: pool, indices: indices, executors: s.executors, protocol: request.Protocol, preferred: max(requestedLevel, floor), floor: floor, limit: n}
	plan.Candidates = nil
	if !plan.collect(lazy) {
		return Plan{}, ErrDenied
	}
	plan.RuntimeDigest = s.digest
	plan.Policy = clonePolicy(plan.Policy)
	return plan, nil
}

// NextLayer advances the request-local cursor only. A caller must finish
// pricing its current attempt before moving to a different candidate slice.
func (p *Plan) NextLayer() bool { return p.collect(true) }

func (c *layerCursor) index(pos int) int {
	if c.indices != nil {
		return c.indices[pos]
	}
	return pos
}

func (p *Plan) collect(oneLayer bool) bool {
	c := &p.cursor
	if c.next >= c.limit {
		return false
	}
	var candidates []Binding
	for c.next < c.limit && len(candidates) == 0 {
		end := c.limit
		if oneLayer {
			layer := c.pool[c.index(c.next)].Layer
			end = c.next + 1
			for end < c.limit && c.pool[c.index(end)].Layer == layer {
				end++
			}
		}
		candidates = make([]Binding, 0, end-c.next)
		for ; c.next < end; c.next++ {
			binding := c.pool[c.index(c.next)]
			if binding.ingressPrices != nil {
				selected, ok := binding.ingressPrices[c.protocol]
				if !ok {
					continue
				}
				binding.prices = selected
				binding.ingressPrices = nil
			}
			if !binding.resolveEffort(c.preferred, c.floor) {
				continue
			}
			binding.executor = c.executors[binding.Platform]
			candidates = append(candidates, binding)
		}
	}
	if c.next >= c.limit {
		*c = layerCursor{}
	}
	p.Candidates = candidates
	return len(candidates) != 0
}
