package routingbundle

import (
	"strings"
	"testing"

	"github.com/DevilGenius/airgate-core/internal/bridge"
	"github.com/DevilGenius/airgate-core/internal/pricing"
	"github.com/DevilGenius/airgate-sdk/execution"
	"github.com/DevilGenius/airgate-sdk/metering"
	"github.com/DevilGenius/airgate-sdk/protocol"
	"github.com/DevilGenius/airgate-sdk/protocol/generation"
)

func automaticFixture(t *testing.T) (Catalog, *Discovery) {
	t.Helper()
	prices := func(amount string) Price {
		p := Price{Currency: "USD"}
		for _, dim := range metering.TokenDimensions() {
			p.Rates = append(p.Rates, pricing.Rate{Dimension: dim, Amount: amount, Per: "1"})
		}
		return p
	}
	c := Catalog{ID: 1, Models: []Model{{Key: "retail", Enabled: true, Pricing: prices("3")}, {Key: "upstream", Enabled: true, Pricing: prices("1")}}, Requests: []RequestModel{{Key: "retail", Layers: []RouteLayer{{MaxAttempts: 3}}}}}
	desc := map[string]execution.Description{}
	for _, id := range []protocol.ID{"messages", "responses"} {
		s := generation.TokenMeter(id)
		platform := "provider-" + string(id)
		e := execution.Endpoint{Interface: protocol.Interface{Protocol: id, Operation: "generate", Transport: "http"}, HTTPPaths: generation.HTTPPaths(id), MeterScheme: s.ID, MeterVersion: s.Version}
		desc[platform] = execution.Description{MeterSchemes: []metering.Scheme{s}, Templates: []execution.Template{{ID: "api_key", AccountType: "apikey", Interfaces: []execution.Endpoint{e}}}}
		c.Requests[0].Layers[0].Routes = append(c.Requests[0].Layers[0].Routes, Route{Key: platform, Platform: platform, Pool: "default", ExecutionTemplate: "api_key", Model: "upstream", UpstreamModel: "wire"})
	}
	d, err := NewDiscovery(desc)
	if err != nil {
		t.Fatal(err)
	}
	return c, d
}

func TestAutoMetersFollowIngressAndPhysicalTarget(t *testing.T) {
	c, d := automaticFixture(t)
	s, artifact, err := compileArtifact(c, d)
	if err != nil {
		t.Fatal(err)
	}
	for path, id := range bridge.StandardPaths() {
		want := "openai.api.tokens"
		switch id {
		case "messages":
			want = "claude.messages.tokens"
		case "gemini":
			want = "google.gemini.tokens"
		}
		p, e := s.Resolve(Request{Model: "retail", Path: path, Method: "POST", Protocol: id, Operation: "generate"})
		if e != nil || len(p.Candidates) != 2 || p.ChargeMeter() != want || artifact.Plan["retail"].ChargeMeters[id] != want {
			t.Fatalf("%s: %s, %v", path, p.ChargeMeter(), e)
		}
		for i, b := range p.Candidates {
			actual := []string{"claude.messages.tokens", "openai.api.tokens"}[i]
			if b.CostMeter() != actual {
				t.Fatal(b.CostMeter())
			}
			item := metering.Item{Dimensions: map[string]string{"input": "1", "output": "2", "cache_read": "3", "cache_write": "4"}}
			usage := metering.Measurement{Scheme: actual, Version: 1, Complete: true, Items: []metering.Item{item}}
			if i == 0 {
				usage.CacheTTLSeconds = new(int64(3600))
			} else {
				// Media observations must not change either price, even when
				// the ingress uses a different token scheme.
				usage.Items[0].Dimensions[metering.OutputImages] = "1"
				usage.Items[0].Attributes = map[string]string{
					"service_tier": "priority", metering.InputImageTokens: "3",
					"image_size": "1024x1024",
				}
			}
			cost, err := p.Calculate(i, usage)
			if err != nil || cost.Charge.MeterScheme != want || cost.Actual.MeterScheme != actual || cost.Charge.Amount.RatString() != "30" || cost.Actual.Amount.RatString() != "10" {
				t.Fatal(path, cost, err)
			}
		}
	}
	if _, err := s.Resolve(Request{Model: "retail"}); err == nil {
		t.Fatal("guessed an ingress meter")
	}
	if c.Models[0].Pricing.Scheme != "" || c.Models[1].Pricing.Scheme != "" {
		t.Fatal("mutated card")
	}
}

