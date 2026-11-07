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
	activate := func(id, generation int64) {
		t.Helper()
		c := fixture()
		c.ID = id
		snapshot, artifact, err := compileArtifact(c, testValidation{})
		if err != nil {
			t.Fatal(err)
		}
		hash, _, err := digest(artifact)
		if err != nil {
			t.Fatal(err)
		}
		if err := gate.WithReady(context.Background(), Release{id, artifact.SourceDigest, hash}, func(context.Context) error {
			return runtime.Replace(map[int64]*Snapshot{id: snapshot}, []GroupBinding{{GroupID: 1, BundleID: id, Revision: generation}})
		}); err != nil {
			t.Fatal(err)
		}
	}
	activate(1, 1)
	captured, err := gate.CaptureGroup(1, 1)
	if err != nil {
		t.Fatal(err)
	}
	activate(2, 2)
	if _, err := gate.CaptureGroup(1, 1); !errors.Is(err, ErrNotReady) {
		t.Fatal("old ingress version accepted")
	}
	if _, err := captured.Resolve(Request{Model: "a"}); err != nil {
		t.Fatal("publication invalidated captured request", err)
	}
}
