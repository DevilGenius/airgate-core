package routingbundle

import (
	"testing"

	"github.com/DevilGenius/airgate-sdk/execution"
	"github.com/DevilGenius/airgate-sdk/metering"
	"github.com/DevilGenius/airgate-sdk/protocol"
)

func discoveryFixture(t *testing.T) (Catalog, map[string]execution.Description) {
	t.Helper()
	c := fixture()
	for i := range c.Channels {
		c.Channels[i].ExecutionTemplate = "key"
		c.Channels[i].Platform = "openai"
	}
	d := execution.Description{ContractVersion: 1, MeterSchemes: []metering.Scheme{testMeterScheme()}, Templates: []execution.Template{{ID: "key", AccountType: "apikey", Interfaces: []execution.Endpoint{
		{Interface: protocol.Interface{Protocol: "protocol-a", Operation: "generate", Transport: "http"}, MeterScheme: "tokens", MeterVersion: 1},
		{Interface: protocol.Interface{Protocol: "protocol-b", Operation: "generate", Transport: "http"}, MeterScheme: "tokens", MeterVersion: 1},
	}}}}
	return c, map[string]execution.Description{"openai": d}
}

func TestDiscoveryCompilesAndRejectsCapabilityDrift(t *testing.T) {
	c, descriptions := discoveryFixture(t)
	d, err := NewDiscovery(descriptions)
	if err != nil {
		t.Fatal(err)
	}
	store := &memoryPublication{catalog: c, state: "draft"}
	p := &Publisher{Store: store, Validation: d}
	if err := prepareTestArtifact(p, store); err != nil {
		t.Fatal(err)
	}
	if _, err := Verify(c, store.artifact, d); err != nil {
		t.Fatal(err)
	}
	changed := descriptions["openai"]
	changed.Templates[0].Interfaces[0].CommittedContinuation = true
	descriptions["openai"] = changed
	d2, err := NewDiscovery(descriptions)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := Verify(c, store.artifact, d2); err == nil {
		t.Fatal("same-version endpoint capability drift accepted")
	}
	if _, err := Verify(c, store.artifact, d); err != nil {
		t.Fatal("caller mutation changed immutable discovery", err)
	}
}

func TestDiscoveryRejectsUnknownExecutionTemplates(t *testing.T) {
	c, descriptions := discoveryFixture(t)
	d, err := NewDiscovery(descriptions)
	if err != nil {
		t.Fatal(err)
	}
	for _, template := range []string{"", "missing"} {
		ch := c.Channels[0]
		ch.ExecutionTemplate = template
		if _, _, err := d.Interfaces(ch, "auto"); err == nil {
			t.Fatal("invalid template accepted", template)
		}
	}
	// Compilation requires no accounts or group membership.
	if _, err := Compile(c, d); err != nil {
		t.Fatal(err)
	}
}

func TestChannelRejectsAccountSelectorAndAccountIDs(t *testing.T) {
	for _, raw := range []string{
		`{"key":"c","execution_template":"oauth","account_selector":{"template":"oauth","account_ids":["1"]}}`,
		`{"key":"c","allowed_protocols":["chat"]}`,
		`{"key":"c","execution_template":"oauth","account_ids":["1"]}`,
	} {
		var channel Channel
		if err := decodeStrict([]byte(raw), &channel); err == nil {
			t.Fatal("removed account selector accepted")
		}
	}
}

func TestDiscoveryIntersectsInterfacesAndRejectsMeterConflict(t *testing.T) {
	c, descriptions := discoveryFixture(t)
	d, err := NewDiscovery(descriptions)
	if err != nil {
		t.Fatal(err)
	}
	ch := c.Channels[0]
	if _, _, err := d.Interfaces(ch, "auto"); err == nil {
		t.Fatal("special protocols selected automatically")
	}
	_, endpoints, err := d.Interfaces(ch, "protocol-b")
	if err != nil || len(endpoints) != 1 || endpoints[0].Protocol != "protocol-b" {
		t.Fatalf("%+v %v", endpoints, err)
	}
	if _, _, err := d.Interfaces(ch, "unknown"); err == nil {
		t.Fatal("unknown protocol accepted")
	}
	other := descriptions["openai"]
	other.MeterSchemes = []metering.Scheme{{ID: "tokens", Version: 1, Dimensions: []string{"different"}}}
	descriptions["other"] = other
	if _, err := NewDiscovery(descriptions); err == nil {
		t.Fatal("ambiguous global metering contract accepted")
	}
}

