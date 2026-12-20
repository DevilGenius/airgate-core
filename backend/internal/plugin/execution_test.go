package plugin

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"

	"github.com/DevilGenius/airgate-core/internal/routingbundle"
	"github.com/DevilGenius/airgate-sdk/execution"
	"github.com/DevilGenius/airgate-sdk/metering"
	"github.com/DevilGenius/airgate-sdk/protocol"
	sdkgrpc "github.com/DevilGenius/airgate-sdk/runtimego/grpc"
)

type discoveryExecutor struct {
	execution.Executor
	description execution.Description
	err         error
}

func (e discoveryExecutor) Describe(context.Context) (execution.Description, error) {
	return e.description, e.err
}

func TestDiscoverExecutionDescriptions(t *testing.T) {
	d := execution.Description{
		MeterSchemes: []metering.Scheme{{ID: "openai.api.tokens", Version: 1, Dimensions: metering.TokenDimensions()}},
		Templates: []execution.Template{{ID: "api_key", AccountType: "apikey", Interfaces: []execution.Endpoint{{
			Interface:   protocol.Interface{Protocol: "responses", Operation: "generate", Transport: "http"},
			MeterScheme: "openai.api.tokens", MeterVersion: 1,
		}}}},
	}
	for _, tc := range []struct {
		name string
		err  error
	}{
		{"missing service", execution.ErrNotImplemented},
		{"wrapped missing service", fmt.Errorf("describe: %w", execution.ErrNotImplemented)},
		{"unavailable", errors.New("connection unavailable")},
		{"deadline", context.DeadlineExceeded},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, _, err := discoverExecutionDescriptions(t.Context(), map[string]execution.Executor{"broken": discoveryExecutor{err: tc.err}})
			if !errors.Is(err, tc.err) || !strings.Contains(err.Error(), "platform broken handshake") {
				t.Fatalf("missing handshake error: %v", err)
			}
		})
	}
	descriptions, executors, err := discoverExecutionDescriptions(t.Context(), map[string]execution.Executor{"openai": discoveryExecutor{description: d}})
	if err != nil || len(descriptions) != 1 || executors["openai"] == nil {
		t.Fatal("invalid discovery", err)
	}
	discovery, err := routingbundle.NewDiscovery(descriptions)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := discovery.MeterScheme("openai.api.tokens", 1); err != nil {
		t.Fatal(err)
	}
	if _, err := discovery.MeterScheme("missing", 1); err == nil {
		t.Fatal("missing scheme accepted")
	}
}

func TestDiscoverExecutionDescriptionsRejectsInvalidDescription(t *testing.T) {
	_, _, err := discoverExecutionDescriptions(context.Background(), map[string]execution.Executor{
		"broken": discoveryExecutor{},
	})
	if err == nil || !strings.Contains(err.Error(), "platform broken handshake") {
		t.Fatalf("invalid description must not be skipped: %v", err)
	}
}

func TestPriceOnlyPlatformSuppliesMeterNotExecution(t *testing.T) {
	instance := func(platform, meter string) *PluginInstance {
		return &PluginInstance{Platform: platform, Gateway: &sdkgrpc.GatewayGRPCClient{}, executionSpec: &execution.Description{
			MeterSchemes: []metering.Scheme{{ID: meter, Version: 1, Dimensions: metering.TokenDimensions()}},
			Templates:    []execution.Template{{ID: "api_key", AccountType: "apikey", Interfaces: []execution.Endpoint{{Interface: protocol.Interface{Protocol: "messages", Operation: "generate", Transport: "http"}, MeterScheme: meter, MeterVersion: 1}}}},
		}}
	}
	m := &Manager{instances: map[string]*PluginInstance{"a": instance("a", "source"), "b": instance("b", "sale")}}
	price := routingbundle.Price{Scheme: "sale", Version: 1}
	for _, c := range []routingbundle.Catalog{
		{Models: []routingbundle.Model{{Pricing: price}}},
		{Requests: []routingbundle.RequestModel{{Layers: []routingbundle.RouteLayer{{Routes: []routingbundle.Route{{ActualPricing: &price, Disabled: true}}}}}}},
		{Requests: []routingbundle.RequestModel{{Pricing: &price}}},
	} {
		c.Requests = append(c.Requests, routingbundle.RequestModel{Layers: []routingbundle.RouteLayer{{Routes: []routingbundle.Route{{Platform: "a"}}}}})
		d, executors, err := m.DiscoverExecution(t.Context(), c)
		if err != nil || !d.CoversPrices(c) || len(executors) != 1 || executors["a"] != m.instances["a"] {
			t.Fatal(executors, err)
		}
		if _, _, err := d.Interfaces(routingbundle.Route{Platform: "b", ExecutionTemplate: "api_key"}, "auto"); err == nil {
			t.Fatal("price-only platform supplied an execution template")
		}
	}
	c := routingbundle.Catalog{Models: []routingbundle.Model{{Pricing: price}}}
	d, executors, err := m.DiscoverExecution(t.Context(), c)
	if err != nil || !d.CoversPrices(c) || len(executors) != 0 {
		t.Fatal(executors, err)
	}
}

