package routingbundle

import (
	"context"
	"testing"

	"github.com/DevilGenius/airgate-sdk/execution"
	"github.com/DevilGenius/airgate-sdk/metering"
	"github.com/DevilGenius/airgate-sdk/protocol"
)

func discoveryFixture(t *testing.T) (Catalog, map[string]execution.Description, []AccountIdentity) {
	t.Helper()
	c := fixture()
	for i := range c.Channels {
		c.Channels[i].AccountSelector = []byte(`{"template":"key","account_ids":["1"]}`)
		c.Channels[i].Platform = "openai"
	}
	d := execution.Description{ContractVersion: 1, MeterSchemes: []metering.Scheme{testMeterScheme()}, Templates: []execution.Template{{ID: "key", AccountType: "apikey", Interfaces: []execution.Endpoint{
		{Interface: protocol.Interface{Protocol: "protocol-a", Operation: "generate", Transport: "http"}, MeterScheme: "tokens", MeterVersion: 1},
		{Interface: protocol.Interface{Protocol: "protocol-b", Operation: "generate", Transport: "http"}, MeterScheme: "tokens", MeterVersion: 1},
	}}}}
	return c, map[string]execution.Description{"openai": d}, []AccountIdentity{{ID: "1", Platform: "openai", Type: "apikey"}}
}

func TestDiscoveryCompilesAndRejectsCapabilityDrift(t *testing.T) {
	c, descriptions, accounts := discoveryFixture(t)
	d, err := NewDiscovery(descriptions, accounts)
	if err != nil {
		t.Fatal(err)
	}
	store := &memoryPublication{catalog: c, state: "sealed"}
	p := &Publisher{Store: store, Validation: d}
	if err := p.Prepare(context.Background(), c.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := Verify(c, store.artifact, d); err != nil {
		t.Fatal(err)
	}
	changed := descriptions["openai"]
	changed.Templates[0].Interfaces[0].CommittedContinuation = true
	descriptions["openai"] = changed
	d2, err := NewDiscovery(descriptions, accounts)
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

func TestDiscoveryRejectsInvalidCredentialScopes(t *testing.T) {
	c, descriptions, accounts := discoveryFixture(t)
	d, err := NewDiscovery(descriptions, accounts)
	if err != nil {
		t.Fatal(err)
	}
	for _, selector := range []string{`{}`, `{"template":"key","account_ids":[]}`, `{"template":"key","account_ids":["2"]}`, `{"template":"missing","account_ids":["1"]}`, `{"template":"key","account_ids":["1","1"]}`, `{"template":"key","account_ids":["1"],"allow_all":true}`} {
		ch := c.Channels[0]
		ch.AccountSelector = []byte(selector)
		if _, _, err := d.Interfaces(ch, "auto"); err == nil {
			t.Fatal("invalid scope accepted", selector)
		}
	}
	accounts[0].Type = "oauth"
	d, err = NewDiscovery(descriptions, accounts)
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := d.Interfaces(c.Channels[0], "auto"); err == nil {
		t.Fatal("wrong credential type accepted")
	}
}

func TestDiscoveryIntersectsInterfacesAndRejectsMeterConflict(t *testing.T) {
	c, descriptions, accounts := discoveryFixture(t)
	d, err := NewDiscovery(descriptions, accounts)
	if err != nil {
		t.Fatal(err)
	}
	ch := c.Channels[0]
	ch.AllowedProtocols = []protocol.ID{"protocol-b"}
	_, endpoints, err := d.Interfaces(ch, "auto")
	if err != nil || len(endpoints) != 1 || endpoints[0].Protocol != "protocol-b" {
		t.Fatalf("%+v %v", endpoints, err)
	}
	if _, _, err := d.Interfaces(ch, "protocol-a"); err == nil {
		t.Fatal("fixed protocol bypassed channel")
	}
	other := descriptions["openai"]
	other.MeterSchemes = []metering.Scheme{{ID: "tokens", Version: 1, Dimensions: []string{"different"}}}
	descriptions["other"] = other
	if _, err := NewDiscovery(descriptions, accounts); err == nil {
		t.Fatal("ambiguous global metering contract accepted")
	}
}

func TestBindingChannelCannotMutateSnapshot(t *testing.T) {
	c, descriptions, accounts := discoveryFixture(t)
	d, err := NewDiscovery(descriptions, accounts)
	if err != nil {
		t.Fatal(err)
	}
	s, err := Compile(c, d)
	if err != nil {
		t.Fatal(err)
	}
	p, err := s.Resolve(1, Request{Model: "a"})
	if err != nil {
		t.Fatal(err)
	}
	channel := p.Candidates[0].Channel()
	channel.AccountSelector[0] = '!'
	if p.Candidates[0].Channel().AccountSelector[0] != '{' {
		t.Fatal("mutable channel escaped snapshot")
	}
}

func TestModelCapabilitiesFilterInterfacesAndFreezeLimits(t *testing.T) {
	c, descriptions, accounts := discoveryFixture(t)
	definition := descriptions["openai"]
	definition.Templates[0].Interfaces[0].Capabilities = protocol.Capabilities{Features: []string{"image", "tools"}, ContextWindow: 200, MaxOutputTokens: 50}
	definition.Templates[0].Interfaces[1].Capabilities = protocol.Capabilities{Features: []string{"tools"}}
	descriptions["openai"] = definition
	d, err := NewDiscovery(descriptions, accounts)
	if err != nil {
		t.Fatal(err)
	}
	limit := int64(100)
	m := c.Models[0]
	m.ContextWindow = &limit
	m.Capabilities = []byte(`{"features":["image"]}`)
	ch := c.Channels[0]
	ch.CapabilityOverrides = []byte(`{"max_output_tokens":20}`)
	_, endpoints, err := d.ModelInterfaces(ch, m, "auto")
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
	if _, _, err := d.ModelInterfaces(ch, m, "auto"); err == nil {
		t.Fatal("channel invented implementation support")
	}
}

func TestCapabilityConfigurationRejectsUnknownFieldsAndDuplicateLimits(t *testing.T) {
	c, descriptions, accounts := discoveryFixture(t)
	d, err := NewDiscovery(descriptions, accounts)
	if err != nil {
		t.Fatal(err)
	}
	for _, raw := range []string{`{"images":true}`, `{"context_window":100}`, `{"features":["tools","tools"]}`, `null`} {
		m := c.Models[0]
		m.Capabilities = []byte(raw)
		if _, _, err := d.ModelInterfaces(c.Channels[0], m, "auto"); err == nil {
			t.Fatal("invalid capability config accepted", raw)
		}
	}
}
