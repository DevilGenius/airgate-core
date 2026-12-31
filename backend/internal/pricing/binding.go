package pricing

import (
	"errors"
	"fmt"
	"maps"
	"math/big"
	"slices"
	"strconv"

	"github.com/DevilGenius/airgate-sdk/metering"
	"github.com/DevilGenius/airgate-sdk/protocol/generation"
)

// meter is the frozen contract of a producer. Its domains (including defaults)
// describe physical facts, independently of which prices consume them.
type meter struct {
	definition metering.Scheme
	digest     string
	domains    map[string]metering.Attribute
}

func compileMeter(s metering.Scheme) (*meter, error) {
	if err := s.Validate(); err != nil {
		return nil, err
	}
	s = s.Canonical()
	m := &meter{definition: s, digest: canonicalDigest(s), domains: make(map[string]metering.Attribute, len(s.Attributes)+1)}
	for key, domain := range s.Attributes {
		m.domains[key] = domain
	}
	if ttl := s.CacheTTL; ttl != nil {
		values := make([]string, len(ttl.Values))
		for i, v := range ttl.Values {
			values[i] = strconv.FormatInt(v, 10)
		}
		def := strconv.FormatInt(ttl.Default, 10)
		m.domains[metering.TTLAttribute] = metering.Attribute{Values: values, Default: &def}
	}
	return m, nil
}

func (m *meter) validate(usage metering.Measurement) error {
	s := m.definition
	if usage.Scheme != s.ID || usage.Version != s.Version {
		return fmt.Errorf("expected execution meter %s/%d, got %s/%d", s.ID, s.Version, usage.Scheme, usage.Version)
	}
	if err := usage.ValidateCacheTTL(); err != nil {
		return err
	}
	if ttl := usage.CacheTTLSeconds; ttl != nil {
		if s.CacheTTL == nil {
			return ErrUnsupportedCacheTTL
		}
		if !slices.Contains(s.CacheTTL.Values, *ttl) {
			return fmt.Errorf("cache_ttl_seconds=%d violates metering domain", *ttl)
		}
	}
	for i, item := range usage.Items {
		for name, value := range item.Attributes {
			if domain, ok := s.Attributes[name]; ok {
				if _, found := slices.BinarySearch(domain.Values, value); !found {
					return fmt.Errorf("items[%d]: attribute %s=%q violates metering domain", i, name, value)
				}
			} else if _, observed := slices.BinarySearch(s.Observations, name); !observed {
				return fmt.Errorf("items[%d]: %w: %s", i, ErrUnsupportedAttributes, name)
			}
		}
	}
	return nil
}

// check is directional: every fact required by any price band must be
// available from this executor, never inferred from a different card's defaults.
func (m *meter) check(price *Plan) error {
	if m == nil || price == nil || price.meter == nil {
		return errors.New("execution meter and compiled price required")
	}
	if m.digest == price.meter.digest {
		return nil
	}
	s, p := m.definition, price.meter.definition
	if s.ID == p.ID && s.Version == p.Version {
		return fmt.Errorf("conflicting definitions of %s/%d", s.ID, s.Version)
	}
	if !slices.Equal(s.Dimensions, p.Dimensions) {
		return fmt.Errorf("execution meter %s/%d reports %v; price %s (%s/%d) requires %v", s.ID, s.Version, s.Dimensions, price.key, p.ID, p.Version, p.Dimensions)
	}
	// A standard dimension identifies both the quantity and its unit. Two
	// private dimensions with the same spelling have no such guarantee.
	for _, dimension := range s.Dimensions {
		if _, known := metering.StandardUnit(dimension); !known {
			return fmt.Errorf("cannot establish unit of %q across %s/%d and %s/%d", dimension, s.ID, s.Version, p.ID, p.Version)
		}
	}
	for _, a := range price.attributes {
		if !price.selectors[a.name] {
			continue
		}
		domain, ok := m.domains[a.name]
		if !ok {
			return fmt.Errorf("price %s requires %s, not provided by execution meter %s/%d", price.key, a.name, s.ID, s.Version)
		}
		for _, value := range domain.Values {
			if _, covered := a.values[value]; !covered {
				return fmt.Errorf("price %s does not cover %s=%q from execution meter %s/%d", price.key, a.name, value, s.ID, s.Version)
			}
		}
	}
	return nil
}

// Binding connects both independent price cards to the physical meter. Bind
// every enabled target first, including targets not yet exposed by a request.
type Binding struct {
	source, chargeSource *meter
	actual, charge       *Plan
	saleTools, costTools map[string]*big.Rat
}

func BindCost(schema metering.Scheme, actual *Plan) (Binding, error) {
	m, err := compileMeter(schema)
	if err != nil {
		return Binding{}, err
	}
	if err := m.check(actual); err != nil {
		return Binding{}, err
	}
	if m.digest == actual.meter.digest {
		m = actual.meter
	}
	return Binding{source: m, actual: actual}, nil
}

// WithCharge returns a new binding; the target can serve many request prices.
func (b Binding) WithCharge(charge *Plan) (Binding, error) {
	b.chargeSource = b.source
	// OpenAI reports cache writes without a lifetime. Use the Claude sale
	// card's default TTL only for pricing, never for validation or upstream cost.
	if b.source != nil && charge != nil && charge.meter != nil && charge.selectors[metering.TTLAttribute] &&
		b.source.definition.ID == generation.ChatTokens && b.source.definition.CacheTTL == nil &&
		charge.meter.definition.ID == generation.MessagesTokens {
		sale := *b.source
		sale.domains = maps.Clone(b.source.domains)
		def := charge.meter.domains[metering.TTLAttribute].Default
		sale.domains[metering.TTLAttribute] = metering.Attribute{Values: []string{*def}, Default: def}
		b.chargeSource = &sale
	}
	if err := b.chargeSource.check(charge); err != nil {
		return Binding{}, err
	}
	b.charge = charge
	return b, nil
}

func (b Binding) ActualMeter() string { return b.actual.MeterID() }
func (b Binding) ActualKey() string   { return b.actual.Key() }
func (b Binding) MeterDigest() string { return b.source.digest }

// CalculateActual prices only the physical meter, without requiring a sale
// model or applying a user charge (e.g. an administrator's direct probe).
func (b Binding) CalculateActual(usage metering.Measurement) (Cost, error) {
	if b.source == nil || b.actual == nil {
		return Cost{}, errors.New("unbound target price")
	}
	if err := b.source.validate(usage); err != nil {
		return Cost{}, err
	}
	return b.actual.calculate(b.source, usage, b.costTools)
}

func (b Binding) Calculate(usage metering.Measurement) (charge, actual Cost, err error) {
	if b.charge == nil || b.actual == nil {
		return Cost{}, Cost{}, errors.New("unbound request or target price")
	}
	if err := b.source.validate(usage); err != nil {
		return Cost{}, Cost{}, err
	}
	charge, err = b.charge.calculate(b.chargeSource, usage, b.saleTools)
	if err != nil {
		return Cost{}, Cost{}, err
	}
	if b.actual == b.charge && len(b.saleTools) == 0 {
		return charge, charge, nil
	}
	actual, err = b.actual.calculate(b.source, usage, b.costTools)
	if err != nil {
		return Cost{}, Cost{}, err
	}
	return charge, actual, nil
}
