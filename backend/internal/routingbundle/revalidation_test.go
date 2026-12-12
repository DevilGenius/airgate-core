package routingbundle

import (
	"context"
	"errors"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/DevilGenius/airgate-sdk/execution"
)

// The persisted publication never changes across these plugin generations.
func TestPublishedValidationFollowsGatewayReload(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	store := &memoryPublication{catalog: fixture(), state: "published", bindings: []GroupBinding{{GroupID: 19, BundleID: 1, Revision: 1}, {GroupID: 20, BundleID: 1, Revision: 1}}}
	changes := make(chan struct{}, 1)
	var generation, loads atomic.Int32
	first, second := &capturedExecutor{}, &capturedExecutor{}
	p := Publisher{Runtime: &Runtime{}, Store: store, ExecutionChanges: changes, Discover: func(context.Context, Catalog) (Validation, map[string]execution.Executor, error) {
		loads.Add(1)
		v := schemaValidation{schema: testMeterScheme()}
		handle := first
		switch generation.Load() {
		case 1:
			v.schema.Dimensions = []string{"input", "output"}
		case 2:
			v.schema.Observations = []string{"reasoning_tokens"}
			handle = second
		}
		return v, map[string]execution.Executor{"openai": handle, "claude": handle}, nil
	}}
	if err := prepareTestArtifact(&p, store); err != nil {
		t.Fatal(err)
	}
	loads.Store(0)
	if err := p.Reconcile(ctx); err != nil {
		t.Fatal(err)
	}
	old, err := p.Runtime.CaptureGroup(19, 1)
	if err != nil || loads.Load() != 1 {
		t.Fatal(err, loads.Load())
	}
	oldDigest := store.artifact.ArtifactDigest
	if old.digest != oldDigest {
		t.Fatal("unexpected startup digest")
	}
	done := make(chan struct{})
	go func() { defer close(done); p.Watch(ctx, time.Hour, nil) }()
	defer func() { cancel(); <-done }()
	wait := func(want string) {
		t.Helper()
		items := []DraftSummary{{VersionID: 1}, {VersionID: 2}}
		deadline := time.Now().Add(3 * time.Second)
		for time.Now().Before(deadline) {
			p.Runtime.Annotate(items)
			if items[1].ValidationStatus != "pending" {
				t.Fatal("stale verdict on new version", items)
			}
			if items[0].ValidationStatus == want {
				if (want == "failed") != strings.Contains(items[0].ValidationError, "missing price") {
					t.Fatal(items)
				}
				return
			}
			time.Sleep(time.Millisecond)
		}
		t.Fatal("timed out waiting for validation", want, items)
	}
	generation.Store(1)
	changes <- struct{}{}
	wait("failed")
	for _, group := range []int64{19, 20} {
		if _, err := p.Runtime.CaptureGroup(group, 1); !errors.Is(err, ErrNotReady) {
			t.Fatal("invalid bundle still routed", group, err)
		}
	}
	generation.Store(2)
	changes <- struct{}{}
	wait("passed")
	fresh, err := p.Runtime.CaptureGroup(20, 1)
	if err != nil || fresh.ID() != old.ID() || fresh.digest == old.digest || store.artifact.ArtifactDigest != oldDigest || loads.Load() != 3 {
		t.Fatal("failed to recompile in place", err, loads.Load())
	}
	for shot, expected := range map[*Snapshot]*capturedExecutor{old: first, fresh: second} {
		plan, err := shot.Resolve(Request{Model: "a"})
		if err != nil || plan.RuntimeDigest != shot.digest || plan.Candidates[0].Executor() != expected {
			t.Fatal("mixed pricing or executor generation", err)
		}
	}
}

func TestCorruptPublicationCannotBeRecompiled(t *testing.T) {
	store := &memoryPublication{catalog: fixture(), state: "published"}
	p := Publisher{Runtime: &Runtime{}, Store: store, Validation: testValidation{}}
	if err := prepareTestArtifact(&p, store); err != nil {
		t.Fatal(err)
	}
	store.artifact.ArtifactDigest = strings.Repeat("0", 64)
	if err := p.Reconcile(t.Context()); err != nil {
		t.Fatal(err)
	}
	items := []DraftSummary{{VersionID: 1}}
	p.Runtime.Annotate(items)
	if items[0].ValidationStatus != "failed" || !strings.Contains(items[0].ValidationError, "checksum") {
		t.Fatal(items)
	}
	if err := prepareTestArtifact(&p, store); err != nil {
		t.Fatal(err)
	}
	if err := p.reconcile(t.Context(), false); err != nil {
		t.Fatal(err)
	}
	p.Runtime.Annotate(items)
	if items[0].ValidationStatus != "passed" || items[0].ValidationError != "" {
		t.Fatal(items)
	}
	if _, err := p.Runtime.CaptureGroup(1, 0); !errors.Is(err, ErrDenied) {
		t.Fatal("unbound publication activated")
	}
}
