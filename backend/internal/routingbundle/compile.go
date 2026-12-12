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
	ResolveBinding(Target, Model) (ExecutionProfile, metering.Scheme, error)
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
	if len(catalog.Requests) > 4096 || len(catalog.Models) > 4096 || len(catalog.Contracts) > 4096 || len(catalog.Targets) > 16384 {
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
	models := map[string]Model{}
	prices := map[string]*priceCard{}
	paths := map[string][]Binding{}
	targets := make(map[string]*Target, len(catalog.Targets))
	contracts := map[string]Contract{}
	for _, model := range catalog.Models {
		if !validKey(model.Key) || prices[model.Key] != nil || EffortLevel(model.Profile.MaxEffort) < 0 || !validSet(model.Profile.Tags) {
			return nil, fmt.Errorf("invalid or duplicate model %q", model.Key)
		}
		plan, err := price("model:"+model.Key, model.Pricing)
		if err != nil {
			return nil, fmt.Errorf("models.%s.pricing: %w", model.Key, err)
		}
		models[model.Key] = model
		prices[model.Key] = plan
	}
	for i := range catalog.Targets {
		target := catalog.Targets[i]
		model, ok := models[target.Model]
		_, duplicate := targets[target.Key]
		if !ok || target.Platform == "" || target.ExecutionTemplate == "" || target.Key == "" || target.UpstreamModel == "" || duplicate || EffortLevel(target.MaxEffort) < 0 {
			return nil, fmt.Errorf("invalid target %q", target.Key)
		}
		targets[target.Key] = &catalog.Targets[i]
		actual := prices[model.Key]
		if target.ActualPricing != nil {
			actual, err = price("target:"+target.Key, *target.ActualPricing)
			if err != nil {
				return nil, fmt.Errorf("targets.%s.actual_pricing: %w", target.Key, err)
			}
		}
		if !target.Enabled {
			continue
		}
		if !model.Enabled {
			return nil, fmt.Errorf("targets.%s: disabled model", target.Key)
		}
		if target.Protocol == "" {
			target.Protocol = "auto"
		}
		profile, schema, err := validation.ResolveBinding(target, model)
		if err != nil {
			return nil, fmt.Errorf("targets.%s: %w", target.Key, err)
		}
		if profile.Signature == "" {
			return nil, fmt.Errorf("targets.%s: missing execution signature", target.Key)
		}
		cost, err := actual.compile(schema)
		if err != nil {
			return nil, fmt.Errorf("targets.%s: cost: %w", target.Key, err)
		}
		bound, err := pricing.BindCost(schema, cost)
		if err != nil {
			return nil, fmt.Errorf("targets.%s: cost %s: %w", target.Key, cost.Key(), err)
		}
		ceiling := effortCeiling(model.Profile.MaxEffort, target.MaxEffort)
		paths[model.Key] = append(paths[model.Key], Binding{TargetKey: target.Key, RegisteredModel: model.Key, Platform: target.Platform, UpstreamModel: target.UpstreamModel, Protocol: target.Protocol, profile: cloneProfile(profile), MaxEffort: ceiling, effortMask: effortMask(profile, ceiling), prices: bound})
	}
	for _, contract := range catalog.Contracts {
		_, exists := contracts[contract.Key]
		empty := contract.MinSuccessRate == 0 && contract.Series == "" && contract.Edition == "" && len(contract.Tags) == 0 && contract.MinEffort == "" && !contract.Verified && !contract.CognitionPassed
		if empty || !validKey(contract.Key) || exists || EffortLevel(contract.MinEffort) < 0 || !validSet(contract.Tags) || !(contract.MinSuccessRate >= 0 && contract.MinSuccessRate <= 1) {
			return nil, fmt.Errorf("invalid or empty capability contract %q", contract.Key)
		}
		contracts[contract.Key] = contract
	}
	const maxCompiledBindings = 65536
	size := 0
	for _, request := range catalog.Requests {
		if _, exists := snapshot.plans[request.Key]; exists || !validKey(request.Key) || request.CredentialTypes != nil && len(request.CredentialTypes) == 0 || !validSet(request.CredentialTypes) || !validSet(request.Models) {
			return nil, fmt.Errorf("invalid or duplicate request model %q", request.Key)
		}
		for _, kind := range request.CredentialTypes {
			if kind != "apikey" && kind != "oauth" && kind != "session_key" {
				return nil, fmt.Errorf("unknown credential type %q", kind)
			}
		}
		contract, exists := contracts[request.Contract]
		if request.Contract != "" && !exists || len(request.Models) == 0 && !exists {
			return nil, fmt.Errorf("requests.%s: model targets or a known contract required", request.Key)
		}
		// Resolve once per request, including contract-only pools and requests
		// with no eligible lines. A failed selection can never change this card.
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
		keys := request.Models
		ordered := len(keys) > 0
		if !ordered {
			keys = nil
			for _, model := range catalog.Models {
				if model.Enabled && contract.accepts(model) {
					keys = append(keys, model.Key)
				}
			}
			slices.Sort(keys)
		}
		sales, err := charge.sales()
		if err != nil {
			return nil, fmt.Errorf("requests.%s: %w", request.Key, err)
		}
		plan := Plan{chargePriceKey: charge.key, saleMeters: map[protocol.ID]string{}, BundleID: catalog.ID, RequestedModel: request.Key, Policy: policy, MinEffort: contract.MinEffort}
		for id, card := range sales {
			plan.saleMeters[id] = card.MeterID()
		}
		for index, key := range keys {
			model, ok := models[key]
			if !ok {
				return nil, fmt.Errorf("requests.%s: unknown model %q", request.Key, key)
			}
			if !model.Enabled || !contract.accepts(model) {
				continue
			}
			for _, binding := range paths[key] {
				// Contract.accepts already checked the model's declaration. Check
				// the target's own declaration, not its inherited request ceiling.
				target := targets[binding.TargetKey]
				if request.CredentialTypes != nil && !slices.Contains(request.CredentialTypes, binding.profile.AccountType) ||
					contract.Verified && !target.Verified || EffortLevel(target.MaxEffort) < EffortLevel(contract.MinEffort) {
					continue
				}
				if err := sales.bind(&binding); err != nil {
					return nil, fmt.Errorf("requests.%s: target %s: %w", request.Key, binding.TargetKey, err)
				}
				if ordered {
					binding.Layer = index
				}
				binding.RequireVerified = contract.Verified
				binding.RequireCognitionPassed = contract.CognitionPassed
				binding.MinSuccessRate = contract.MinSuccessRate
				plan.Candidates = append(plan.Candidates, binding)
				size++
				if size > maxCompiledBindings {
					return nil, errors.New("compiled routing catalog too large")
				}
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

func (s *Snapshot) Resolve(request Request) (Plan, error) {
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
	preferred := max(requestedLevel, floor)
	plan.Candidates = make([]Binding, 0, n)
	for i := range n {
		if indices != nil {
			i = indices[i]
		}
		binding := pool[i]
		if binding.ingressPrices != nil {
			selected, ok := binding.ingressPrices[request.Protocol]
			if !ok {
				continue
			}
			binding.prices = selected
			binding.ingressPrices = nil
		}
		if !binding.resolveEffort(preferred, floor) {
			continue
		}
		binding.executor = s.executors[binding.Platform]
		plan.Candidates = append(plan.Candidates, binding)
	}
	if len(plan.Candidates) == 0 {
		return Plan{}, ErrDenied
	}
	plan.RuntimeDigest = s.digest
	plan.Policy = clonePolicy(plan.Policy)
	return plan, nil
}