func TestClaudeSaleOnOpenAIExecution(t *testing.T) {
	c, d := automaticFixture(t)
	sale := &c.Models[0].Pricing
	sale.Scheme, sale.Version = generation.MessagesTokens, 1
	for i, rate := range sale.Rates {
		if rate.Dimension == "cache_write" {
			sale.Rates[i].When = map[string]string{metering.TTLAttribute: "300"}
		}
	}
	sale.Rates = append(sale.Rates, pricing.Rate{Dimension: "cache_write", Amount: "8", Per: "1", When: map[string]string{metering.TTLAttribute: "3600"}})
	s, err := Compile(c, d)
	if err != nil {
		t.Fatal(err)
	}
	p, err := s.Resolve(Request{Model: "retail", Protocol: "messages"})
	if err != nil {
		t.Fatal(err)
	}
	usage := metering.Measurement{Scheme: generation.ChatTokens, Version: 1, Complete: true, Items: []metering.Item{
		{Dimensions: map[string]string{"input": "1", "output": "2", "cache_read": "3", "cache_write": "4"}},
	}}
	cost, err := p.Calculate(1, usage)
	if err != nil || cost.Charge.Amount.RatString() != "30" || cost.Actual.Amount.RatString() != "10" {
		t.Fatal(cost, err)
	}
	usage.CacheTTLSeconds = new(int64(3600))
	if _, err := p.Calculate(1, usage); err == nil {
		t.Fatal("accepted undeclared TTL from OpenAI")
	}
	usage.Scheme = generation.MessagesTokens
	cost, err = p.Calculate(0, usage)
	if err != nil || cost.Charge.Amount.RatString() != "50" {
		t.Fatal(cost, err)
	}
}

func TestAutoMeterCannotMaskDefinitionConflictOnSharedCard(t *testing.T) {
	c, d := automaticFixture(t)
	c.Requests[0].PriceModel = "upstream"
	key := schemeKey(generation.ChatTokens, 1)
	changed := d.schemes[key]
	changed.Observations = append(changed.Observations, "drift")
	d.schemes[key] = changed
	if _, err := Compile(c, d); err == nil || !strings.Contains(err.Error(), "conflicting definitions") {
		t.Fatalf("expected meter conflict, got %v", err)
	}
}

func TestManualMeterOverridesAreIndependent(t *testing.T) {
	c, d := automaticFixture(t)
	manual := c.Models[0].Pricing
	manual.Scheme = generation.MessagesTokens
	manual.Version = 1
	c.Requests[0].Pricing = &manual
	cost := c.Models[1].Pricing
	cost.Scheme = generation.ChatTokens
	cost.Version = 1
	c.Requests[0].Layers[0].Routes[0].ActualPricing = &cost
	s, err := Compile(c, d)
	if err != nil {
		t.Fatal(err)
	}
	for _, id := range []protocol.ID{"chat", "messages", "responses", "gemini"} {
		p, err := s.Resolve(Request{Model: "retail", Protocol: id})
		if err != nil || p.ChargeMeter() != manual.Scheme || p.Candidates[0].CostMeter() != cost.Scheme {
			t.Fatal(p, err)
		}
		if _, err := p.Calculate(0, metering.Measurement{Scheme: cost.Scheme, Version: 1, Items: []metering.Item{{Dimensions: map[string]string{"input": "4"}}}}); err == nil {
			t.Fatal("accepted manual card as physical meter")
		}
	}
}

func TestAutomaticCostUsesEndpointEvenForNonTokenMessages(t *testing.T) {
	c, _ := automaticFixture(t)
	c.Requests[0].Layers[0].Routes = c.Requests[0].Layers[0].Routes[:1]
	source := metering.Scheme{ID: "kiro.generation.requests", Version: 1, Dimensions: []string{metering.GenerationRequests}}
	d, err := NewDiscovery(map[string]execution.Description{c.Requests[0].Layers[0].Routes[0].Platform: {MeterSchemes: []metering.Scheme{source}, Templates: []execution.Template{{ID: "api_key", AccountType: "apikey", Interfaces: []execution.Endpoint{{Interface: protocol.Interface{Protocol: "messages", Operation: "generate", Transport: "http"}, MeterScheme: source.ID, MeterVersion: 1}}}}}})
	if err != nil {
		t.Fatal(err)
	}
	c.Models[1].Pricing.Rates = []pricing.Rate{{Dimension: metering.GenerationRequests, Amount: "0.02", Per: "1"}}
	if _, err := Compile(c, d); err == nil || !strings.Contains(err.Error(), metering.GenerationRequests) {
		t.Fatalf("mixed tokens and requests: %v", err)
	}
	p := c.Models[1].Pricing
	p.Scheme = source.ID
	p.Version = 1
	c.Requests[0].Pricing = &p
	shot, err := Compile(c, d)
	if err != nil {
		t.Fatal(err)
	}
	plan, err := shot.Resolve(Request{Model: "retail", Protocol: "messages"})
	if err != nil || plan.Candidates[0].CostMeter() != source.ID || plan.ChargeMeter() != source.ID {
		t.Fatal(plan, err)
	}
}

func TestAutoMeterNormalization(t *testing.T) {
	c, err := DecodeCatalog([]byte(`{"models":[{"key":"a","pricing":{}}],"requests":[{"pricing":{},"layers":[{"routes":[{"actual_pricing":{"meter_scheme":"auto"}}]}]}]}`))
	if err != nil {
		t.Fatal(err)
	}
	for _, p := range []Price{c.Models[0].Pricing, *c.Requests[0].Layers[0].Routes[0].ActualPricing, *c.Requests[0].Pricing} {
		if p.Scheme != "auto" || p.Version != 1 {
			t.Fatal(p)
		}
	}
	for _, input := range []string{`{"meter_scheme":"auto","meter_scheme_version":2}`, `{"meter_scheme_version":1}`, `{"meter_scheme":"missing-version"}`} {
		if _, err := DecodeCatalog([]byte(`{"requests":[{"layers":[],"pricing":` + input + `}]}`)); err == nil {
			t.Fatal(input)
		}
	}
}
