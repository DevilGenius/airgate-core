// Package pricing compiles immutable rate cards and calculates exact base cost.
// Only Core calls this package; providers report measurements, never prices.
package pricing

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"math/big"
	"regexp"
	"sort"
	"strconv"
	"strings"

	"github.com/DevilGenius/airgate-sdk/metering"
)

var (
	ErrIncompleteUsage       = errors.New("usage requires reconciliation")
	ErrUnsupportedAttributes = errors.New("pricing attributes are not supported")
	ErrUnsupportedCacheTTL   = errors.New("cache TTL pricing is not supported")
	decimal                  = regexp.MustCompile(`^(0|[1-9][0-9]*)(\.[0-9]+)?$`)
	currency                 = regexp.MustCompile(`^[A-Z]{3}$`)
)

type Rate struct {
	Dimension string            `json:"dimension"`
	Amount    string            `json:"amount"`
	Per       string            `json:"per"`
	When      map[string]string `json:"when,omitempty"`
}

type Spec struct {
	Key      string   `json:"key"`
	Currency string   `json:"currency"`
	Scheme   string   `json:"meter_scheme"`
	Version  int      `json:"meter_scheme_version"`
	Rates    []Rate   `json:"rates"`
	Tiering  *Tiering `json:"tiering,omitempty"`
}

// Tiering switches the entire attempt to a complete rate table, not marginal
// pricing of only the excess quantity. Base Rates cover [0, first From).
type Tiering struct {
	Sum   []string `json:"sum"`
	Bands []Band   `json:"bands"`
}
type Band struct {
	From  string `json:"from"`
	Rates []Rate `json:"rates"`
}
type compiledBand struct {
	from *big.Rat
	plan *Plan
}

type attribute struct {
	name         string
	values       map[string]int
	defaultIndex int
	stride       int
}

// Plan holds no caller-owned mutable slices or maps.
type Plan struct {
	key, currency, scheme string
	version               int
	definition            metering.Scheme
	schemaDigest          string
	attributes            []attribute
	observations          map[string]bool
	dimensions            map[string]int
	table                 [][]*big.Rat
	tierDimensions        map[string]bool
	bands                 []compiledBand
}

func (p *Plan) Key() string          { return p.key }
func (p *Plan) Currency() string     { return p.currency }
func (p *Plan) SchemaDigest() string { return p.schemaDigest }

func canonicalDigest(s metering.Scheme) string {
	b, _ := json.Marshal(s)
	h := sha256.Sum256(b)
	return hex.EncodeToString(h[:])
}

func (p *Plan) Accepts(s metering.Scheme) bool {
	return p.schemaDigest == canonicalDigest(s.Canonical())
}

func number(value string) (*big.Rat, error) {
	if len(value) > 96 || !decimal.MatchString(value) {
		return nil, fmt.Errorf("invalid nonnegative decimal %q", value)
	}
	n, ok := new(big.Rat).SetString(value)
	if !ok {
		return nil, fmt.Errorf("invalid decimal %q", value)
	}
	return n, nil
}

