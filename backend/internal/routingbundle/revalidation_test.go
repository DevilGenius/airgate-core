package routingbundle

import (
	"context"
	"encoding/json/v2"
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
		if retained, err := p.Runtime.CaptureGroup(group, 1); err != nil || retained != old || p.Runtime.Validated(1) {
			t.Fatal("failed recompile lost serving snapshot or allowed new bindings", group, err)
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

func TestHistoricalReceiptRecompilesWithoutRepublishing(t *testing.T) {
	store := &memoryPublication{catalog: fixture(), state: "published", bindings: []GroupBinding{{GroupID: 1, BundleID: 1, Revision: 1}}}
	p := Publisher{Runtime: &Runtime{}, Store: store, Validation: testValidation{}}
	if err := prepareTestArtifact(&p, store); err != nil {
		t.Fatal(err)
	}
	currentDigest := store.artifact.ArtifactDigest
	var receipt Artifact
	if err := json.Unmarshal(store.artifact.Artifact, &receipt); err != nil {
		t.Fatal(err)
	}
	receipt.Compiler = "previous-compiler"
	receipt.Requirements.ExecutionContract = 1
	store.artifact.Compiler = receipt.Compiler
	var err error
	_, store.artifact.Requirements, err = digest(receipt.Requirements)
	if err != nil {
		t.Fatal(err)
	}
	store.artifact.ArtifactDigest, store.artifact.Artifact, err = digest(receipt)
	if err != nil {
		t.Fatal(err)
	}
	historicalDigest := store.artifact.ArtifactDigest
	if err := p.Reconcile(t.Context()); err != nil {
		t.Fatal(err)
	}
	snapshot, err := p.Runtime.CaptureGroup(1, 1)
	if err != nil || snapshot.digest != currentDigest || historicalDigest == currentDigest || store.artifact.ArtifactDigest != historicalDigest {
		t.Fatal("historical publication and live plan must have independent digests", err)
	}
	store.artifact.Compiler = CompilerVersion
	if err := p.Reconcile(t.Context()); err != nil {
		t.Fatal(err)
	}
	if _, err := p.Runtime.CaptureGroup(1, 1); !errors.Is(err, ErrNotReady) {
		t.Fatal("mismatched receipt retained a stale plan")
	}
}

func TestRefreshFailureRetainsOnlyExistingGrants(t *testing.T) {
	store := &memoryPublication{catalog: fixture(), state: "published", bindings: []GroupBinding{{GroupID: 1, BundleID: 1, Revision: 1}, {GroupID: 2, BundleID: 1, Revision: 1}}}
	p := Publisher{Runtime: &Runtime{}, Store: store, Validation: testValidation{}}
	if err := prepareTestArtifact(&p, store); err != nil {
		t.Fatal(err)
	}
	if err := p.Reconcile(t.Context()); err != nil {
		t.Fatal(err)
	}
	old, _ := p.Runtime.CaptureGroup(1, 1)
	p.Runtime.InvalidateBindings([]GroupBinding{{GroupID: 2, Revision: 2}})
	p.RefreshCredentials = func(context.Context) error { return errors.New("database unavailable") }
	if err := p.Reconcile(t.Context()); err == nil {
		t.Fatal("expected database error")
	}
	if current, err := p.Runtime.CaptureGroup(1, 1); err != nil || current != old {
		t.Fatal("lost working group", err)
	}
	if _, err := p.Runtime.CaptureGroup(2, 0); !errors.Is(err, ErrDenied) {
		t.Fatal("unbound group still admitted", err)
	}
	p.RefreshCredentials = nil
	p.Validation = nil
	store.bindings[0].Revision++
	if err := p.Reconcile(t.Context()); err != nil {
		t.Fatal(err)
	}
	if _, err := p.Runtime.CaptureGroup(1, 1); !errors.Is(err, ErrNotReady) {
		t.Fatal("retained a superseded grant", err)
	}
}

func TestGatewayActivationStagesBeforeSwitch(t *testing.T) {
	store := &memoryPublication{catalog: fixture(), state: "published", bindings: []GroupBinding{{GroupID: 1, BundleID: 1, Revision: 1}, {GroupID: 2, BundleID: 1, Revision: 1}}}
	p := Publisher{Runtime: &Runtime{}, Store: store, Validation: testValidation{}}
	if err := prepareTestArtifact(&p, store); err != nil {
		t.Fatal(err)
	}
	if err := p.Reconcile(t.Context()); err != nil {
		t.Fatal(err)
	}
	old := p.Runtime.root.Load()
	candidate := &capturedExecutor{}
	var loads int
	bad := testMeterScheme()
	bad.Dimensions = append(bad.Dimensions, "output")
	var validation Validation = schemaValidation{schema: bad}
	discover := func(context.Context, Catalog) (Validation, map[string]execution.Executor, error) {
		loads++
		return validation, map[string]execution.Executor{"openai": candidate, "claude": candidate}, nil
	}
	err := p.ActivateGateway(t.Context(), discover, func(func()) error {
		t.Fatal("invalid candidate activated")
		return nil
	})
	if err == nil || p.Runtime.root.Load() != old {
		t.Fatal("failed preflight changed root", err)
	}
	validation = testValidation{}
	err = p.ActivateGateway(t.Context(), discover, func(func()) error { return errors.New("manifest write failed") })
	if err == nil || p.Runtime.root.Load() != old {
		t.Fatal("failed activation changed root", err)
	}
	loads = 0
	err = p.ActivateGateway(t.Context(), discover, func(install func()) error {
		if p.Runtime.root.Load() != old {
			t.Fatal("candidate visible before commit")
		}
		install()
		return nil
	})
	root := p.Runtime.root.Load()
	if err != nil || loads != 1 || root == old || root.groups[1].snapshot != root.groups[2].snapshot || root.groups[1].snapshot.executors["openai"] != candidate {
		t.Fatal("non-atomic activation", err, loads)
	}
}

type leasedTestExecutor struct {
	execution.Executor
	available bool
	refs      int
}

func (e *leasedTestExecutor) ExecutionAvailable() bool { return e.available }

func (e *leasedTestExecutor) PinExecution() (execution.Executor, func(), bool) {
	if !e.available {
		return nil, nil, false
	}
	e.refs++
	return &capturedExecutor{}, func() { e.refs-- }, true
}

func TestSnapshotPinsAndReleasesAllGenerations(t *testing.T) {
	a, b := &leasedTestExecutor{available: true}, &leasedTestExecutor{available: true}
	s := &Snapshot{executors: map[string]execution.Executor{"a": a, "b": b}}
	view, release, ok := s.PinExecutors()
	if !ok || view.executors["a"] == a || view.executors["b"] == b || s.executors["a"] != a || a.refs != 1 || b.refs != 1 {
		t.Fatal("pinning must isolate request handles")
	}
	release()
	b.available = false
	if _, _, ok := s.PinExecutors(); ok || a.refs != 0 || b.refs != 0 {
		t.Fatal("partial pin retained a process")
	}
	prior := &runtimeRoot{groups: map[int64]groupRoute{1: {bundleID: 1, revision: 1, snapshot: s}}}
	next := &runtimeRoot{groups: map[int64]groupRoute{}}
	next.retain(prior, GroupBinding{GroupID: 1, BundleID: 1, Revision: 1})
	if next.groups[1].snapshot != nil {
		t.Fatal("retained a retired process")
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
