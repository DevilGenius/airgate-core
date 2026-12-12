package routingbundle

import (
	"testing"

	"github.com/DevilGenius/airgate-sdk/execution"
	"github.com/DevilGenius/airgate-sdk/metering"
	"github.com/DevilGenius/airgate-sdk/protocol"
)

type customNativeValidation struct {
	testValidation
	conflict bool
}

func (v customNativeValidation) ResolveBinding(target Target, _ Channel, _ Model, _ protocol.ID) (ExecutionProfile, metering.Scheme, error) {
	id := protocol.ID("custom-protocol")
	if v.conflict && target.Key == "backup" {
		id = "different-protocol"
	}
	return ExecutionProfile{Signature: "custom", AccountType: "apikey", Endpoints: []execution.Endpoint{{Interface: protocol.Interface{Protocol: id, Operation: "generate", Transport: "http"}, HTTPPaths: []string{"/custom/generate"}}}}, testMeterScheme(), nil
}
func TestNativeIngressIsCompiledFromOpenProtocolCapabilities(t *testing.T) {
	s, err := Compile(fixture(), customNativeValidation{})
	if err != nil {
		t.Fatal(err)
	}
	iface, ok := s.NativeHTTP("/custom/generate")
	if !ok || iface.Protocol != "custom-protocol" {
		t.Fatal(iface, ok)
	}
	if _, ok := s.NativeHTTP("/v1/responses"); ok {
		t.Fatal("undeclared protocol became reachable")
	}
	if _, err := Compile(fixture(), customNativeValidation{conflict: true}); err == nil {
		t.Fatal("ambiguous ingress compiled")
	}
}

type responsePaths struct{ testValidation }

func (responsePaths) ResolveBinding(target Target, _ Channel, _ Model, _ protocol.ID) (ExecutionProfile, metering.Scheme, error) {
	profile := ExecutionProfile{Signature: "response-fixture", AccountType: "apikey"}
	endpoint := execution.Endpoint{Interface: protocol.Interface{Protocol: "responses", Operation: "generate", Transport: "http"}, HTTPPaths: []string{"/v1/responses"}}
	if target.Key == "primary" {
		endpoint.Capabilities.Features = []string{"reasoning"}
	}
	if target.Key == "messages-only" {
		endpoint.Protocol = "messages"
		endpoint.HTTPPaths = []string{"/v1/messages"}
		endpoint.Capabilities.Features = []string{"reasoning"}
	}
	profile.Endpoints = []execution.Endpoint{endpoint}
	return profile, testMeterScheme(), nil
}

func TestRequestCatalogRoutesAcrossNativePlatformsWithoutLoweringEffort(t *testing.T) {
	catalog := fixture()
	for index := range catalog.Models {
		catalog.Models[index].Profile = ModelProfile{Tags: []string{"coding"}, MaxEffort: "high"}
	}
	for index := range catalog.Targets {
		catalog.Targets[index].MaxEffort = "high"
	}
	alternate := catalog.Targets[1]
	alternate.Key = "messages-only"
	alternate.Protocol = "messages"
	catalog.Targets = append(catalog.Targets, alternate)
	catalog.Contracts = []Contract{{Key: "coding", Tags: []string{"coding"}}, {Key: "strict", MinEffort: "high"}}
	catalog.Requests = []RequestModel{
		{Key: "alias", Models: []string{"c"}, CredentialTypes: []string{"apikey"}},
		{Key: "coding", Contract: "coding", CredentialTypes: []string{"apikey"}},
		{Key: "strict", Contract: "strict", CredentialTypes: []string{"apikey"}},
	}
	snapshot, err := Compile(catalog, responsePaths{})
	if err != nil {
		t.Fatal(err)
	}
	request := Request{Model: "coding", Path: "/v1/responses", Method: "POST", Operation: "generate", Protocol: "responses"}
	plan, err := snapshot.Resolve(request)
	if err != nil || len(plan.Candidates) != 3 || plan.Candidates[0].Platform == plan.Candidates[1].Platform || plan.Candidates[1].Layer != 0 {
		t.Fatalf("expected one Responses pool across both platforms: %+v, %v", plan, err)
	}
	request.Model = "alias"
	plan, err = snapshot.Resolve(request)
	if err != nil || len(plan.Candidates) != 2 || plan.Candidates[0].RegisteredModel != "c" {
		t.Fatalf("alias changed actual model: %+v, %v", plan, err)
	}
	request.Model, request.Effort = "coding", "high"
	plan, err = snapshot.Resolve(request)
	if err != nil || len(plan.Candidates) != 2 || plan.Candidates[0].TargetKey != "primary" {
		t.Fatalf("expected only the path that supports high effort: %+v, %v", plan, err)
	}
	request.Model, request.Effort, request.Path, request.Protocol = "strict", "", "/v1/messages", "messages"
	if plan, err = snapshot.Resolve(request); err != nil || len(plan.Candidates) != 2 || plan.MinEffort != "high" {
		t.Fatalf("expected both reasoning-capable paths: %+v %v", plan, err)
	}
}