// Compile proves total, unambiguous coverage before publication. Matching is
// exact AND over When; omitted keys are wildcards, with no precedence rules.
func Compile(spec Spec, scheme metering.Scheme) (*Plan, error) {
	if spec.Key == "" || !currency.MatchString(spec.Currency) || spec.Scheme == "" || spec.Version < 1 {
		return nil, errors.New("invalid price identity, currency or meter scheme")
	}
	if err := scheme.Validate(); err != nil {
		return nil, err
	}
	if spec.Scheme != scheme.ID || spec.Version != scheme.Version {
		return nil, errors.New("price and metering schema mismatch")
	}
	frozen := scheme.Canonical()
	p := &Plan{key: spec.Key, currency: spec.Currency, scheme: spec.Scheme, version: spec.Version,
		definition: frozen, schemaDigest: canonicalDigest(frozen), dimensions: map[string]int{}, observations: map[string]bool{}}
	for _, name := range frozen.Observations {
		p.observations[name] = true
	}
	domains := map[string]metering.Attribute{}
	for name, a := range frozen.Attributes {
		domains[name] = a
	}
	if ttl := frozen.CacheTTL; ttl != nil {
		values := make([]string, len(ttl.Values))
		for i, v := range ttl.Values {
			values[i] = strconv.FormatInt(v, 10)
		}
		def := strconv.FormatInt(ttl.Default, 10)
		domains[metering.TTLAttribute] = metering.Attribute{Values: values, Default: &def}
	}
	names := make([]string, 0, len(domains))
	for name := range domains {
		names = append(names, name)
	}
	sort.Strings(names)
	count := 1
	for _, name := range names {
		a := domains[name]
		compiled := attribute{name: name, values: map[string]int{}, stride: count}
		for i, v := range a.Values {
			compiled.values[v] = i
		}
		compiled.defaultIndex = compiled.values[*a.Default]
		p.attributes = append(p.attributes, compiled)
		// Bound the Cartesian product before multiplication or allocation.
		if count > 4096/len(a.Values) {
			return nil, errors.New("pricing domain exceeds 4096 combinations")
		}
		count *= len(a.Values)
	}
	if count*len(frozen.Dimensions) > 65536 {
		return nil, errors.New("compiled price table exceeds limit")
	}
	for i, d := range frozen.Dimensions {
		p.dimensions[d] = i
		p.table = append(p.table, make([]*big.Rat, count))
	}
	if len(spec.Rates) == 0 || len(spec.Rates) > 65536 {
		return nil, errors.New("invalid number of price rates")
	}
	for i, r := range spec.Rates {
		dimension, ok := p.dimensions[r.Dimension]
		if !ok {
			return nil, fmt.Errorf("rates[%d]: unknown dimension %q", i, r.Dimension)
		}
		conditions := map[string]int{}
		for name, value := range r.When {
			found := false
			for _, a := range p.attributes {
				if a.name == name {
					index, ok := a.values[value]
					if !ok {
						return nil, fmt.Errorf("rates[%d]: %s value outside domain", i, name)
					}
					conditions[name] = index
					found = true
					break
				}
			}
			if !found {
				return nil, fmt.Errorf("rates[%d]: unknown or observational selector %q", i, name)
			}
		}
		amount, err := number(r.Amount)
		if err != nil {
			return nil, fmt.Errorf("rates[%d].amount: %w", i, err)
		}
		per, err := number(r.Per)
		if err != nil || per.Sign() == 0 {
			return nil, fmt.Errorf("rates[%d].per: positive decimal required", i)
		}
		unitCost := new(big.Rat).Quo(amount, per)
		var fill func(int, int) error
		fill = func(depth, slot int) error {
			if depth == len(p.attributes) {
				if p.table[dimension][slot] != nil {
					return fmt.Errorf("rates[%d]: ambiguous price for %s (%s)", i, r.Dimension, p.combination(slot))
				}
				p.table[dimension][slot] = unitCost
				return nil
			}
			a := p.attributes[depth]
			if index, constrained := conditions[a.name]; constrained {
				return fill(depth+1, slot+index*a.stride)
			}
			for index := 0; index < len(a.values); index++ {
				if err := fill(depth+1, slot+index*a.stride); err != nil {
					return err
				}
			}
			return nil
		}
		if err := fill(0, 0); err != nil {
			return nil, err
		}
	}
	for dimension, table := range p.table {
		for slot, rate := range table {
			if rate == nil {
				return nil, fmt.Errorf("missing price for %s (%s)", frozen.Dimensions[dimension], p.combination(slot))
			}
		}
	}
	if t := spec.Tiering; t != nil {
		if len(t.Sum) == 0 || len(t.Bands) == 0 || len(t.Bands) > 32 {
			return nil, errors.New("tiering requires sum dimensions and 1..32 bands")
		}
		if count*len(frozen.Dimensions)*(len(t.Bands)+1) > 65536 {
			return nil, errors.New("tiered price table exceeds limit")
		}
		p.tierDimensions = map[string]bool{}
		var sumUnit metering.Unit
		for _, d := range t.Sum {
			_, exists := p.dimensions[d]
			unit, known := metering.StandardUnit(d)
			if !exists || p.tierDimensions[d] || !known || (sumUnit != "" && sumUnit != unit) {
				return nil, fmt.Errorf("invalid or incompatible tier sum dimension %q", d)
			}
			sumUnit = unit
			p.tierDimensions[d] = true
		}
		previous := new(big.Rat)
		for i, b := range t.Bands {
			from, err := number(b.From)
			if err != nil || from.Cmp(previous) <= 0 {
				return nil, fmt.Errorf("tiering.bands[%d].from must be positive and strictly increasing", i)
			}
			if sumUnit != metering.Seconds && !from.IsInt() {
				return nil, fmt.Errorf("tiering.bands[%d].from must be integral", i)
			}
			child := spec
			child.Tiering = nil
			child.Rates = b.Rates
			plan, err := Compile(child, frozen)
			if err != nil {
				return nil, fmt.Errorf("tiering.bands[%d]: %w", i, err)
			}
			p.bands = append(p.bands, compiledBand{from: from, plan: plan})
			previous = from
		}
	}
	return p, nil
}

