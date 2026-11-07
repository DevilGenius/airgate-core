package routingbundle

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"sort"
	"strings"

	"github.com/DevilGenius/airgate-sdk/metering"
	"github.com/DevilGenius/airgate-sdk/pricing"
	"github.com/DevilGenius/airgate-sdk/protocol"
)

var ErrDenied = errors.New("model or route not authorized")

// Validation is implemented by Core's cached plugin capability/authorization
// registry. Compile must not succeed without checking every execution binding.
type Validation interface {
	MeterScheme(scheme string, version int) (metering.Scheme, error)
	// Returns the complete output metering contract for this execution binding.
	// Auto is valid only if every selectable interface shares that contract.
	ValidateBinding(Target, Channel, Model, protocol.ID) (metering.Scheme, error)
	// Binds executable interfaces and credential type into the artifact, so
	// same-version plugin capability drift cannot silently activate a bundle.
	ResolveExecution(Target, Channel, Model, protocol.ID) (ExecutionProfile, error)
}

func Compile(source Catalog, validation Validation) (*Snapshot, error) {
	if source.ID <= 0 || validation == nil {
		return nil, errors.New("bundle identity and capability validation required")
	}
	// Deep-copy caller-owned slices before they become an immutable snapshot.
	data, err := json.Marshal(source)
	if err != nil {
		return nil, err
	}
	var c Catalog
	if err := json.Unmarshal(data, &c); err != nil {
		return nil, err
	}
	modelPrices := make(map[string]*pricing.Plan)
	models := make(map[string]Model)
	for _, m := range c.Models {
		if m.Key == "" || m.Key != canonicalModel(m.Key) {
			return nil, fmt.Errorf("models.%s: key must be non-empty, lower-case and trimmed", m.Key)
		}
		if _, ok := models[m.Key]; ok {
			return nil, fmt.Errorf("models.%s: duplicate key", m.Key)
		}
		price, err := compilePrice(m.Key, m.Pricing, validation)
		if err != nil {
			return nil, fmt.Errorf("models.%s.pricing: %w", m.Key, err)
		}
		modelPrices[m.Key] = price
		models[m.Key] = m
	}
	channels := make(map[string]Channel)
	for _, ch := range c.Channels {
		if _, ok := channels[ch.Key]; ok || ch.Key == "" || ch.Platform == "" {
			return nil, fmt.Errorf("channels.%s: invalid or duplicate identity", ch.Key)
		}
		if ch.AllowedProtocols != nil && len(ch.AllowedProtocols) == 0 {
			return nil, fmt.Errorf("channels.%s: empty allowed_protocols", ch.Key)
		}
		seen := map[protocol.ID]bool{}
		for _, p := range ch.AllowedProtocols {
			if p == "" || p == "auto" || seen[p] {
				return nil, fmt.Errorf("channels.%s: invalid protocol set", ch.Key)
			}
			seen[p] = true
		}
		channels[ch.Key] = ch
	}
	targets := make(map[string]Target)
	targetPrices := make(map[string]*pricing.Plan)
	for _, target := range c.Targets {
		if _, ok := targets[target.Key]; ok || target.Key == "" || target.UpstreamModel == "" {
			return nil, fmt.Errorf("targets.%s: invalid or duplicate identity", target.Key)
		}
		if target.Model != canonicalModel(target.Model) {
			return nil, fmt.Errorf("targets.%s: model reference must be lower-case and trimmed", target.Key)
		}
		m, mok := models[target.Model]
		ch, cok := channels[target.Channel]
		if !mok || !cok {
			return nil, fmt.Errorf("targets.%s: unresolved model or channel", target.Key)
		}
		actual := modelPrices[target.Model]
		if target.ActualPricing != nil {
			price, err := compilePrice(target.Key, *target.ActualPricing, validation)
			if err != nil {
				return nil, fmt.Errorf("targets.%s.actual_pricing: %w", target.Key, err)
			}
			actual = price
			targetPrices[target.Key] = price
		}
		if target.Protocol == "" {
			target.Protocol = "auto"
		}
		if target.Enabled && (!m.Enabled || !ch.Enabled) {
			return nil, fmt.Errorf("targets.%s: disabled dependency", target.Key)
		}
		if err := validateProtocol(target, ch, m, target.Protocol, actual, validation); err != nil {
			return nil, fmt.Errorf("targets.%s: %w", target.Key, err)
		}
		targets[target.Key] = target
	}
	s := &Snapshot{id: c.ID, priceSchemas: make(map[string]string)}
	for key, price := range modelPrices {
		s.priceSchemas["model:"+key] = price.SchemaDigest()
	}
	for key, price := range targetPrices {
		s.priceSchemas["target:"+key] = price.SchemaDigest()
	}
	policy, err := compilePolicy(c.PolicySnapshot)
	if err != nil {
		return nil, fmt.Errorf("policy_snapshot: %w", err)
	}
	if len(c.DSL) > 1<<20 {
		return nil, fmt.Errorf("DSL exceeds 1 MiB")
	}
	var d dsl
	dec := json.NewDecoder(bytes.NewReader(c.DSL))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&d); err != nil {
		return nil, fmt.Errorf("dsl: %w", err)
	}
	if err := dec.Decode(new(any)); err != io.EOF {
		return nil, fmt.Errorf("dsl: trailing data")
	}
	if d.Version != 1 || (d.Unmatched != "auto" && d.Unmatched != "reject") {
		return nil, fmt.Errorf("dsl: version 1 and explicit unmatched required")
	}
	if len(d.Rules) > 1024 {
		return nil, fmt.Errorf("too many rules")
	}
	authorized := make(map[string]bool)
	for _, key := range c.AuthorizedTargets {
		if _, ok := targets[key]; !ok {
			return nil, fmt.Errorf("unknown authorized target %s", key)
		}
		authorized[key] = true
	}
	// A model is attached to a config only when one of its enabled targets is
	// authorized there. Models without any attached target are legal catalog
	// entries; catch-all and unmatched-auto routing skip them. Rules that name
	// models explicitly stay strict and fail when a named model is unattached.
	attached := func(model string) bool {
		for _, t := range c.Targets {
			if t.Enabled && t.Model == model && authorized[t.Key] {
				return true
			}
		}
		return false
	}
	build := func(requested string, r rule) (Plan, error) {
		mapped := r.MapTo
		if mapped == "" {
			mapped = requested
		}
		m, ok := models[mapped]
		if !ok || !m.Enabled {
			return Plan{}, fmt.Errorf("unknown or disabled mapped model %s", mapped)
		}
		useMapped := d.Defaults.UseMappedModel
		if r.UseMappedModel != nil {
			useMapped = *r.UseMappedModel
		}
		effective := requested
		if useMapped {
			effective = mapped
		}
		charge := modelPrices[effective]
		p := Plan{Policy: policy, BundleID: c.ID, RequestedModel: requested, MappedModel: mapped, EffectiveModel: effective, ChargePrice: charge}
		candidates := r.Targets
		if candidates == nil {
			for _, t := range c.Targets {
				if t.Enabled && t.Model == mapped && authorized[t.Key] {
					candidates = append(candidates, candidate{Ref: t.Key})
				}
			}
		} else if len(candidates) == 0 {
			return Plan{}, errors.New("explicit empty targets")
		}
		seen := make(map[string]bool)
		for _, option := range candidates {
			t, ok := targets[option.Ref]
			if !ok || !t.Enabled || !authorized[t.Key] {
				return Plan{}, fmt.Errorf("target %s unavailable or unauthorized", option.Ref)
			}
			actual, ok := targetPrices[t.Key]
			if !ok {
				actual = modelPrices[t.Model]
			}
			if !p.ChargePrice.Compatible(actual) {
				return Plan{}, fmt.Errorf("target %s: incompatible charge/actual meter schemes", t.Key)
			}
			if seen[t.Key] {
				return Plan{}, fmt.Errorf("duplicate target %s", t.Key)
			}
			seen[t.Key] = true
			if option.Priority < -99999 || option.Priority > 99999 {
				return Plan{}, errors.New("priority out of range")
			}
			protocol := option.Protocol
			if protocol == "" {
				protocol = t.Protocol
			}
			ch := channels[t.Channel]
			if err := validateProtocol(t, ch, models[t.Model], protocol, actual, validation); err != nil {
				return Plan{}, err
			}
			profile, err := validation.ResolveExecution(t, ch, models[t.Model], protocol)
			if err != nil || profile.Signature == "" {
				return Plan{}, fmt.Errorf("target %s: missing executable binding signature: %v", t.Key, err)
			}
			p.Candidates = append(p.Candidates, Binding{TargetKey: t.Key, RegisteredModel: t.Model, ChannelKey: ch.Key, Platform: ch.Platform, UpstreamModel: t.UpstreamModel, Protocol: protocol, Priority: option.Priority, ActualPrice: actual, contractSignature: profile.Signature, profile: cloneProfile(profile), channel: ch})
		}
		if len(p.Candidates) == 0 {
			return Plan{}, errors.New("no authorized target")
		}
		sort.SliceStable(p.Candidates, func(i, j int) bool { return p.Candidates[i].Priority > p.Candidates[j].Priority })
		return p, nil
	}
	gp := bundlePlan{auto: make(map[string]Plan)}
	seenRules := make(map[string]bool)
	for i, r := range d.Rules {
		if r.ID == "" || seenRules[r.ID] {
			return nil, fmt.Errorf("rules[%d]: invalid or duplicate id", i)
		}
		seenRules[r.ID] = true
		if r.Enabled != nil && !*r.Enabled {
			continue
		}
		if r.Action != "" && r.Action != "route" && r.Action != "deny" {
			return nil, fmt.Errorf("rules.%s: unknown action", r.ID)
		}
		if r.Targets != nil && len(r.Targets) == 0 {
			return nil, fmt.Errorf("rules.%s: explicit empty targets", r.ID)
		}
		if r.MapTo != "" {
			if r.MapTo != canonicalModel(r.MapTo) {
				return nil, fmt.Errorf("rules.%s: mapped model must be lower-case and trimmed", r.ID)
			}
			if m, ok := models[r.MapTo]; !ok || !m.Enabled {
				return nil, fmt.Errorf("rules.%s: unknown or disabled mapped model", r.ID)
			}
		}
		cr := compiledRule{when: r.When, deny: r.Action == "deny", plans: make(map[string]Plan)}
		if cr.deny && (r.MapTo != "" || r.Targets != nil || r.UseMappedModel != nil) {
			return nil, fmt.Errorf("rules.%s: deny cannot route", r.ID)
		}
		for _, key := range r.When.Models {
			if key != canonicalModel(key) {
				return nil, fmt.Errorf("rules.%s: model filter must be lower-case and trimmed", r.ID)
			}
			if _, ok := models[key]; !ok {
				return nil, fmt.Errorf("rules.%s: unknown model %s", r.ID, key)
			}
		}
		for _, pattern := range r.When.ModelPrefixes {
			if pattern != canonicalModel(pattern) {
				return nil, fmt.Errorf("rules.%s: model prefix must be lower-case and trimmed", r.ID)
			}
		}
		for _, pattern := range r.When.ModelSuffixes {
			if pattern != canonicalModel(pattern) {
				return nil, fmt.Errorf("rules.%s: model suffix must be lower-case and trimmed", r.ID)
			}
		}
		explicitModels := len(r.When.Models) > 0 || len(r.When.ModelPrefixes) > 0 || len(r.When.ModelSuffixes) > 0
		for _, m := range c.Models {
			if !m.Enabled || !m.Requestable || !matchesModel(r.When, m.Key) || cr.deny {
				continue
			}
			mapped := r.MapTo
			if mapped == "" {
				mapped = m.Key
			}
			if r.Targets == nil && !attached(mapped) {
				if explicitModels {
					return nil, fmt.Errorf("rules.%s.models.%s: no authorized target", r.ID, m.Key)
				}
				continue
			}
			p, err := build(m.Key, r)
			if err != nil {
				return nil, fmt.Errorf("rules.%s.models.%s: %w", r.ID, m.Key, err)
			}
			cr.plans[m.Key] = p
		}
		gp.rules = append(gp.rules, cr)
	}
	if d.Unmatched == "auto" {
		for _, m := range c.Models {
			if !m.Enabled || !m.Requestable {
				continue
			}
			covered := false
			for _, cr := range gp.rules {
				w := cr.when
				if matchesModel(w, m.Key) && len(w.ClientProtocols) == 0 && len(w.Methods) == 0 && len(w.Paths) == 0 && len(w.PathPrefixes) == 0 {
					covered = true
					break
				}
			}
			if covered {
				continue
			}
			if !attached(m.Key) {
				continue
			}
			p, err := build(m.Key, rule{})
			if err != nil {
				return nil, fmt.Errorf("unmatched.%s: %w", m.Key, err)
			}
			gp.auto[m.Key] = p
		}
	}
	s.plan = gp
	if err := s.indexNativeHTTP(); err != nil {
		return nil, err
	}
	return s, nil
}

