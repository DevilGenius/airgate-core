package routingbundle

import (
	"github.com/DevilGenius/airgate-sdk/execution"
	"github.com/DevilGenius/airgate-sdk/protocol"
	"testing"
)

type customNativeValidation struct {
	testValidation
	conflict bool
}

func (v customNativeValidation) ResolveExecution(t Target, _ Channel, _ Model, _ protocol.ID) (ExecutionProfile, error) {
	id := protocol.ID("custom-protocol")
	if v.conflict && t.Key == "backup" {
		id = "different-protocol"
	}
	return ExecutionProfile{Signature: "custom", Endpoints: []execution.Endpoint{{Interface: protocol.Interface{Protocol: id, Operation: "generate", Transport: "http"}, HTTPPaths: []string{"/custom/generate"}}}}, nil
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
