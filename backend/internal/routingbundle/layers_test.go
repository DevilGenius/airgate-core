package routingbundle

import (
	"os"
	"testing"

	"github.com/DevilGenius/airgate-sdk/execution"
	"github.com/DevilGenius/airgate-sdk/metering"
	"github.com/DevilGenius/airgate-sdk/protocol"
	"github.com/DevilGenius/airgate-sdk/protocol/generation"
)

func TestDocumentedAstraRoutes(t *testing.T) {
	raw, err := os.ReadFile("../../../docs/examples/coding-bundle.json")
	if err != nil {
		t.Fatal(err)
	}
	c, err := DecodeCatalog(raw)
	if err != nil {
		t.Fatal(err)
	}
	c.ID = 1
	meter := generation.TokenMeter("responses")
	endpoints := []execution.Endpoint{{Interface: protocol.Interface{Protocol: "responses", Operation: "generate", Transport: "http"}, MeterScheme: meter.ID, MeterVersion: meter.Version}}
	discovery, err := NewDiscovery(map[string]execution.Description{"openai": {ContractVersion: execution.ContractVersion, MeterSchemes: []metering.Scheme{meter}, Templates: []execution.Template{
		{ID: "api_key", AccountType: "apikey", Interfaces: endpoints}, {ID: "oauth", AccountType: "oauth", Interfaces: endpoints},
	}}})
	if err != nil {
		t.Fatal(err)
	}
	snap, artifact, err := compileArtifact(c, discovery)
	if err != nil {
		t.Fatal(err)
	}
	const name = "gpt-6.2-astra"
	for path, protocolID := range standardPaths {
		plan, err := snap.ResolveFirst(Request{Model: name, Protocol: protocolID, Operation: "generate", Method: "POST", Path: path})
		if err != nil {
			t.Fatal(err)
		}
		for i, pool := range []string{"oauth", "api-1", "api-2"} {
			if i > 0 && !plan.NextLayer() {
				t.Fatal("missing layer", i)
			}
			b := plan.Candidates[0]
			if b.Pool != pool || b.Layer != i || b.LayerAttempts != 1 || artifact.Plan[name].Candidates[i].Pool != pool || b.UpstreamModel != b.RegisteredModel || plan.ChargePriceKey() != "model:"+name {
				t.Fatal(path, i, b)
			}
			if (b.AccountType() == "oauth") != (i == 0) || (b.RegisteredModel == "gpt-6.2-sol") != (i == 2) {
				t.Fatal(b)
			}
		}
		if plan.NextLayer() {
			t.Fatal("unexpected fallback")
		}
	}
}

func TestInlineRoutesOnly(t *testing.T) {
	for _, payload := range []string{
		`{"requests":[],"targets":[]}`,
		`{"requests":[{"key":"a","models":["b"]}]}`,
		`{"requests":[{"key":"a","credential_types":["oauth"]}]}`,
		`{"requests":[{"key":"a","layers":[{"routes":[{"account_ids":[1]}]}]}]}`,
	} {
		if _, err := DecodeCatalog([]byte(payload)); err == nil {
			t.Error(payload)
		}
	}
	for name, mutate := range map[string]func(*RequestModel){
		"missing layers":  func(r *RequestModel) { r.Layers = nil },
		"empty layer":     func(r *RequestModel) { r.Layers[0].Routes = nil },
		"no budget":       func(r *RequestModel) { r.Layers[0].MaxAttempts = 0 },
		"excess budget":   func(r *RequestModel) { r.Layers[0].MaxAttempts = 33 },
		"missing pool":    func(r *RequestModel) { r.Layers[0].Routes[0].Pool = "" },
		"ambiguous pool":  func(r *RequestModel) { r.Layers[0].Routes[0].Pool = "*" },
		"duplicate route": func(r *RequestModel) { r.Layers[1].Routes[0].Key = r.Layers[0].Routes[0].Key },
		"unknown model":   func(r *RequestModel) { r.Layers[0].Routes[0].Model = "unknown" },
	} {
		t.Run(name, func(t *testing.T) {
			c := fixture()
			mutate(&c.Requests[0])
			if _, err := Compile(c, testValidation{}); err == nil {
				t.Fatal("invalid route accepted")
			}
		})
	}
}

func TestLazyLayerMatchesPreviewAndPinsPricing(t *testing.T) {
	c := fixture()
	first := c.Requests[0].Layers[0].Routes[0]
	first.Key, first.Pool = "another", "api-1"
	c.Requests[0].Layers[0].Routes = append(c.Requests[0].Layers[0].Routes, first)
	c.Requests[0].Layers = append([]RouteLayer{{MaxAttempts: 1, Routes: []Route{{Key: "off", Disabled: true, Pool: "off", Platform: "openai", Model: "a", ExecutionTemplate: "oauth"}}}}, c.Requests[0].Layers...)
	snap, err := Compile(c, testValidation{})
	if err != nil {
		t.Fatal(err)
	}
	req := Request{Model: "a"}
	full, err := snap.Resolve(req)
	if err != nil || len(full.Candidates) != 3 {
		t.Fatal(full, err)
	}
	plan, err := snap.ResolveFirst(req)
	if err != nil || len(plan.Candidates) != 2 || plan.Candidates[0].Layer != 1 {
		t.Fatal(plan, err)
	}
	copyPlan := plan
	if !plan.NextLayer() || len(plan.Candidates) != 1 || plan.Candidates[0].RouteID != full.Candidates[2].RouteID || plan.ChargePriceKey() != full.ChargePriceKey() || plan.NextLayer() {
		t.Fatal(plan)
	}
	if copyPlan.Candidates[0].RouteID != "primary" || !copyPlan.NextLayer() {
		t.Fatal("cursor aliased another request")
	}
}
