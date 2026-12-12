package pricing

import (
	"fmt"
	"strings"
	"testing"

	"github.com/DevilGenius/airgate-sdk/metering"
)

func coveredPrice() (Spec, metering.Scheme) {
	standard := "standard"
	s := metering.Scheme{ID: "tokens", Version: 1, Dimensions: []string{"input"},
		Attributes:   map[string]metering.Attribute{"service_tier": {Values: []string{"standard", "priority"}, Default: &standard}},
		Observations: []string{"reasoning_tokens"}, CacheTTL: &metering.CacheTTL{Values: []int64{300, 3600}, Default: 300}}
	p := Spec{Key: "p", Currency: "USD", Scheme: s.ID, Version: s.Version}
	for i, tier := range []string{"standard", "priority"} {
		for j, ttl := range []string{"300", "3600"} {
			p.Rates = append(p.Rates, Rate{Dimension: "input", Amount: fmt.Sprint(1 + i*2 + j), Per: "1", When: map[string]string{"service_tier": tier, metering.TTLAttribute: ttl}})
		}
	}
	return p, s
}

func TestCompileBoundsDenseTablesBeforeAllocation(t *testing.T) {
	for _, tc := range []struct {
		attributes, dimensions int
		want                   string
	}{
		{5, 1, "4096 combinations"},
		{3, 66, "price table exceeds limit"},
	} {
		spec, scheme := coveredPrice()
		scheme.CacheTTL = nil
		scheme.Attributes = map[string]metering.Attribute{}
		for i := range tc.attributes {
			scheme.Attributes[fmt.Sprint(i)] = metering.Attribute{Values: []string{"0", "1", "2", "3", "4", "5", "6", "7", "8", "9"}, Default: new("0")}
		}
		for i := 1; i < tc.dimensions; i++ {
			scheme.Dimensions = append(scheme.Dimensions, fmt.Sprint(i))
		}
		if err := scheme.Validate(); err != nil {
			t.Fatal("valid metering contract rejected", err)
		}
		if _, err := Compile(spec, scheme); err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Fatal("expected dense price table limit", err)
		}
	}
}

func TestEveryDeclaredCombinationIsPriced(t *testing.T) {
	spec, scheme := coveredPrice()
	p, err := Compile(spec, scheme)
	if err != nil {
		t.Fatal(err)
	}
	_, reordered := coveredPrice()
	tierAttribute := reordered.Attributes["service_tier"]
	tierAttribute.Values = []string{"priority", "standard"}
	reordered.Attributes["service_tier"] = tierAttribute
	reordered.CacheTTL.Values = []int64{3600, 300}
	if _, err := BindCost(reordered, p); err != nil {
		t.Fatal("equivalent domain order treated as schema drift", err)
	}
	for i, tier := range []string{"standard", "priority"} {
		for j, ttl := range []int64{300, 3600} {
			u := metering.Measurement{Scheme: scheme.ID, Version: 1, Complete: true, CacheTTLSeconds: &ttl, Items: []metering.Item{{Dimensions: map[string]string{"input": "2"}, Attributes: map[string]string{"service_tier": tier, "reasoning_tokens": "7"}}}}
			cost, err := p.Calculate(u)
			if err != nil {
				t.Fatal(err)
			}
			if cost.Amount.RatString() != fmt.Sprint(2*(1+i*2+j)) {
				t.Fatalf("wrong tier/TTL cost: %s", cost.Amount)
			}
		}
	}
	// Omission selects declared defaults, not a guessed price; heterogeneous
	// items are priced separately, then summed (2*1 + 3*3 = 11).
	u := metering.Measurement{Scheme: scheme.ID, Version: 1, Complete: true, Items: []metering.Item{
		{Dimensions: map[string]string{"input": "2"}},
		{Dimensions: map[string]string{"input": "3"}, Attributes: map[string]string{"service_tier": "priority"}},
	}}
	cost, err := p.Calculate(u)
	if err != nil {
		t.Fatal(err)
	}
	if cost.Amount.RatString() != "11" {
		t.Fatal(cost.Amount)
	}
	// Caller mutations cannot rewrite an already compiled snapshot.
	spec.Rates[0].When["service_tier"] = "priority"
	scheme.Attributes["service_tier"].Values[0] = "changed"
	*scheme.Attributes["service_tier"].Default = "changed"
	if _, err := p.Calculate(u); err != nil {
		t.Fatalf("plan leaked mutable domain: %v", err)
	}
}

func TestCoverageRejectsMissingAndAmbiguousRates(t *testing.T) {
	spec, scheme := coveredPrice()
	spec.Rates = spec.Rates[:3]
	if _, err := Compile(spec, scheme); err == nil || !strings.Contains(err.Error(), "missing price") {
		t.Fatalf("missing coverage accepted: %v", err)
	}
	spec, scheme = coveredPrice()
	spec.Rates = append(spec.Rates, Rate{Dimension: "input", Amount: "0", Per: "1"})
	if _, err := Compile(spec, scheme); err == nil || !strings.Contains(err.Error(), "ambiguous") {
		t.Fatalf("wildcard overlap accepted: %v", err)
	}
	spec, scheme = coveredPrice()
	spec.Rates[0].When["reasoning_tokens"] = "7"
	if _, err := Compile(spec, scheme); err == nil {
		t.Fatal("observation used for pricing")
	}
}