func TestDiscoveryWithoutClaudeGateway(t *testing.T) {
	manager := &Manager{}
	catalog := routingbundle.Catalog{
		Models: []routingbundle.Model{{Pricing: routingbundle.Price{Scheme: "claude.messages.tokens", Version: 1}}},
		Requests: []routingbundle.RequestModel{{Layers: []routingbundle.RouteLayer{{
			Routes: []routingbundle.Route{{Platform: "claude"}},
		}}}},
	}
	d, executors, err := manager.DiscoverExecution(t.Context(), catalog)
	if err != nil || len(executors) != 0 || !d.CoversPrices(catalog) {
		t.Fatal(executors, err)
	}
	if _, err := d.MeterScheme("claude.messages.tokens", 99); err == nil {
		t.Fatal("accepted unknown meter version")
	}
}

func TestDiscoverySubstitutesOnlyCandidateGeneration(t *testing.T) {
	instance := func(name string) *PluginInstance {
		d := testExecutionDescription()
		d.Templates[0].ID = "api_key"
		return &PluginInstance{Name: name, Platform: name, Gateway: &sdkgrpc.GatewayGRPCClient{}, executionSpec: &d}
	}
	old, other, candidate := instance("a"), instance("b"), instance("a")
	m := &Manager{instances: map[string]*PluginInstance{"a": old, "b": other}}
	catalog := routingbundle.Catalog{Requests: []routingbundle.RequestModel{{Layers: []routingbundle.RouteLayer{{
		Routes: []routingbundle.Route{{Platform: "a"}, {Platform: "b"}},
	}}}}}
	_, staged, err := m.discoverExecution(t.Context(), catalog, candidate)
	if err != nil || staged["a"] != candidate || staged["b"] != other {
		t.Fatal("wrong candidate generation", err)
	}
	_, live, err := m.DiscoverExecution(t.Context(), catalog)
	if err != nil || live["a"] != old || live["b"] != other {
		t.Fatal("preflight changed live discovery", err)
	}
}

func TestExecutionPlatformsReturnsDistinctGatewayPlatforms(t *testing.T) {
	m := &Manager{instances: map[string]*PluginInstance{
		"openai-a": {Platform: "openai", Gateway: &sdkgrpc.GatewayGRPCClient{}},
		"openai-b": {Platform: "openai", Gateway: &sdkgrpc.GatewayGRPCClient{}},
		"claude":   {Platform: "claude"},
		"empty":    {Platform: "", Gateway: &sdkgrpc.GatewayGRPCClient{}},
	}}
	got := m.ExecutionPlatforms()
	if len(got) != 1 || got[0] != "openai" {
		t.Fatalf("ExecutionPlatforms() = %v, want [openai]", got)
	}
}

func TestExecutionPlatformsIsSorted(t *testing.T) {
	m := &Manager{instances: map[string]*PluginInstance{
		"z": {Platform: "zhipu", Gateway: &sdkgrpc.GatewayGRPCClient{}},
		"a": {Platform: "anthropic", Gateway: &sdkgrpc.GatewayGRPCClient{}},
	}}
	got := m.ExecutionPlatforms()
	if len(got) != 2 || got[0] != "anthropic" || got[1] != "zhipu" {
		t.Fatalf("ExecutionPlatforms() = %v, want [anthropic zhipu]", got)
	}
}