func compilePrice(key string, price Price, validation Validation) (*pricing.Plan, error) {
	definition, err := validation.MeterScheme(price.Scheme, price.Version)
	if err != nil {
		return nil, err
	}
	return pricing.Compile(pricing.Spec{Key: key, Currency: price.Currency, Scheme: price.Scheme, Version: price.Version, Rates: price.Rates, Tiering: price.Tiering}, definition)
}

func validateProtocol(t Target, ch Channel, m Model, p protocol.ID, price *pricing.Plan, v Validation) error {
	if p != "auto" && ch.AllowedProtocols != nil {
		found := false
		for _, allowed := range ch.AllowedProtocols {
			if allowed == p {
				found = true
			}
		}
		if !found {
			return fmt.Errorf("protocol %s forbidden by channel %s", p, ch.Key)
		}
	}
	schema, err := v.ValidateBinding(t, ch, m, p)
	if err != nil {
		return err
	}
	if !price.Accepts(schema) {
		return fmt.Errorf("target %s: executor metering contract differs from price contract", t.Key)
	}
	return nil
}

func anyMatch(values []string, value string, match func(string, string) bool) bool {
	if len(values) == 0 {
		return true
	}
	for _, item := range values {
		if match(value, item) {
			return true
		}
	}
	return false
}

