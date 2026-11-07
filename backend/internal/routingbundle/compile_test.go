package routingbundle

import (
	"errors"
	"strings"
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

func testPrice() Price {
	return Price{Currency: "USD", Scheme: "tokens", Version: 1, Rates: []pricing.Rate{{Dimension: "input", Amount: "1", Per: "1000000"}}}
}

func fixture() Catalog {
	return Catalog{ID: 1,
		Models: []Model{
			{Key: "a", Enabled: true, Requestable: true, Pricing: testPrice()},
			{Key: "b", Enabled: true, Pricing: testPrice()},
			{Key: "c", Enabled: true, Pricing: testPrice()},
		},
		Channels:          []Channel{{Key: "openai", Platform: "openai", Enabled: true}, {Key: "claude", Platform: "claude", Enabled: true}},
		Targets:           []Target{{Key: "primary", Enabled: true, Model: "b", Channel: "openai", UpstreamModel: "upstream-b", Protocol: "protocol-a"}, {Key: "backup", Enabled: true, Model: "c", Channel: "claude", UpstreamModel: "upstream-c", Protocol: "protocol-b"}},
		AuthorizedTargets: []string{"primary", "backup"}, DSL: []byte(`{"version":1,"unmatched":"reject","rules":[{"id":"r","when":{"models":["a"]},"map_to":"b","use_mapped_model":true,"targets":[{"ref":"backup","priority":1},{"ref":"primary","priority":2,"protocol":"auto"}]}]}`),
	}
}

func TestMappingAndFallbackIdentity(t *testing.T) {
	c := fixture()
	s, err := Compile(c, testValidation{})
	if err != nil {
		t.Fatal(err)
	}
	p, err := s.Resolve(Request{Model: "a"})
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
	p2, _ := s.Resolve(Request{Model: "a"})
	if p2.Candidates[0].UpstreamModel != "upstream-b" {
		t.Fatal("snapshot leaked mutable candidates")
	}
}

func TestUnsupportedPricingFactsProduceNoSettlement(t *testing.T) {
	s, err := Compile(fixture(), testValidation{})
	if err != nil {
		t.Fatal(err)
	}
	p, err := s.Resolve(Request{Model: "a"})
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
		func(c *Catalog) { c.Models[0].Pricing = Price{} },
		func(c *Catalog) {
			c.Targets[0].ActualPricing = &Price{Currency: "USD", Scheme: "other", Version: 1, Rates: []pricing.Rate{{Dimension: "input", Amount: "1", Per: "1"}}}
		},
		func(c *Catalog) { c.AuthorizedTargets = []string{"backup"} },
		func(c *Catalog) { c.Channels[0].AllowedProtocols = []protocol.ID{} },
		func(c *Catalog) { c.DSL = []byte(`{"version":1,"unmatched":"reject","unknown":true}`) },
		func(c *Catalog) {
			c.DSL = []byte(`{"version":1,"unmatched":"reject","rules":[{"id":"r","when":{},"targets":[]}]}`)
		},
	} {
		c := fixture()
		mutate(&c)
		if _, err := Compile(c, testValidation{}); err == nil {
			t.Fatal("invalid bundle accepted")
		}
	}
}

func TestModelIdentityIsCanonical(t *testing.T) {
	for name, mutate := range map[string]func(*Catalog){
		"model key": func(c *Catalog) { c.Models[0].Key = "A" },
		"target reference": func(c *Catalog) {
			c.Targets[0].Model = "B"
		},
		"rule filter": func(c *Catalog) {
			c.DSL = []byte(`{"version":1,"unmatched":"reject","rules":[{"id":"r","when":{"models":["A"]},"targets":[{"ref":"primary","priority":1}]}]}`)
		},
		"model prefix": func(c *Catalog) {
			c.DSL = []byte(`{"version":1,"unmatched":"reject","rules":[{"id":"r","when":{"model_prefixes":["GPT-"]},"targets":[{"ref":"primary","priority":1}]}]}`)
		},
		"model suffix": func(c *Catalog) {
			c.DSL = []byte(`{"version":1,"unmatched":"reject","rules":[{"id":"r","when":{"model_suffixes":["-MINI"]},"targets":[{"ref":"primary","priority":1}]}]}`)
		},
		"mapped model": func(c *Catalog) {
			c.DSL = []byte(`{"version":1,"unmatched":"reject","rules":[{"id":"r","map_to":"B","targets":[{"ref":"primary","priority":1}]}]}`)
		},
	} {
		t.Run(name, func(t *testing.T) {
			c := fixture()
			mutate(&c)
			_, err := Compile(c, testValidation{})
			if err == nil || !strings.Contains(err.Error(), "lower-case") {
				t.Fatalf("non-canonical model reference accepted: %v", err)
			}
		})
	}
}