func TestContractViolationsAreNotFallbackPrices(t *testing.T) {
	spec, scheme := coveredPrice()
	a := scheme.Attributes["service_tier"]
	a.Default = nil
	scheme.Attributes["service_tier"] = a
	if _, err := Compile(spec, scheme); err == nil {
		t.Fatal("selector without default accepted")
	}
	spec, scheme = coveredPrice()
	p, err := Compile(spec, scheme)
	if err != nil {
		t.Fatal(err)
	}
	for _, attrs := range []map[string]string{{"service_tier": "unknown"}, {"service_tier": "standard", "new_attribute": "x"}} {
		cost, err := p.Calculate(metering.Measurement{Scheme: scheme.ID, Version: 1, Complete: true, Items: []metering.Item{{Dimensions: map[string]string{"input": "1"}, Attributes: attrs}}})
		if err == nil || cost.Amount != nil {
			t.Fatal("invalid metering silently priced")
		}
	}
	ttl := int64(600)
	if _, err := p.Calculate(metering.Measurement{Scheme: scheme.ID, Version: 1, Complete: true, CacheTTLSeconds: &ttl, Items: []metering.Item{{Dimensions: map[string]string{"input": "1"}, Attributes: map[string]string{"service_tier": "standard"}}}}); err == nil {
		t.Fatal("undeclared TTL accepted")
	}
}

func TestPartialQuantitiesUseKnownBandAndSelectors(t *testing.T) {
	spec, scheme := tierFixture()
	p, err := Compile(spec, scheme)
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		dims map[string]string
		want string
	}{
		{map[string]string{"input": "272000", "output": "2"}, "816010"},
		{map[string]string{"output": "3"}, "6"},
		{map[string]string{"cache_read": "10"}, "10"},
	} {
		for _, complete := range []bool{false, true} {
			u := metering.Measurement{Scheme: scheme.ID, Version: 1, Complete: complete, Items: []metering.Item{{Dimensions: tc.dims}}}
			cost, err := p.Calculate(u)
			if err != nil || !cost.Provisional || cost.Amount.RatString() != tc.want || len(cost.DimensionCosts) != len(tc.dims) {
				t.Fatal(tc, cost, err)
			}
		}
	}
}

func TestMissingTierUsesSelectedQuantityBand(t *testing.T) {
	spec, scheme := coveredPrice()
	spec.Tiering = &Tiering{Sum: []string{"input"}, Bands: []Band{{From: "10", Rates: []Rate{{Dimension: "input", Per: "1", Amount: "3"}}}}}
	p, err := Compile(spec, scheme)
	if err != nil {
		t.Fatal(err)
	}
	u := metering.Measurement{Scheme: scheme.ID, Version: 1, Complete: true, Items: []metering.Item{{Dimensions: map[string]string{"input": "10"}}}}
	if cost, err := p.Calculate(u); err != nil || cost.Amount.RatString() != "30" {
		t.Fatal(cost, err)
	}
	u.Items[0].Dimensions["input"] = "9"
	if cost, err := p.Calculate(u); err != nil || cost.Provisional || cost.DimensionCosts["input"].RatString() != "9" {
		t.Fatal("wrong band or fallback", cost, err)
	}
}

func TestMediaAttributesSelectPerItemRates(t *testing.T) {
	s := metering.Scheme{ID: "images", Version: 1, Dimensions: []string{metering.OutputImages}, Attributes: map[string]metering.Attribute{
		"image_size": {Values: []string{"small", "large"}, Default: new("small")}, "image_quality": {Values: []string{"standard", "high"}, Default: new("standard")}}}
	p := Spec{Key: "image", Scheme: s.ID, Version: 1, Currency: "USD"}
	for i, size := range []string{"small", "large"} {
		for j, quality := range []string{"standard", "high"} {
			p.Rates = append(p.Rates, Rate{Dimension: metering.OutputImages, Amount: fmt.Sprint(1 + i*2 + j), Per: "1", When: map[string]string{"image_size": size, "image_quality": quality}})
		}
	}
	plan, err := Compile(p, s)
	if err != nil {
		t.Fatal(err)
	}
	cost, err := plan.Calculate(metering.Measurement{Scheme: s.ID, Version: 1, Complete: true, Items: []metering.Item{
		{Dimensions: map[string]string{metering.OutputImages: "2"}, Attributes: map[string]string{"image_size": "small", "image_quality": "standard"}},
		{Dimensions: map[string]string{metering.OutputImages: "1"}, Attributes: map[string]string{"image_size": "large", "image_quality": "high"}},
	}})
	if err != nil {
		t.Fatal(err)
	}
	if cost.Amount.RatString() != "6" {
		t.Fatal(cost.Amount)
	}
}
