package pricing

import (
	"encoding/json/v2"
	"strings"
	"testing"

	"github.com/DevilGenius/airgate-sdk/metering"
)

func TestBindingSelectsFromExecutionFacts(t *testing.T) {
	spec, s := coveredPrice()
	sale, err := Compile(spec, s)
	if err != nil {
		t.Fatal(err)
	}
	source := metering.Scheme{ID: "other", Version: 2, Dimensions: []string{"input"}, Attributes: map[string]metering.Attribute{
		"service_tier": {Values: []string{"priority", "standard"}, Default: new("priority")},
		"extra":        {Values: []string{"yes", "no"}, Default: new("yes")},
	}, Observations: []string{"observed"}, CacheTTL: &metering.CacheTTL{Values: []int64{3600, 300}, Default: 3600}}
	fixed := Spec{Key: "fixed", Currency: "USD", Scheme: "fixed", Version: 1, Rates: []Rate{{Dimension: "input", Amount: "1", Per: "1"}}}
	actual, err := Compile(fixed, metering.Scheme{ID: fixed.Scheme, Version: 1, Dimensions: []string{"input"}})
	if err != nil {
		t.Fatal(err)
	}
	line, err := BindCost(source, actual)
	if err != nil {
		t.Fatal(err)
	}
	bound, err := line.WithCharge(sale)
	if err != nil {
		t.Fatal(err)
	}
	// Mutating the caller's declaration must not change either selector default.
	*source.Attributes["service_tier"].Default = "standard"
	source.CacheTTL.Default = 300
	usage := metering.Measurement{Scheme: "other", Version: 2, Complete: true, Items: []metering.Item{
		{Dimensions: map[string]string{"input": "2"}, Attributes: map[string]string{"extra": "no", "observed": "raw"}},
		{Dimensions: map[string]string{"input": "3"}, Attributes: map[string]string{"service_tier": "standard"}},
	}}
	// Compare content, not the randomized iteration order of attribute maps.
	before, _ := json.Marshal(usage, json.Deterministic(true))
	charge, cost, err := bound.Calculate(usage)
	after, _ := json.Marshal(usage, json.Deterministic(true))
	if err != nil || charge.Amount.RatString() != "14" || cost.Amount.RatString() != "5" || charge.Provisional || cost.Provisional || string(before) != string(after) {
		t.Fatalf("%+v %+v %v", charge, cost, err)
	}
	usage.CacheTTLSeconds = new(int64(300))
	usage.Complete = false
	charge, cost, err = bound.Calculate(usage)
	if err != nil || charge.Amount.RatString() != "9" || cost.Amount.RatString() != "5" || !charge.Provisional || !cost.Provisional {
		t.Fatal(charge, cost, err)
	}
	// Validate against the source even when neither price references a selector.
	plain, err := line.WithCharge(actual)
	if err != nil {
		t.Fatal(err)
	}
	for _, mutate := range []func(*metering.Measurement){
		func(u *metering.Measurement) { u.Scheme = "fixed" }, func(u *metering.Measurement) { u.Version = 1 },
		func(u *metering.Measurement) { u.CacheTTLSeconds = new(int64(60)) },
		func(u *metering.Measurement) { u.Items[0].Attributes["extra"] = "bad" },
		func(u *metering.Measurement) { u.Items[0].Attributes["unknown"] = "x" },
		func(u *metering.Measurement) { u.Items[0].Attributes[metering.TTLAttribute] = "300" },
		func(u *metering.Measurement) { u.Items[0].Dimensions["cpu"] = "10" },
	} {
		var invalid metering.Measurement
		if err := json.Unmarshal(before, &invalid); err != nil {
			t.Fatal(err)
		}
		mutate(&invalid)
		if a, b, err := plain.Calculate(invalid); err == nil || a.Amount != nil || b.Amount != nil {
			t.Fatal("invalid source generated a price", invalid)
		}
	}
}

func TestBindingRequiresSelectorsAcrossAllBands(t *testing.T) {
	spec, s := coveredPrice()
	spec.Tiering = &Tiering{Sum: []string{"input"}, Bands: []Band{{From: "100", Rates: spec.Rates}}}
	spec.Rates = []Rate{{Dimension: "input", Amount: "1", Per: "1"}}
	sale, err := Compile(spec, s)
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name, want string
		change     func(*metering.Scheme)
	}{
		{"observation is not a selector", "service_tier", func(s *metering.Scheme) { s.Attributes = nil; s.Observations = []string{"service_tier"} }},
		{"missing ttl", metering.TTLAttribute, func(s *metering.Scheme) { s.CacheTTL = nil }},
		{"extra ttl", "7200", func(s *metering.Scheme) { s.CacheTTL.Values = append(s.CacheTTL.Values, 7200) }},
		{"extra tier", "premium", func(s *metering.Scheme) {
			s.Attributes["service_tier"] = metering.Attribute{Values: []string{"premium"}, Default: new("premium")}
		}},
		{"same unit different dimension", "output", func(s *metering.Scheme) { s.Dimensions = []string{"output"} }},
		{"unknown cost dimension", "cache_read", func(s *metering.Scheme) { s.Dimensions = append(s.Dimensions, "cache_read") }},
		{"per request", "generation_requests", func(s *metering.Scheme) { s.Dimensions = []string{metering.GenerationRequests} }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			source := s.Canonical()
			source.ID = "other"
			tc.change(&source)
			if _, err := BindCost(source, sale); err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("cost: %v", err)
			}
			price := Spec{Key: "cost", Currency: "USD", Scheme: source.ID, Version: source.Version}
			for _, dim := range source.Dimensions {
				price.Rates = append(price.Rates, Rate{Dimension: dim, Amount: "1", Per: "1"})
			}
			cost, err := Compile(price, source)
			if err != nil {
				t.Fatal(err)
			}
			line, err := BindCost(source, cost)
			if err != nil {
				t.Fatal(err)
			}
			if _, err := line.WithCharge(sale); err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("sale: %v", err)
			}
		})
	}
}

func TestPrivateMetersRequireSameDefinition(t *testing.T) {
	s := metering.Scheme{ID: "vendor", Version: 1, Dimensions: []string{"credits"}}
	p, err := Compile(Spec{Key: "cost", Currency: "USD", Scheme: s.ID, Version: 1, Rates: []Rate{{Dimension: "credits", Amount: "2", Per: "1"}}}, s)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := BindCost(s, p); err != nil {
		t.Fatal(err)
	}
	s.ID = "another"
	if _, err := BindCost(s, p); err == nil {
		t.Fatal("assumed unit of private dimension")
	}
}