func TestResolveNormalizesRequestedModel(t *testing.T) {
	s, err := Compile(fixture(), testValidation{})
	if err != nil {
		t.Fatal(err)
	}
	p, err := s.Resolve(Request{Model: "  A  "})
	if err != nil {
		t.Fatal(err)
	}
	if p.RequestedModel != "a" || p.EffectiveModel != "b" {
		t.Fatalf("request was not canonicalized: %+v", p)
	}
}

func TestCatchAllSkipsUnattachedModels(t *testing.T) {
	c := fixture()
	c.Models[1].Requestable = true
	c.DSL = []byte(`{"version":1,"unmatched":"reject","rules":[{"id":"all"}]}`)
	s, err := Compile(c, testValidation{})
	if err != nil {
		t.Fatal(err)
	}
	// model a has no target; b and c each have one.
	if _, err := s.Resolve(Request{Model: "a"}); !errors.Is(err, ErrDenied) {
		t.Fatalf("unattached model resolved: %v", err)
	}
	p, err := s.Resolve(Request{Model: "b"})
	if err != nil || len(p.Candidates) != 1 || p.Candidates[0].TargetKey != "primary" {
		t.Fatalf("attached model did not resolve: %+v %v", p, err)
	}
}

func TestUnmatchedAutoSkipsUnattachedModels(t *testing.T) {
	c := fixture()
	c.Models[2].Requestable = true
	c.DSL = []byte(`{"version":1,"unmatched":"auto","rules":[]}`)
	s, err := Compile(c, testValidation{})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.Resolve(Request{Model: "a"}); !errors.Is(err, ErrDenied) {
		t.Fatalf("unattached model resolved: %v", err)
	}
	if _, err := s.Resolve(Request{Model: "c"}); err != nil {
		t.Fatalf("attached model did not resolve: %v", err)
	}
}

func TestCatchAllWithNoTargetsCompiles(t *testing.T) {
	c := fixture()
	c.Targets = nil
	c.AuthorizedTargets = nil
	c.DSL = []byte(`{"version":1,"unmatched":"reject","rules":[{"id":"all"}]}`)
	s, err := Compile(c, testValidation{})
	if err != nil {
		t.Fatalf("catalog with no attached targets must compile: %v", err)
	}
	if _, err := s.Resolve(Request{Model: "a"}); !errors.Is(err, ErrDenied) {
		t.Fatalf("unattached catalog resolved traffic: %v", err)
	}
}

func TestExplicitModelMustBeAttached(t *testing.T) {
	c := fixture()
	c.DSL = []byte(`{"version":1,"unmatched":"reject","rules":[{"id":"only-a","when":{"models":["a"]}}]}`)
	if _, err := Compile(c, testValidation{}); err == nil || !strings.Contains(err.Error(), "no authorized target") {
		t.Fatalf("explicit unattached model accepted: %v", err)
	}
}

func TestRuntimeDoesNotMixBundles(t *testing.T) {
	r := &Runtime{}
	if _, err := r.CaptureGroup(1, 0); !errors.Is(err, ErrNotReady) {
		t.Fatal(err)
	}
	s1, err := Compile(fixture(), testValidation{})
	if err != nil {
		t.Fatal(err)
	}
	if err := r.Replace(map[int64]*Snapshot{1: s1}, []GroupBinding{{GroupID: 1, BundleID: 1, Revision: 1}}); err != nil {
		t.Fatal(err)
	}
	old, _ := r.CaptureGroup(1, 1)
	c := fixture()
	c.ID = 2
	s2, err := Compile(c, testValidation{})
	if err != nil {
		t.Fatal(err)
	}
	if err := r.Replace(map[int64]*Snapshot{1: s1, 2: s2}, []GroupBinding{{GroupID: 1, BundleID: 2, Revision: 2}, {GroupID: 2, BundleID: 1, Revision: 1}}); err != nil {
		t.Fatal(err)
	}
	if old.ID() != 1 {
		t.Fatal("in-flight snapshot changed")
	}
	if _, err := r.CaptureGroup(1, 1); !errors.Is(err, ErrNotReady) {
		t.Fatal("wrong bundle admitted")
	}
	if err := r.Replace(map[int64]*Snapshot{1: s1}, []GroupBinding{{GroupID: 1, BundleID: 2, Revision: 1}}); err == nil {
		t.Fatal("stale activation accepted")
	}
}
