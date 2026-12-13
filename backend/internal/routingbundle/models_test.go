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

func (v customNativeValidation) ResolveBinding(target Route, _ Model) (ExecutionProfile, metering.Scheme, error) {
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

func (responsePaths) ResolveBinding(target Route, _ Model) (ExecutionProfile, metering.Scheme, error) {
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

func TestOptionalEffortCeilingsAndExplicitEvidence(t *testing.T) {
	for _, tc := range []struct {
		model, target, ceiling string
		strict                 bool
	}{
		{"", "", "", false},
		{"high", "", "high", false},
		{"", "high", "high", false},
		{"high", "max", "high", true},
		{"max", "high", "high", true},
		{"medium", "high", "medium", false},
		{"high", "medium", "medium", false},
		{"none", "", "none", false},
		{"", "none", "none", false},
	} {
		t.Run("model="+tc.model+"/line="+tc.target, func(t *testing.T) {
			c := fixture()
			c.Models[1].Profile.MaxEffort = tc.model
			c.Requests[0].Layers[0].Routes[0].MaxEffort = tc.target
			c.Contracts = []Contract{{Key: "strict", MinEffort: "high"}}
			c.Requests = []RequestModel{{Key: "alias", PriceModel: "b", Layers: c.Requests[0].Layers[:1]}, {Key: "strict", PriceModel: "b", Layers: c.Requests[0].Layers[:1], Contract: "strict"}}
			s, err := Compile(c, responsePaths{})
			if err != nil {
				t.Fatal(err)
			}
			for path, id := range standardPaths {
				req := Request{Model: "alias", Method: "POST", Path: path, Protocol: id, Operation: "generate"}
				for _, effort := range efforts {
					req.Effort = effort
					plan, err := s.Resolve(req)
					want := effort
					if tc.ceiling != "" && EffortLevel(effort) > EffortLevel(tc.ceiling) {
						want = tc.ceiling
					}
					if err != nil || len(plan.Candidates) != 1 || plan.MinEffort != "" || plan.Candidates[0].Effort != want || plan.Candidates[0].MaxEffort != tc.ceiling {
						t.Fatalf("%s: effort %q, ceiling %q: %+v %v", path, effort, tc.ceiling, plan, err)
					}
				}
				req.Model, req.Effort = "strict", ""
				plan, err := s.Resolve(req)
				if tc.strict && (err != nil || plan.MinEffort != "high") || !tc.strict && err != ErrDenied {
					t.Fatalf("strict proof: %+v, %v", plan, err)
				}
			}
		})
	}
}

func TestEffortIsResolvedPerCandidateAndOutboundProtocol(t *testing.T) {
	c := fixture()
	c.Requests[0].Layers[0].Routes[0].MaxEffort = "medium"
	c.Requests[0].Layers[1].Routes[0].Key = "messages-only"
	c.Requests[0].Layers[1].Routes[0].Protocol = "messages"
	s, err := Compile(c, responsePaths{})
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct{ request, primary, backup string }{{"ultra", "medium", "max"}, {"xhigh", "medium", "high"}, {"low", "low", "low"}, {"", "", ""}} {
		p, err := s.Resolve(Request{Model: "a", Path: "/v1/responses", Method: "POST", Operation: "generate", Protocol: "responses", Effort: tc.request})
		if err != nil || len(p.Candidates) != 2 || p.Candidates[0].Effort != tc.primary || p.Candidates[1].Effort != tc.backup {
			t.Fatal(tc, p, err)
		}
	}
}

func TestUnboundedEffortStillRequiresProtocolSupport(t *testing.T) {
	s, err := Compile(fixture(), responsePaths{})
	if err != nil {
		t.Fatal(err)
	}
	req := Request{Model: "a", Method: "POST", Path: "/v1/responses", Protocol: "responses", Operation: "generate", Effort: "high"}
	plan, err := s.Resolve(req)
	if err != nil || len(plan.Candidates) != 1 || plan.Candidates[0].RouteID != "primary" {
		t.Fatal("unsupported plugin was not filtered", plan, err)
	}
	req.Effort = "unknown"
	if _, err := s.Resolve(req); err != ErrDenied {
		t.Fatal("unknown effort accepted")
	}
}

func TestRequestCatalogRoutesAcrossNativePlatformsWithoutLoweringEffort(t *testing.T) {
	catalog := fixture()
	for index := range catalog.Models {
		catalog.Models[index].Profile = ModelProfile{Tags: []string{"coding"}, MaxEffort: "high"}
	}
	for index := range catalog.Requests[0].Layers {
		catalog.Requests[0].Layers[index].Routes[0].MaxEffort = "high"
	}
	alternate := catalog.Requests[0].Layers[1].Routes[0]
	alternate.Key = "messages-only"
	alternate.Protocol = "messages"
	catalog.Requests[0].Layers[1].Routes = append(catalog.Requests[0].Layers[1].Routes, alternate)
	catalog.Contracts = []Contract{{Key: "coding", Tags: []string{"coding"}}, {Key: "strict", MinEffort: "high"}}
	catalog.Requests = []RequestModel{
		{Key: "alias", PriceModel: "c", Layers: catalog.Requests[0].Layers[1:]},
		{Key: "coding", PriceModel: "a", Contract: "coding", Layers: sameLayer(catalog)},
		{Key: "strict", PriceModel: "a", Contract: "strict", Layers: sameLayer(catalog)},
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
	if err != nil || len(plan.Candidates) != 2 || plan.Candidates[0].RouteID != "primary" {
		t.Fatalf("expected only the path that supports high effort: %+v, %v", plan, err)
	}
	request.Model, request.Effort, request.Path, request.Protocol = "strict", "", "/v1/messages", "messages"
	if plan, err = snapshot.Resolve(request); err != nil || len(plan.Candidates) != 2 || plan.MinEffort != "high" {
		t.Fatalf("expected both reasoning-capable paths: %+v %v", plan, err)
	}
}
