package routingbundle

import (
	"errors"
	"testing"

	"github.com/DevilGenius/airgate-sdk/metering"
	"github.com/DevilGenius/airgate-sdk/pricing"
	"github.com/DevilGenius/airgate-sdk/protocol"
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

func (testValidation) ResolveBinding(Target, Channel, Model, protocol.ID) (ExecutionProfile, metering.Scheme, error) {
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
	return Catalog{ID: 1, Models: []Model{{Key: "a", Enabled: true, Pricing: testPrice()}, {Key: "b", Enabled: true, Pricing: testPrice()}, {Key: "c", Enabled: true, Pricing: testPrice()}}, Channels: []Channel{{Key: "openai", Platform: "openai", Enabled: true}, {Key: "claude", Platform: "claude", Enabled: true}}, Targets: []Target{{Key: "primary", Enabled: true, Model: "b", Channel: "openai", UpstreamModel: "upstream-b", Protocol: "protocol-a"}, {Key: "backup", Enabled: true, Model: "c", Channel: "claude", UpstreamModel: "upstream-c", Protocol: "protocol-b"}}, Requests: []RequestModel{{Key: "a", Models: []string{"b", "c"}, CredentialTypes: []string{"apikey"}}}}
}
func TestModelFallbackPricesSelectedModel(t *testing.T) {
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
	if err != nil || cost.EffectiveModel != "c" || cost.Charge.Amount.RatString() != "2" {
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
	catalog.Requests = []RequestModel{{Key: "coding", Contract: "full", CredentialTypes: []string{"apikey"}}}
	for index := range catalog.Models {
		catalog.Models[index].Profile = ModelProfile{Series: "gpt-6", Tags: []string{"tools"}, MaxEffort: "xhigh"}
	}
	for index := range catalog.Targets {
		catalog.Targets[index].Verified = true
		catalog.Targets[index].MaxEffort = "high"
	}
	snapshot, err := Compile(catalog, testValidation{})
	if err != nil {
		t.Fatal(err)
	}
	plan, err := snapshot.Resolve(Request{Model: "coding"})
	if err != nil || len(plan.Candidates) != 2 || plan.Candidates[1].Layer != 0 || !plan.Candidates[0].RequireVerified {
		t.Fatal(plan, err)
	}
	if _, err = snapshot.Resolve(Request{Model: "coding", Effort: "xhigh"}); !errors.Is(err, ErrDenied) {
		t.Fatal("lowered effort")
	}
	catalog.Targets[0].Verified = false
	catalog.Models[2].Profile.Tags = nil
	snapshot, err = Compile(catalog, testValidation{})
	if err != nil {
		t.Fatal(err)
	}
	if _, err = snapshot.Resolve(Request{Model: "coding"}); !errors.Is(err, ErrDenied) {
		t.Fatal("contract bypassed")
	}
}
func TestPriorityOverrideDoesNotMutateSharedBundle(t *testing.T) {
	bundle, err := Compile(fixture(), testValidation{})
	if err != nil {
		t.Fatal(err)
	}
	runtime := &Runtime{}
	priorities := map[int]int{5: 0, 6: -4}
	if err = runtime.Replace(map[int64]*Snapshot{1: bundle}, []GroupBinding{{GroupID: 1, BundleID: 1, Revision: 1, Priorities: priorities}, {GroupID: 2, BundleID: 1, Revision: 1}}); err != nil {
		t.Fatal(err)
	}
	priorities[5] = 48
	group, _ := runtime.CaptureGroup(1, 1)
	peer, _ := runtime.CaptureGroup(2, 1)
	if group.EffectivePriority(5, 80) != 0 || group.EffectivePriority(6, 80) != -4 || peer.EffectivePriority(5, 80) != 80 {
		t.Fatal("incorrect scoped replacement")
	}
}
