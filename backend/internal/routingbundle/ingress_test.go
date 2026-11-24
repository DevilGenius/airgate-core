package routingbundle

import (
	"errors"
	"testing"
)

func TestRuntimeSwapDoesNotInvalidateCapturedRequests(t *testing.T) {
	runtime := &Runtime{}
	activate := func(id, generation int64) {
		t.Helper()
		c := fixture()
		c.ID = id
		snapshot, err := Compile(c, testValidation{})
		if err != nil {
			t.Fatal(err)
		}
		if err := runtime.Replace(map[int64]*Snapshot{id: snapshot}, []GroupBinding{{GroupID: 1, BundleID: id, Revision: generation}}); err != nil {
			t.Fatal(err)
		}
	}
	activate(1, 1)
	captured, err := runtime.CaptureGroup(1, 1)
	if err != nil {
		t.Fatal(err)
	}
	activate(2, 2)
	if _, err := runtime.CaptureGroup(1, 1); !errors.Is(err, ErrNotReady) {
		t.Fatal("old ingress version accepted")
	}
	if _, err := captured.Resolve(Request{Model: "a"}); err != nil {
		t.Fatal("publication invalidated captured request", err)
	}
}
