package routingbundle

import (
	"encoding/json/jsontext"
	"encoding/json/v2"
	"errors"
	"strings"
	"testing"

	"github.com/DevilGenius/airgate-core/internal/bridge"
	"github.com/DevilGenius/airgate-sdk/execution"
	"github.com/DevilGenius/airgate-sdk/protocol"
)

func TestNativeUnknownTokensDoNotInventOrRejectContextBounds(t *testing.T) {
	caps := protocol.Capabilities{ContextWindow: 100, MaxOutputTokens: 50, Features: []string{"tools"}}
	iface := protocol.Interface{Protocol: "chat", Operation: "generate", Transport: "http"}
	b := Binding{profile: ExecutionProfile{Endpoints: []execution.Endpoint{{Interface: iface, Capabilities: caps}}}}
	if _, err := b.EndpointFor(iface, protocol.Requirements{Features: []string{"tools"}}); err != nil {
		t.Fatal("unknown input rejected")
	}
	output := int64(51)
	if _, err := b.EndpointFor(iface, protocol.Requirements{MaxOutputTokens: &output}); err == nil {
		t.Fatal("known output bound ignored")
	}
	input := int64(80)
	output = 30
	if _, err := b.EndpointFor(iface, protocol.Requirements{InputTokens: &input, MaxOutputTokens: &output}); err == nil {
		t.Fatal("known context bound ignored")
	}
	if _, err := b.EndpointFor(iface, protocol.Requirements{Features: []string{"image"}}); err == nil {
		t.Fatal("unsupported semantics accepted")
	}
}

func TestPiStrictResponsesToMessages(t *testing.T) {
	const body = `{"model":"gpt-6.2-astra","stream":true,"store":false,"input":[{"role":"developer","content":"guide"},{"role":"user","content":"hi"}],"max_output_tokens":128000,"include":["reasoning.encrypted_content"],"reasoning":{"effort":"xhigh","summary":"auto"},"tools":[{"type":"function","name":"read","strict":true,"parameters":{"type":"object","additionalProperties":false,"properties":{"path":{"type":"string"}},"required":["path"]}}]}`
	var fields map[string]jsontext.Value
	if err := json.Unmarshal([]byte(body), &fields); err != nil {
		t.Fatal(err)
	}
	_, _, req, err := bridge.Inspect(fields)
	if err != nil {
		t.Fatal(err)
	}
	in := protocol.Interface{Protocol: "responses", Operation: "generate", Transport: "http"}
	out := in
	out.Protocol = "messages"
	endpoint := execution.Endpoint{Interface: out, Capabilities: protocol.Capabilities{Features: []string{"tools", "reasoning"}}}
	b := Binding{Effort: "high", profile: ExecutionProfile{Endpoints: []execution.Endpoint{endpoint}}}
	if _, err := b.EndpointFor(in, req); !errors.Is(err, protocol.ErrUnsupportedSemantics) || !strings.Contains(err.Error(), "strict_tools") {
		t.Fatalf("missing specific capability rejection: %v", err)
	}
	b.profile.Endpoints[0].Capabilities.Features = []string{"tools", "reasoning", "strict_tools"}
	selected, err := b.EndpointFor(in, req)
	if err != nil {
		t.Fatal(err)
	}
	wire, err := bridge.Convert(in.Protocol, selected.Protocol, protocol.RawRequest{Body: []byte(body)}, bridge.Conversion{Effort: b.Effort})
	if err != nil {
		t.Fatal(err)
	}
	var upstream struct {
		Tools []struct {
			Strict bool           `json:"strict"`
			Schema jsontext.Value `json:"input_schema"`
		} `json:"tools"`
	}
	if err := json.Unmarshal(wire.Body, &upstream); err != nil || len(upstream.Tools) != 1 || !upstream.Tools[0].Strict || !strings.Contains(string(upstream.Tools[0].Schema), `"additionalProperties":false`) {
		t.Fatalf("lost tool constraints: %s (%v)", wire.Body, err)
	}
}

func TestAutoBridgeCompilesOnlyStandardEndpoints(t *testing.T) {
	catalog, descs := discoveryFixture(t)
	catalog.Requests[0].Layers = catalog.Requests[0].Layers[:1]
	catalog.Requests[0].Layers[0].Routes[0].Protocol = ""
	catalog.Contracts = []Contract{{Key: "healthy", MinSuccessRate: .95}}
	catalog.Requests = []RequestModel{{Key: "public", PriceModel: "a", Contract: "healthy", Layers: catalog.Requests[0].Layers}}
	template := &descs["openai"].Templates[0]
	endpoint := func(id protocol.ID, path string) execution.Endpoint {
		return execution.Endpoint{Interface: protocol.Interface{Protocol: id, Operation: "generate", Transport: "http"}, HTTPPaths: []string{path}, MeterScheme: "tokens", MeterVersion: 1}
	}
	for _, out := range []protocol.ID{"responses", "chat", "messages", "gemini"} {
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
			e, err := plan.Candidates[0].EndpointFor(iface, protocol.Requirements{})
			if err != nil || e.Protocol != out {
				t.Fatal(id, out, e)
			}
		}
	}
	catalog.Requests[0].Layers[0].Routes[0].Protocol = "bps"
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
	if e, err := b.EndpointFor(chat, protocol.Requirements{}); err != nil || e.Interface != chat {
		t.Fatal("native preference lost")
	}
	b.profile.AccountType = "oauth"
	b.profile.Endpoints = b.profile.Endpoints[:1]
	n := int64(1024)
	if e, err := b.EndpointFor(chat, protocol.Requirements{MaxOutputTokens: &n}); err != nil || e.Interface != responses {
		t.Fatal("account type overrode declared endpoint capabilities")
	}
	b.profile.Endpoints[0].Capabilities.MaxOutputTokens = 512
	if _, err := b.EndpointFor(chat, protocol.Requirements{MaxOutputTokens: &n}); err == nil {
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
			if _, err := binding.EndpointFor(iface, protocol.Requirements{}); err != nil {
				b.Fatal("no endpoint")
			}
		}
	}
}
