package routingbundle

import (
	"errors"
	"testing"

	"github.com/DevilGenius/airgate-core/internal/pricing"
	"github.com/DevilGenius/airgate-sdk/metering"
)

type schemaValidation struct {
	schema  metering.Scheme
	binding *metering.Scheme
}

func TestTieredPriceSurvivesArtifactAndPricesBothIdentities(t *testing.T) {
	c := fixture()
	c.Models[0].Pricing.Tiering = &pricing.Tiering{Sum: []string{"input"}, Bands: []pricing.Band{{From: "272000", Rates: []pricing.Rate{{Dimension: "input", Amount: "2", Per: "1000000"}}}}}
	store := &memoryPublication{catalog: c, state: "draft"}
	publisher := &Publisher{Store: store, Validation: testValidation{}, Runtime: &Runtime{}}
	if err := prepareTestArtifact(publisher, store); err != nil {
		t.Fatal(err)
	}
	s, err := Verify(c, store.artifact, testValidation{})
	if err != nil {
		t.Fatal(err)
	}
	plan, err := s.Resolve(Request{Model: "a"})
	if err != nil {
		t.Fatal(err)
	}
	cost, err := plan.Calculate(0, metering.Measurement{Scheme: "tokens", Version: 1, Complete: true, Items: []metering.Item{{Dimensions: map[string]string{"input": "272000"}}}})
	if err != nil {
		t.Fatal(err)
	}
	if cost.Actual.Amount.RatString() != "34/125" || cost.Charge.Amount.RatString() != "68/125" {
		t.Fatal("tiered prices not applied")
	}
	c.Models[0].Pricing.Tiering.Bands[0].From = "300000"
	if _, err := Verify(c, store.artifact, testValidation{}); err == nil {
		t.Fatal("tier modification bypassed artifact validation")
	}
}

func (v schemaValidation) MeterScheme(string, int) (metering.Scheme, error) { return v.schema, nil }
func (v schemaValidation) ResolveBinding(Route, Model) (ExecutionProfile, metering.Scheme, error) {
	profile := ExecutionProfile{Signature: "fixture-contract", AccountType: "apikey"}
	if v.binding != nil {
		return profile, *v.binding, nil
	}
	return profile, v.schema, nil
}

func domainFixture() (Catalog, schemaValidation) {
	c := fixture()
	s := testMeterScheme()
	standard := "standard"
	s.Attributes = map[string]metering.Attribute{"service_tier": {Values: []string{"standard", "priority"}, Default: &standard}}
	actual := Price{Currency: "USD", Scheme: "tokens", Version: 1, Rates: []pricing.Rate{
		{Dimension: "input", Amount: "1", Per: "1", When: map[string]string{"service_tier": "standard"}},
		{Dimension: "input", Amount: "2", Per: "1", When: map[string]string{"service_tier": "priority"}},
	}}
	for i := range c.Requests[0].Layers {
		price := actual
		c.Requests[0].Layers[i].Routes[0].ActualPricing = &price
	}
	for i := range c.Models {
		c.Models[i].Pricing.Rates = []pricing.Rate{{Dimension: "input", Amount: "5", Per: "1"}}
	}
	return c, schemaValidation{schema: s}
}

func TestBothPricePlansHaveTotalCoverage(t *testing.T) {
	c, v := domainFixture()
	s, err := Compile(c, v)
	if err != nil {
		t.Fatal(err)
	}
	p, err := s.Resolve(Request{Model: "a"})
	if err != nil {
		t.Fatal(err)
	}
	for i := range p.Candidates {
		cost, err := p.Calculate(i, metering.Measurement{Scheme: "tokens", Version: 1, Complete: true, Items: []metering.Item{{Dimensions: map[string]string{"input": "3"}, Attributes: map[string]string{"service_tier": "priority"}}}})
		if err != nil {
			t.Fatal(err)
		}
		if cost.Actual.Amount.RatString() != "6" || cost.Charge.Amount.RatString() != "15" {
			t.Fatal("price identities mixed")
		}
	}
	for _, index := range []int{0, 1} {
		c, v := domainFixture()
		partial := []pricing.Rate{{Dimension: "input", Amount: "1", Per: "1", When: map[string]string{"service_tier": "standard"}}}
		if index == 0 {
			c.Requests[0].Layers[0].Routes[0].ActualPricing.Rates = partial
		} else {
			c.Models[0].Pricing.Rates = partial
		}
		if _, err := Compile(c, v); err == nil {
			t.Fatalf("price %d has uncovered domain", index)
		}
	}
}

func TestCurrentMeteringContractRequiresFullPriceCoverage(t *testing.T) {
	c, v := domainFixture()
	wrong := testMeterScheme()
	v.binding = &wrong
	if _, err := Compile(c, v); err == nil {
		t.Fatal("executor schema mismatch accepted")
	}
	v.binding = nil
	store := &memoryPublication{catalog: c, state: "draft"}
	p := &Publisher{Store: store, Validation: v, Runtime: &Runtime{}}
	if err := prepareTestArtifact(p, store); err != nil {
		t.Fatal(err)
	}
	// A new observation is valid. A new billable dimension without a rate is not.
	v.schema.Observations = []string{"new_observation"}
	if next, err := Verify(c, store.artifact, v); err != nil || next.digest == store.artifact.ArtifactDigest {
		t.Fatal("observation change not compiled", err)
	}
	v.schema.Dimensions = append(v.schema.Dimensions, "output")
	if _, err := Verify(c, store.artifact, v); err == nil {
		t.Fatal("unpriced usage accepted")
	}
}

func TestCoverageFailureDoesNotPrepareOrActivate(t *testing.T) {
	c, v := domainFixture()
	c.Requests[0].Layers[0].Routes[0].ActualPricing.Rates = c.Requests[0].Layers[0].Routes[0].ActualPricing.Rates[:1]
	store := &memoryPublication{catalog: c, state: "draft"}
	r := &Runtime{}
	p := &Publisher{Store: store, Validation: v, Runtime: r}
	if err := prepareTestArtifact(p, store); err == nil {
		t.Fatal("incomplete coverage prepared")
	}
	if store.state != "draft" || len(store.bindings) != 0 {
		t.Fatal("failed compile changed active")
	}
	if _, err := r.CaptureGroup(1, 0); !errors.Is(err, ErrNotReady) {
		t.Fatal("invalid snapshot activated")
	}
}
