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
	// Binds executable interfaces and credential scope into the artifact, so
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
	prices := make(map[string]*pricing.Plan)
	priceKeys := make(map[string]bool)
	for _, spec := range c.Prices {
		if spec.Key == "" || priceKeys[spec.Key] {
			return nil, fmt.Errorf("prices.%s: invalid or duplicate key", spec.Key)
		}
		priceKeys[spec.Key] = true
		if spec.Enabled != nil && !*spec.Enabled {
			continue
		}
		if _, ok := prices[spec.Key]; ok {
			return nil, fmt.Errorf("prices.%s: duplicate key", spec.Key)
		}
		definition, err := validation.MeterScheme(spec.Scheme, spec.Version)
		if err != nil {
			return nil, fmt.Errorf("prices.%s: %w", spec.Key, err)
		}
		p, err := pricing.Compile(spec, definition)
		if err != nil {
			return nil, fmt.Errorf("prices.%s: %w", spec.Key, err)
		}
		prices[spec.Key] = p
	}
	models := make(map[string]Model)
	for _, m := range c.Models {
		if _, ok := models[m.Key]; ok || m.Key == "" {
			return nil, fmt.Errorf("models.%s: invalid or duplicate key", m.Key)
		}
		if m.ChargePrice != "" && prices[m.ChargePrice] == nil {
			return nil, fmt.Errorf("models.%s: unknown charge price", m.Key)
		}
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
	for _, target := range c.Targets {
		if _, ok := targets[target.Key]; ok || target.Key == "" || target.UpstreamModel == "" {
			return nil, fmt.Errorf("targets.%s: invalid or duplicate identity", target.Key)
		}
		m, mok := models[target.Model]
		ch, cok := channels[target.Channel]
		if !mok || !cok || prices[target.ActualPrice] == nil {
			return nil, fmt.Errorf("targets.%s: unresolved model, channel or actual price", target.Key)
		}
		if target.Protocol == "" {
			target.Protocol = "auto"
		}
		if target.Enabled && (!m.Enabled || !ch.Enabled) {
			return nil, fmt.Errorf("targets.%s: disabled dependency", target.Key)
		}
		if err := validateProtocol(target, ch, m, target.Protocol, prices[target.ActualPrice], validation); err != nil {
			return nil, fmt.Errorf("targets.%s: %w", target.Key, err)
		}
		targets[target.Key] = target
	}
	s := &Snapshot{id: c.ID, groups: make(map[int64]groupPlan), priceSchemas: make(map[string]string)}
	for key, price := range prices {
		s.priceSchemas[key] = price.SchemaDigest()
	}
	for _, g := range c.Groups {
		if g.Enabled != nil && !*g.Enabled {
			continue
		}
		if len(g.PolicySnapshot) > 0 {
			var policy map[string]json.RawMessage
			if err := json.Unmarshal(g.PolicySnapshot, &policy); err != nil || len(policy) != 0 {
				return nil, fmt.Errorf("groups.%d: business policy snapshot support not implemented", g.ID)
			}
		}
		if len(g.Authorization) > 0 {
			var auth struct {
				Targets []string `json:"target_keys"`
			}
			if err := decodeStrict(g.Authorization, &auth); err != nil {
				return nil, fmt.Errorf("groups.%d.authorization: %w", g.ID, err)
			}
			g.AuthorizedTargets = auth.Targets
		}
		if _, ok := s.groups[g.ID]; ok || g.ID <= 0 {
			return nil, fmt.Errorf("groups.%d: invalid or duplicate identity", g.ID)
		}
		if len(g.DSL) > 1<<20 {
			return nil, fmt.Errorf("groups.%d: DSL exceeds 1 MiB", g.ID)
		}
		var d dsl
		dec := json.NewDecoder(bytes.NewReader(g.DSL))
		dec.DisallowUnknownFields()
		if err := dec.Decode(&d); err != nil {
			return nil, fmt.Errorf("groups.%d.dsl: %w", g.ID, err)
		}
		if err := dec.Decode(new(any)); err != io.EOF {
			return nil, fmt.Errorf("groups.%d.dsl: trailing data", g.ID)
		}
		if d.Version != 2 || (d.Unmatched != "auto" && d.Unmatched != "reject") {
			return nil, fmt.Errorf("groups.%d.dsl: version 2 and explicit unmatched required", g.ID)
		}
		if len(d.Rules) > 1024 {
			return nil, fmt.Errorf("groups.%d: too many rules", g.ID)
		}
		authorized := make(map[string]bool)
		for _, key := range g.AuthorizedTargets {
			if _, ok := targets[key]; !ok {
				return nil, fmt.Errorf("groups.%d: unknown authorized target %s", g.ID, key)
			}
			authorized[key] = true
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
			priceKey := models[effective].ChargePrice
			if r.Pricing != nil {
				priceKey = r.Pricing.PriceRef
			}
			if prices[priceKey] == nil {
				return Plan{}, fmt.Errorf("%s: missing charge price", effective)
			}
			p := Plan{BundleID: c.ID, RequestedModel: requested, MappedModel: mapped, EffectiveModel: effective, ChargePrice: prices[priceKey]}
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
				if !prices[priceKey].Compatible(prices[t.ActualPrice]) {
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
				if err := validateProtocol(t, ch, models[t.Model], protocol, prices[t.ActualPrice], validation); err != nil {
					return Plan{}, err
				}
				profile, err := validation.ResolveExecution(t, ch, models[t.Model], protocol)
				if err != nil || profile.Signature == "" {
					return Plan{}, fmt.Errorf("target %s: missing executable binding signature: %v", t.Key, err)
				}
				p.Candidates = append(p.Candidates, Binding{TargetKey: t.Key, RegisteredModel: t.Model, ChannelKey: ch.Key, Platform: ch.Platform, UpstreamModel: t.UpstreamModel, Protocol: protocol, Priority: option.Priority, ActualPrice: prices[t.ActualPrice], contractSignature: profile.Signature, profile: cloneProfile(profile), channel: ch})
			}
			if len(p.Candidates) == 0 {
				return Plan{}, errors.New("no authorized target")
			}
			sort.SliceStable(p.Candidates, func(i, j int) bool { return p.Candidates[i].Priority > p.Candidates[j].Priority })
			return p, nil
		}
		gp := groupPlan{auto: make(map[string]Plan)}
		seenRules := make(map[string]bool)
		for i, r := range d.Rules {
			if r.ID == "" || seenRules[r.ID] {
				return nil, fmt.Errorf("groups.%d.rules[%d]: invalid or duplicate id", g.ID, i)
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
				if m, ok := models[r.MapTo]; !ok || !m.Enabled {
					return nil, fmt.Errorf("rules.%s: unknown or disabled mapped model", r.ID)
				}
			}
			if r.Pricing != nil && prices[r.Pricing.PriceRef] == nil {
				return nil, fmt.Errorf("rules.%s: unknown charge price", r.ID)
			}
			cr := compiledRule{when: r.When, deny: r.Action == "deny", plans: make(map[string]Plan)}
			if cr.deny && (r.MapTo != "" || r.Targets != nil || r.Pricing != nil || r.UseMappedModel != nil) {
				return nil, fmt.Errorf("rules.%s: deny cannot route or price", r.ID)
			}
			for _, key := range r.When.Models {
				if _, ok := models[key]; !ok {
					return nil, fmt.Errorf("rules.%s: unknown model %s", r.ID, key)
				}
			}
			for _, m := range c.Models {
				if !m.Enabled || !m.Requestable || !matchesModel(r.When, m.Key) || cr.deny {
					continue
				}
				p, err := build(m.Key, r)
				if err != nil {
					return nil, fmt.Errorf("groups.%d.rules.%s.models.%s: %w", g.ID, r.ID, m.Key, err)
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
				p, err := build(m.Key, rule{})
				if err != nil {
					return nil, fmt.Errorf("groups.%d.unmatched.%s: %w", g.ID, m.Key, err)
				}
				gp.auto[m.Key] = p
			}
		}
		s.groups[g.ID] = gp
	}
	return s, nil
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

func (s *Snapshot) Resolve(groupID int64, request Request) (Plan, error) {
	g, ok := s.groups[groupID]
	if !ok {
		return Plan{}, ErrDenied
	}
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
		return p, nil
	}
	p, ok := g.auto[request.Model]
	if !ok {
		return Plan{}, ErrDenied
	}
	p.Candidates = append([]Binding(nil), p.Candidates...)
	return p, nil
}