func equal(a, b string) bool { return a == b }

func matchesModel(w when, model string) bool {
	return anyMatch(w.Models, model, equal) && anyMatch(w.ModelPrefixes, model, strings.HasPrefix) && anyMatch(w.ModelSuffixes, model, strings.HasSuffix)
}

// canonicalModel is the single request-facing model form. Catalog keys and
// ingress lookups both use it, so case or surrounding whitespace can never
// create a second identity. Provider model IDs stay in upstream_model.
func canonicalModel(value string) string {
	return strings.ToLower(strings.TrimSpace(value))
}

func (s *Snapshot) Resolve(request Request) (Plan, error) {
	request.Model = canonicalModel(request.Model)
	g := s.plan
	for _, r := range g.rules {
		w := r.when
		if !matchesModel(w, request.Model) || !anyMatch(w.Methods, request.Method, equal) || !anyMatch(w.Paths, request.Path, equal) || !anyMatch(w.PathPrefixes, request.Path, strings.HasPrefix) {
			continue
		}
		protocolOK := len(w.ClientProtocols) == 0
		for _, p := range w.ClientProtocols {
			if p == request.Protocol {
				protocolOK = true
			}
		}
		if !protocolOK {
			continue
		}
		if r.deny {
			return Plan{}, ErrDenied
		}
		p, ok := r.plans[request.Model]
		if !ok {
			return Plan{}, ErrDenied
		}
		p.Candidates = append([]Binding(nil), p.Candidates...)
		if !p.Policy.Allows(request.Operation) {
			return Plan{}, ErrDenied
		}
		p.Policy = clonePolicy(p.Policy)
		for i := range p.Candidates {
			p.Candidates[i].executor = s.executors[p.Candidates[i].Platform]
		}
		return p, nil
	}
	p, ok := g.auto[request.Model]
	if !ok {
		return Plan{}, ErrDenied
	}
	p.Candidates = append([]Binding(nil), p.Candidates...)
	if !p.Policy.Allows(request.Operation) {
		return Plan{}, ErrDenied
	}
	p.Policy = clonePolicy(p.Policy)
	for i := range p.Candidates {
		p.Candidates[i].executor = s.executors[p.Candidates[i].Platform]
	}
	return p, nil
}