func TestExecutionProfileCannotMutateSnapshot(t *testing.T) {
	c, descriptions := discoveryFixture(t)
	d, err := NewDiscovery(descriptions)
	if err != nil {
		t.Fatal(err)
	}
	s, err := Compile(c, d)
	if err != nil {
		t.Fatal(err)
	}
	p, err := s.Resolve(Request{Model: "a"})
	if err != nil {
		t.Fatal(err)
	}
	profile := p.Candidates[0].ExecutionProfile()
	original := profile.Endpoints[0].Protocol
	profile.Endpoints[0].Protocol = "changed"
	if p.Candidates[0].ExecutionProfile().Endpoints[0].Protocol != original {
		t.Fatal("mutable execution profile escaped snapshot")
	}
}

func TestModelCapabilitiesFilterInterfacesAndFreezeLimits(t *testing.T) {
	c, descriptions := discoveryFixture(t)
	definition := descriptions["openai"]
	definition.Templates[0].Interfaces[0].Capabilities = protocol.Capabilities{Features: []string{"image", "tools"}, ContextWindow: 200, MaxOutputTokens: 50}
	definition.Templates[0].Interfaces[1].Capabilities = protocol.Capabilities{Features: []string{"tools"}}
	descriptions["openai"] = definition
	d, err := NewDiscovery(descriptions)
	if err != nil {
		t.Fatal(err)
	}
	limit := int64(100)
	m := c.Models[0]
	m.ContextWindow = &limit
	m.Capabilities = []byte(`{"features":["image"]}`)
	ch := c.Channels[0]
	ch.CapabilityOverrides = []byte(`{"max_output_tokens":20}`)
	_, endpoints, err := d.ModelInterfaces(ch, m, "protocol-a")
	if err != nil || len(endpoints) != 1 {
		t.Fatalf("%+v %v", endpoints, err)
	}
	if endpoints[0].Capabilities.ContextWindow != 100 || endpoints[0].Capabilities.MaxOutputTokens != 20 {
		t.Fatal("limits not intersected")
	}
	if _, _, err := d.ModelInterfaces(ch, m, "protocol-b"); err == nil {
		t.Fatal("fixed incompatible protocol accepted")
	}
	ch.CapabilityOverrides = []byte(`{"features":["video"]}`)
	if _, _, err := d.ModelInterfaces(ch, m, "protocol-a"); err == nil {
		t.Fatal("channel invented implementation support")
	}
}

func TestCapabilityConfigurationRejectsUnknownFieldsAndDuplicateLimits(t *testing.T) {
	c, descriptions := discoveryFixture(t)
	d, err := NewDiscovery(descriptions)
	if err != nil {
		t.Fatal(err)
	}
	for _, raw := range []string{`{"images":true}`, `{"context_window":100}`, `{"features":["tools","tools"]}`, `null`} {
		m := c.Models[0]
		m.Capabilities = []byte(raw)
		if _, _, err := d.ModelInterfaces(c.Channels[0], m, "protocol-a"); err == nil {
			t.Fatal("invalid capability config accepted", raw)
		}
	}
}

func TestEndpointConfigIsFrozenAndRejectsSecrets(t *testing.T) {
	c, descriptions := discoveryFixture(t)
	d, err := NewDiscovery(descriptions)
	if err != nil {
		t.Fatal(err)
	}
	ch := c.Channels[0]
	ch.EndpointConfig = []byte(`{"endpoint":"https://upstream.example/v1"}`)
	profile, _, err := d.ResolveBinding(c.Targets[0], ch, c.Models[0], "protocol-a")
	if err != nil || profile.Endpoint != "https://upstream.example/v1" {
		t.Fatal(profile, err)
	}
	for _, raw := range []string{`{"endpoint":"https://user:secret@example.test"}`, `{"endpoint":"https://example.test?token=secret"}`, `{"headers":{"Authorization":"secret"}}`, `null`} {
		ch.EndpointConfig = []byte(raw)
		if _, _, err := d.ResolveBinding(c.Targets[0], ch, c.Models[0], "protocol-a"); err == nil {
			t.Fatal("invalid endpoint accepted", raw)
		}
	}
}
