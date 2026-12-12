package routingbundle

import (
	"testing"

	"github.com/DevilGenius/airgate-sdk/execution"
	"github.com/DevilGenius/airgate-sdk/protocol"
)

func TestNativeUnknownTokensDoNotInventOrRejectContextBounds(t *testing.T) {
	caps := protocol.Capabilities{ContextWindow: 100, MaxOutputTokens: 50, Features: []string{"tools"}}
	iface := protocol.Interface{Protocol: "chat", Operation: "generate", Transport: "http"}
	b := Binding{profile: ExecutionProfile{Endpoints: []execution.Endpoint{{Interface: iface, Capabilities: caps}}}}
	if _, ok := b.EndpointFor(iface, protocol.Requirements{Features: []string{"tools"}}); !ok {
		t.Fatal("unknown input rejected")
	}
	output := int64(51)
	if _, ok := b.EndpointFor(iface, protocol.Requirements{MaxOutputTokens: &output}); ok {
		t.Fatal("known output bound ignored")
	}
	input := int64(80)
	output = 30
	if _, ok := b.EndpointFor(iface, protocol.Requirements{InputTokens: &input, MaxOutputTokens: &output}); ok {
		t.Fatal("known context bound ignored")
	}
	if _, ok := b.EndpointFor(iface, protocol.Requirements{Features: []string{"image"}}); ok {
		t.Fatal("unsupported semantics accepted")
	}
}

func TestAutoBridgeCompilesOnlyStandardEndpoints(t *testing.T) {
	catalog, descs := discoveryFixture(t)
	catalog.Targets = catalog.Targets[:1]
	catalog.Targets[0].Protocol = ""
	catalog.Contracts = []Contract{{Key: "healthy", MinSuccessRate: .95}}
	catalog.Requests = []RequestModel{{Key: "public", PriceModel: "a", Contract: "healthy"}}
	template := &descs["openai"].Templates[0]
	endpoint := func(id protocol.ID, path string) execution.Endpoint {
		return execution.Endpoint{Interface: protocol.Interface{Protocol: id, Operation: "generate", Transport: "http"}, HTTPPaths: []string{path}, MeterScheme: "tokens", MeterVersion: 1}
	}
	for _, out := range []protocol.ID{"responses", "chat", "messages"} {
		template.Interfaces = []execution.Endpoint{endpoint(out, "/vendor"), endpoint("bps", "/special")}
		discovery, err := NewDiscovery(descs)
		if err != nil {
			t.Fatal(err)
		}
		s, err := Compile(catalog, discovery)
		if err != nil {
			t.Fatal(err)
		}
		if _, ok := s.NativeHTTP("/special"); ok {
			t.Fatal("special interface auto-registered")
		}
		for path, id := range standardPaths {
			iface, ok := s.NativeHTTP(path)
			if !ok || iface.Protocol != id {
				t.Fatal(path, iface)
			}
			plan, err := s.Resolve(Request{Model: "public", Path: path, Method: "POST", Protocol: id, Operation: "generate"})
			if err != nil || len(plan.Candidates) != 1 || plan.Candidates[0].MinSuccessRate != .95 {
				t.Fatal(plan, err)
			}
			e, ok := plan.Candidates[0].EndpointFor(iface, protocol.Requirements{})
			if !ok || e.Protocol != out {
				t.Fatal(id, out, e)
			}
		}
	}
	catalog.Targets[0].Protocol = "bps"
	d, _ := NewDiscovery(descs)
	s, err := Compile(catalog, d)
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := s.NativeHTTP("/special"); !ok {
		t.Fatal("explicit BPS unavailable")
	}
	if _, ok := s.NativeHTTP("/v1/messages"); ok {
		t.Fatal("special endpoint exposed through standard bridge")
	}
	catalog.Contracts[0].MinSuccessRate = 1.01
	if _, err = Compile(catalog, d); err == nil {
		t.Fatal("invalid rate accepted")
	}
}

func TestPreferredEndpointUsesDeclaredLimitsNotAccountType(t *testing.T) {
	chat := protocol.Interface{Protocol: "chat", Operation: "generate", Transport: "http"}
	responses := chat
	responses.Protocol = "responses"
	b := Binding{Platform: "openai", profile: ExecutionProfile{AccountType: "apikey", Endpoints: []execution.Endpoint{{Interface: responses}, {Interface: chat}}}}
	if e, ok := b.EndpointFor(chat, protocol.Requirements{}); !ok || e.Interface != chat {
		t.Fatal("native preference lost")
	}
	b.profile.AccountType = "oauth"
	b.profile.Endpoints = b.profile.Endpoints[:1]
	n := int64(1024)
	if e, ok := b.EndpointFor(chat, protocol.Requirements{MaxOutputTokens: &n}); !ok || e.Interface != responses {
		t.Fatal("account type overrode declared endpoint capabilities")
	}
	b.profile.Endpoints[0].Capabilities.MaxOutputTokens = 512
	if _, ok := b.EndpointFor(chat, protocol.Requirements{MaxOutputTokens: &n}); ok {
		t.Fatal("registered ceiling not enforced")
	}
}

func BenchmarkBridgeResolve(b *testing.B) {
	s, err := Compile(fixture(), responsePaths{})
	if err != nil {
		b.Fatal(err)
	}
	req := Request{Model: "a", Path: "/v1/chat/completions", Method: "POST", Protocol: "chat", Operation: "generate"}
	iface, _ := s.NativeHTTP(req.Path)
	b.ReportAllocs()
	for b.Loop() {
		p, err := s.Resolve(req)
		if err != nil {
			b.Fatal(err)
		}
		for _, binding := range p.Candidates {
			if _, ok := binding.EndpointFor(iface, protocol.Requirements{}); !ok {
				b.Fatal("no endpoint")
			}
		}
	}
}
