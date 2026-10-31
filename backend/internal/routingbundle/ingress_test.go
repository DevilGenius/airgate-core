package routingbundle

import (
	"context"
	"errors"
	"testing"
)

func TestLocalIngressPublishesWithoutInvalidatingCapturedRequests(t *testing.T) {
	runtime := &Runtime{}
	gate, err := NewLocalIngress(runtime)
	if err != nil {
		t.Fatal(err)
	}
	store := &memoryPublication{catalog: fixture(), state: "sealed"}
	p := &Publisher{Store: store, Validation: testValidation{}, Runtime: runtime, Coordinator: gate}
	if err := p.Prepare(context.Background(), 1); err != nil {
		t.Fatal(err)
	}
	if _, err := p.Publish(context.Background(), 1, 0, "first"); err != nil {
		t.Fatal(err)
	}
	captured, err := gate.Capture(1)
	if err != nil {
		t.Fatal(err)
	}
	store.catalog.ID = 2
	store.state = "sealed"
	if err := p.Prepare(context.Background(), 2); err != nil {
		t.Fatal(err)
	}
	if _, err := p.Publish(context.Background(), 2, 1, "second"); err != nil {
		t.Fatal(err)
	}
	if _, err := gate.Capture(1); !errors.Is(err, ErrNotReady) {
		t.Fatal("old ingress version accepted")
	}
	if _, err := captured.Resolve(1, Request{Model: "a"}); err != nil {
		t.Fatal("publication invalidated captured request", err)
	}
}
