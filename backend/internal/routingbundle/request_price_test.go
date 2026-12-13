package routingbundle

import (
	"strings"
	"testing"

	"github.com/DevilGenius/airgate-core/internal/pricing"
	"github.com/DevilGenius/airgate-sdk/metering"
)

func TestRequestSalePriceIndependentOfExecution(t *testing.T) {
	c, v := domainFixture()
	// Same target, three independently priced requests, including a contract
	// pool. The sale-only model has no line and is not an execution candidate.
	c.Models[0].Enabled = false
	c.Models[1].Pricing.Rates[0].Amount = "7"
	c.Requests[0].Layers[1].Routes[0].ActualPricing = nil
	c.Requests[0].Layers[0].Routes[0].Verified = true
	c.Requests[0].Layers[1].Routes[0].Verified = true
	c.Contracts = []Contract{{Key: "pool", Verified: true}}
	custom := testPrice()
	custom.Rates = []pricing.Rate{{Dimension: "input", Amount: "4", Per: "1", When: map[string]string{"service_tier": "standard"}}, {Dimension: "input", Amount: "9", Per: "1", When: map[string]string{"service_tier": "priority"}}}
	c.Requests = append(c.Requests, RequestModel{Key: "alias", PriceModel: "b", Contract: "pool", Layers: sameLayer(c)}, RequestModel{Key: "custom", Pricing: &custom, Layers: []RouteLayer{c.Requests[0].Layers[1], c.Requests[0].Layers[0]}})
	s, artifact, err := compileArtifact(c, v)
	if err != nil {
		t.Fatal(err)
	}
	custom.Rates[1].Amount = "100"
	c.Models[0].Pricing.Rates[0].Amount = "100"
	for _, tc := range []struct{ request, key, want string }{{"a", "model:a", "15"}, {"alias", "model:b", "21"}, {"custom", "request:custom", "27"}} {
		plan, err := s.Resolve(Request{Model: tc.request})
		if err != nil || len(plan.Candidates) != 2 || plan.ChargePriceKey() != tc.key || artifact.Plan[tc.request].ChargePrice != tc.key || artifact.PriceSchemas[tc.key] == "" {
			t.Fatal(tc, plan, err)
		}
		for i, candidate := range plan.Candidates {
			for _, complete := range []bool{true, false} {
				u := metering.Measurement{Scheme: "tokens", Version: 1, Complete: complete, Items: []metering.Item{{Dimensions: map[string]string{"input": "3"}, Attributes: map[string]string{"service_tier": "priority"}}}}
				cost, err := plan.Calculate(i, u)
				if err != nil || cost.Charge.PriceKey != tc.key || cost.Charge.DimensionCosts["input"].RatString() != tc.want || cost.Charge.Provisional == complete {
					t.Fatal(tc, cost, err)
				}
				key, want := "model:c", "15"
				if candidate.RouteID == "primary" {
					key, want = "route:"+tc.request+":primary", "6"
				}
				if cost.Actual.PriceKey != key || cost.Actual.Amount.RatString() != want {
					t.Fatal(tc, cost.Actual)
				}
			}
		}
	}
}

func TestCrossMeterPriceFollowsPhysicalCandidate(t *testing.T) {
	c := fixture()
	c.Models[2].Pricing.Scheme = "second"
	c.Models[2].Pricing.Rates[0].Amount = "3"
	c.Models[0].Pricing.Tiering = &pricing.Tiering{Sum: []string{"input"}, Bands: []pricing.Band{{From: "10", Rates: []pricing.Rate{{Dimension: "input", Amount: "5", Per: "1000000"}}}}}
	// A price override also consumes the physical meter, not the registered
	// model's card. Here all three names differ and the counters match.
	override := testPrice()
	override.Scheme = "third"
	override.Rates[0].Amount = "7"
	c.Requests[0].Layers[1].Routes[0].ActualPricing = &override
	s, art, err := compileArtifact(c, priceValidation{})
	if err != nil {
		t.Fatal(err)
	}
	plan, err := s.Resolve(Request{Model: "a"})
	if err != nil || len(plan.Candidates) != 2 {
		t.Fatal(plan, err)
	}
	for i, scheme := range []string{"tokens", "second"} {
		u := metering.Measurement{Scheme: scheme, Version: 1, Complete: true, Items: []metering.Item{{Dimensions: map[string]string{"input": "1000000"}}}}
		cost, err := plan.Calculate(i, u)
		if err != nil || cost.Charge.Amount.RatString() != "5" || cost.Actual.Amount.RatString() != []string{"1", "7"}[i] {
			t.Fatal(i, cost, err)
		}
		if _, err := plan.Calculate(1-i, u); err == nil {
			t.Fatal("accepted other candidate's measurement")
		}
	}
	candidate := art.Plan["a"].Candidates[1]
	if candidate.ActualPrice != "route:a:backup" || candidate.ExecutionMeter != art.PriceSchemas["model:c"] || candidate.ExecutionMeter == art.PriceSchemas["route:a:backup"] {
		t.Fatal(candidate)
	}
}

func TestRequestSalePriceMustResolveAtPublication(t *testing.T) {
	for _, tc := range []struct {
		name   string
		change func(*Catalog)
		want   string
	}{
		{"missing alias price", func(c *Catalog) { c.Requests[0].Key = "alias" }, "price_model"},
		{"missing reference", func(c *Catalog) { c.Requests[0].PriceModel = "missing" }, "missing"},
		{"two sources", func(c *Catalog) { c.Requests[0].PriceModel = "a"; p := testPrice(); c.Requests[0].Pricing = &p }, "only one"},
		{"wrong currency", func(c *Catalog) { c.Models[0].Pricing.Currency = "EUR" }, "USD"},
		{"missing rates", func(c *Catalog) { p := testPrice(); p.Rates = nil; c.Requests[0].Pricing = &p }, "pricing"},
		{"incompatible fallback", func(c *Catalog) {
			c.Models[2].Pricing.Scheme = "requests"
			c.Models[2].Pricing.Rates[0].Dimension = metering.GenerationRequests
		}, "route backup"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c := fixture()
			tc.change(&c)
			if _, err := Compile(c, priceValidation{}); err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatal(err)
			}
		})
	}
}

type priceValidation struct{}

func (priceValidation) MeterScheme(id string, version int) (metering.Scheme, error) {
	dimension := "input"
	if id == "requests" {
		dimension = metering.GenerationRequests
	}
	return metering.Scheme{ID: id, Version: version, Dimensions: []string{dimension}}, nil
}
func (v priceValidation) ResolveBinding(_ Route, m Model) (ExecutionProfile, metering.Scheme, error) {
	s, err := v.MeterScheme(m.Pricing.Scheme, m.Pricing.Version)
	return ExecutionProfile{Signature: "test", AccountType: "apikey"}, s, err
}