func (p *Plan) combination(slot int) string {
	values := []string{}
	for _, a := range p.attributes {
		for value, index := range a.values {
			if index == (slot/a.stride)%len(a.values) {
				values = append(values, a.name+"="+strconv.Quote(value))
				break
			}
		}
	}
	return strings.Join(values, ", ")
}

type Cost struct {
	PriceKey string
	Currency string
	// Amount is exact; rounding belongs to the ledger's currency policy.
	Amount *big.Rat
	// DimensionCosts maps each dimension to its exact cost at the selected tier, not its unit rate.
	DimensionCosts map[string]*big.Rat
	// Provisional amounts cover only known quantities. Declared selector
	// defaults alone do not make an amount provisional.
	Provisional bool
}

// Compatible reports whether the same normalized usage can price both plans.
func (p *Plan) Compatible(other *Plan) bool {
	return p != nil && other != nil && p.schemaDigest == other.schemaDigest
}

func (p *Plan) Calculate(usage metering.Measurement) (Cost, error) {
	if err := usage.ValidateCacheTTL(); err != nil {
		return Cost{}, err
	}
	if usage.CacheTTLSeconds != nil && p.definition.CacheTTL == nil {
		return Cost{}, ErrUnsupportedCacheTTL
	}
	provisional := !usage.Complete
	if usage.Scheme != p.scheme || usage.Version != p.version {
		return Cost{}, errors.New("measurement scheme does not match price")
	}
	if len(p.bands) > 0 {
		sum := new(big.Rat)
		// Select the band from known quantities; missing dimensions stay absent.
		for _, item := range usage.Items {
			for d, v := range item.Dimensions {
				if p.tierDimensions[d] {
					quantity, err := number(v)
					if err != nil {
						return Cost{}, fmt.Errorf("usage.%s: %w", d, err)
					}
					sum.Add(sum, quantity)
				}
			}
		}
		index := sort.Search(len(p.bands), func(i int) bool { return p.bands[i].from.Cmp(sum) > 0 }) - 1
		if index >= 0 {
			p = p.bands[index].plan
		}
	}
	dimensionCosts := make(map[string]*big.Rat, len(p.dimensions))
	for i, item := range usage.Items {
		if len(item.Dimensions) == 0 {
			provisional = true
			continue
		}
		slot, err := p.selectSlot(item.Attributes, usage.CacheTTLSeconds)
		if err != nil {
			return Cost{}, fmt.Errorf("items[%d]: %w", i, err)
		}
		for dimension, value := range item.Dimensions {
			index, ok := p.dimensions[dimension]
			if !ok {
				return Cost{}, fmt.Errorf("unknown usage dimension %s", dimension)
			}
			quantity, err := number(value)
			if err != nil {
				return Cost{}, fmt.Errorf("usage.%s: %w", dimension, err)
			}
			unit, standard := metering.StandardUnit(dimension)
			if standard && unit != metering.Seconds && !quantity.IsInt() {
				return Cost{}, fmt.Errorf("usage.%s: integer quantity required", dimension)
			}
			amount := quantity.Mul(quantity, p.table[index][slot])
			if previous := dimensionCosts[dimension]; previous != nil {
				amount.Add(amount, previous)
			}
			dimensionCosts[dimension] = amount
		}
	}
	if len(dimensionCosts) == 0 {
		return Cost{}, ErrIncompleteUsage
	}
	provisional = provisional || len(dimensionCosts) != len(p.dimensions)
	total := new(big.Rat)
	for _, amount := range dimensionCosts {
		total.Add(total, amount)
	}
	return Cost{PriceKey: p.key, Currency: p.currency, Amount: total, DimensionCosts: dimensionCosts, Provisional: provisional}, nil
}

func (p *Plan) selectSlot(values map[string]string, ttl *int64) (int, error) {
	for name := range values {
		_, priced := p.definition.Attributes[name]
		if !priced && !p.observations[name] {
			return 0, fmt.Errorf("%w: %s", ErrUnsupportedAttributes, name)
		}
	}
	slot := 0
	for _, a := range p.attributes {
		value, present := values[a.name]
		if a.name == metering.TTLAttribute && ttl != nil {
			value = strconv.FormatInt(*ttl, 10)
			present = true
		}
		index := a.defaultIndex
		if present {
			var ok bool
			index, ok = a.values[value]
			if !ok {
				return 0, fmt.Errorf("attribute %s=%q violates metering domain", a.name, value)
			}
		}
		slot += index * a.stride
	}
	return slot, nil
}
