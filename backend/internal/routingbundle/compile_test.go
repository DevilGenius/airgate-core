package routingbundle

import (
	"errors"
	"testing"

	"github.com/DevilGenius/airgate-sdk/metering"
	"github.com/DevilGenius/airgate-sdk/pricing"
	"github.com/DevilGenius/airgate-sdk/protocol"
)

type testValidation struct{}

func (testValidation) ResolveExecution(Target, Channel, Model, protocol.ID) (ExecutionProfile, error) {
	return ExecutionProfile{Signature: "fixture-contract"}, nil
}

func (testValidation) MeterScheme(string, int) (metering.Scheme, error) {
	return testMeterScheme(), nil
}
func (testValidation) ValidateBinding(Target, Channel, Model, protocol.ID) (metering.Scheme, error) {
	return testMeterScheme(), nil
}
func testMeterScheme() metering.Scheme {
	return metering.Scheme{ID: "tokens", Version: 1, Dimensions: []string{"input"}}
}

func fixture() Catalog {
	return Catalog{ID: 1,
		Prices:   []pricing.Spec{{Key: "p", Currency: "USD", Scheme: "tokens", Version: 1, Rates: []pricing.Rate{{Dimension: "input", Amount: "1", Per: "1000000"}}}},
		Models:   []Model{{Key: "a", Enabled: true, Requestable: true, ChargePrice: "p"}, {Key: "b", Enabled: true, ChargePrice: "p"}, {Key: "c", Enabled: true, ChargePrice: "p"}},
		Channels: []Channel{{Key: "openai", Platform: "openai", Enabled: true}, {Key: "claude", Platform: "claude", Enabled: true}},
		Targets:  []Target{{Key: "primary", Enabled: true, Model: "b", Channel: "openai", UpstreamModel: "upstream-b", Protocol: "protocol-a", ActualPrice: "p"}, {Key: "backup", Enabled: true, Model: "c", Channel: "claude", UpstreamModel: "upstream-c", Protocol: "protocol-b", ActualPrice: "p"}},
		Groups:   []Group{{ID: 1, AuthorizedTargets: []string{"primary", "backup"}, DSL: []byte(`{"version":2,"unmatched":"reject","rules":[{"id":"r","when":{"models":["a"]},"map_to":"b","use_mapped_model":true,"targets":[{"ref":"backup","priority":1},{"ref":"primary","priority":2,"protocol":"auto"}]}]}`)}},
	}
}

func TestMappingAndFallbackIdentity(t *testing.T) {
	c := fixture()
	s, err := Compile(c, testValidation{})
	if err != nil {
		t.Fatal(err)
	}
	p, err := s.Resolve(1, Request{Model: "a"})
	if err != nil {
		t.Fatal(err)
	}
	if p.EffectiveModel != "b" || p.RequestedModel != "a" || p.Candidates[0].Protocol != "auto" || p.Candidates[1].RegisteredModel != "c" {
		t.Fatalf("bad plan: %+v", p)
	}
	cost, err := p.Calculate(1, metering.Measurement{Scheme: "tokens", Version: 1, Complete: true, Items: []metering.Item{{Dimensions: map[string]string{"input": "100"}}}})
	if err != nil || cost.EffectiveModel != "b" || cost.TargetKey != "backup" {
		t.Fatalf("fallback changed identity: %+v %v", cost, err)
	}
	p.Candidates[0].UpstreamModel = "corrupted"
	p2, _ := s.Resolve(1, Request{Model: "a"})
	if p2.Candidates[0].UpstreamModel != "upstream-b" {
		t.Fatal("snapshot leaked mutable candidates")
	}
}

func TestUnsupportedPricingFactsProduceNoSettlement(t *testing.T) {
	s, err := Compile(fixture(), testValidation{})
	if err != nil {
		t.Fatal(err)
	}
	p, err := s.Resolve(1, Request{Model: "a"})
	if err != nil {
		t.Fatal(err)
	}
	ttl := int64(300)
	for _, tc := range []struct {
		usage metering.Measurement
		want  error
	}{
		{metering.Measurement{Scheme: "tokens", Version: 1, Complete: true,
			Items: []metering.Item{{Dimensions: map[string]string{"input": "100"}, Attributes: map[string]string{"service_tier": "priority"}}}}, pricing.ErrUnsupportedAttributes},
		{metering.Measurement{Scheme: "tokens", Version: 1, Complete: true, CacheTTLSeconds: &ttl,
			Items: []metering.Item{{Dimensions: map[string]string{"input": "100"}}}}, pricing.ErrUnsupportedCacheTTL},
	} {
		cost, err := p.Calculate(0, tc.usage)
		if !errors.Is(err, tc.want) || cost.Actual.Amount != nil || cost.Charge.Amount != nil {
			t.Fatalf("unsupported usage produced settlement: %+v, error: %v", cost, err)
		}
	}
}

func TestCompileFailsClosed(t *testing.T) {
	for _, mutate := range []func(*Catalog){
		func(c *Catalog) { c.Targets[0].ActualPrice = "missing" },
		func(c *Catalog) { c.Groups[0].AuthorizedTargets = []string{"backup"} },
		func(c *Catalog) { c.Channels[0].AllowedProtocols = []protocol.ID{} },
		func(c *Catalog) { c.Groups[0].DSL = []byte(`{"version":2,"unmatched":"reject","unknown":true}`) },
		func(c *Catalog) {
			c.Groups[0].DSL = []byte(`{"version":2,"unmatched":"reject","rules":[{"id":"r","when":{},"targets":[]}]}`)
		},
	} {
		c := fixture()
		mutate(&c)
		if _, err := Compile(c, testValidation{}); err == nil {
			t.Fatal("invalid bundle accepted")
		}
	}
}

func TestRuntimeDoesNotMixBundles(t *testing.T) {
	r := &Runtime{}
	if _, err := r.Capture(0); !errors.Is(err, ErrNotReady) {
		t.Fatal(err)
	}
	s1, err := Compile(fixture(), testValidation{})
	if err != nil {
		t.Fatal(err)
	}
	if err := r.Activate(1, s1); err != nil {
		t.Fatal(err)
	}
	old, _ := r.Capture(1)
	c := fixture()
	c.ID = 2
	s2, err := Compile(c, testValidation{})
	if err != nil {
		t.Fatal(err)
	}
	if err := r.Activate(2, s2); err != nil {
		t.Fatal(err)
	}
	if old.ID() != 1 {
		t.Fatal("in-flight snapshot changed")
	}
	if _, err := r.Capture(1); !errors.Is(err, ErrNotReady) {
		t.Fatal("wrong bundle admitted")
	}
	if err := r.Activate(1, s1); err == nil {
		t.Fatal("stale activation accepted")
	}
}
