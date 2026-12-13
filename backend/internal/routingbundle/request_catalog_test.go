package routingbundle

import (
	"errors"
	"testing"

	"github.com/DevilGenius/airgate-core/internal/pricing"
	"github.com/DevilGenius/airgate-sdk/metering"
)

type testValidation struct{}

func TestCognitionAndVerificationAreIndependentHardConstraints(t *testing.T) {
	binding := Binding{RequireCognitionPassed: true, RequireVerified: true}
	for _, extra := range []map[string]any{nil, {"routing_verified": true}, {"cognition_degraded": false}, {"routing_verified": true, "cognition_degraded": true}, {"routing_verified": true, "cognition_degraded": "false"}} {
		if binding.AllowsCredential(extra) {
			t.Fatal("accepted unqualified credential", extra)
		}
	}
	if !binding.AllowsCredential(map[string]any{"routing_verified": true, "cognition_degraded": false}) {
		t.Fatal("expected verified healthy credential")
	}
}

func (testValidation) ResolveBinding(Route, Model) (ExecutionProfile, metering.Scheme, error) {
	return ExecutionProfile{Signature: "fixture", AccountType: "apikey"}, testMeterScheme(), nil
}
func (testValidation) MeterScheme(string, int) (metering.Scheme, error) {
	return testMeterScheme(), nil
}
func testMeterScheme() metering.Scheme {
	return metering.Scheme{ID: "tokens", Version: 1, Dimensions: []string{"input"}}
}
func testPrice() Price {
	return Price{Currency: "USD", Scheme: "tokens", Version: 1, Rates: []pricing.Rate{{Dimension: "input", Amount: "1", Per: "1000000"}}}
}
func fixture() Catalog {
	return Catalog{ID: 1, Models: []Model{{Key: "a", Enabled: true, Pricing: testPrice()}, {Key: "b", Enabled: true, Pricing: testPrice()}, {Key: "c", Enabled: true, Pricing: testPrice()}}, Requests: []RequestModel{{Key: "a", Layers: []RouteLayer{
		{MaxAttempts: 2, Routes: []Route{{Key: "primary", Pool: "default", Model: "b", Platform: "openai", ExecutionTemplate: "api_key", UpstreamModel: "upstream-b", Protocol: "protocol-a"}}},
		{MaxAttempts: 1, Routes: []Route{{Key: "backup", Pool: "default", Model: "c", Platform: "claude", ExecutionTemplate: "api_key", UpstreamModel: "upstream-c", Protocol: "protocol-b"}}},
	}}}}
}
func sameLayer(c Catalog) []RouteLayer {
	var routes []Route
	for r := range c.Routes() {
		routes = append(routes, *r)
	}
	return []RouteLayer{{MaxAttempts: 3, Routes: routes}}
}
func TestModelFallbackKeepsRequestPrice(t *testing.T) {
	catalog := fixture()
	catalog.Models[2].Pricing.Rates[0].Amount = "2"
	snapshot, err := Compile(catalog, testValidation{})
	if err != nil {
		t.Fatal(err)
	}
	plan, err := snapshot.Resolve(Request{Model: " A "})
	if err != nil || plan.RequestedModel != "a" || len(plan.Candidates) != 2 || plan.Candidates[1].Layer != 1 {
		t.Fatal(plan, err)
	}
	cost, err := plan.Calculate(1, metering.Measurement{Scheme: "tokens", Version: 1, Complete: true, Items: []metering.Item{{Dimensions: map[string]string{"input": "1000000"}}}})
	if err != nil || cost.EffectiveModel != "c" || cost.Charge.Amount.RatString() != "1" || cost.Actual.Amount.RatString() != "2" || cost.Charge.PriceKey != "model:a" || cost.Actual.PriceKey != "model:c" {
		t.Fatal(cost, err)
	}
	if _, err = snapshot.Resolve(Request{Model: "b"}); !errors.Is(err, ErrDenied) {
		t.Fatal("actual model exposed")
	}
	plan.Candidates[0].UpstreamModel = "changed"
	next, _ := snapshot.Resolve(Request{Model: "a"})
	if next.Candidates[0].UpstreamModel != "upstream-b" {
		t.Fatal("mutable plan")
	}
}
func TestContractPoolAndHardConstraints(t *testing.T) {
	catalog := fixture()
	catalog.Contracts = []Contract{{Key: "full", Series: "gpt-6", MinEffort: "high", Verified: true, Tags: []string{"tools"}}}
	catalog.Requests = []RequestModel{{Key: "coding", PriceModel: "a", Contract: "full", Layers: sameLayer(catalog)}}
	for index := range catalog.Models {
		catalog.Models[index].Profile = ModelProfile{Series: "gpt-6", Tags: []string{"tools"}, MaxEffort: "xhigh"}
	}
	for index := range catalog.Requests[0].Layers[0].Routes {
		catalog.Requests[0].Layers[0].Routes[index].Verified = true
		catalog.Requests[0].Layers[0].Routes[index].MaxEffort = "high"
	}
	snapshot, err := Compile(catalog, testValidation{})
	if err != nil {
		t.Fatal(err)
	}
	plan, err := snapshot.Resolve(Request{Model: "coding"})
	if err != nil || len(plan.Candidates) != 2 || plan.Candidates[1].Layer != 0 || !plan.Candidates[0].RequireVerified {
		t.Fatal(plan, err)
	}
	for _, requested := range []string{"low", "high", "xhigh", "ultra"} {
		p, err := snapshot.Resolve(Request{Model: "coding", Effort: requested})
		if err != nil || len(p.Candidates) != 2 || p.Candidates[0].Effort != "high" || p.Candidates[1].Effort != "high" || p.MinEffort != "high" {
			t.Fatal("failed to respect contract floor and line ceiling", requested, p, err)
		}
	}
	catalog.Requests[0].Layers[0].Routes[0].Verified = false
	catalog.Models[2].Profile.Tags = nil
	snapshot, err = Compile(catalog, testValidation{})
	if err != nil {
		t.Fatal(err)
	}
	if _, err = snapshot.Resolve(Request{Model: "coding"}); !errors.Is(err, ErrDenied) {
		t.Fatal("contract bypassed")
	}
}
func TestSharedBundleDoesNotContainGroupSchedules(t *testing.T) {
	bundle, err := Compile(fixture(), testValidation{})
	if err != nil {
		t.Fatal(err)
	}
	runtime := &Runtime{}
	if err = runtime.Replace(map[int64]*Snapshot{1: bundle}, []GroupBinding{{GroupID: 1, BundleID: 1, Revision: 1}, {GroupID: 2, BundleID: 1, Revision: 1}}); err != nil {
		t.Fatal(err)
	}
	a, _ := runtime.CaptureGroup(1, 1)
	b, _ := runtime.CaptureGroup(2, 1)
	if a != bundle || b != bundle {
		t.Fatal("shared execution plan duplicated")
	}
}
