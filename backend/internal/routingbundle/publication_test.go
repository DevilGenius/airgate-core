package routingbundle

import (
	"context"
	"encoding/json"
	"errors"
	"testing"
)

type memoryPublication struct {
	catalog    Catalog
	active     Active
	state      string
	artifact   StoredArtifact
	publishes  int
	prepareErr error
}

func (m *memoryPublication) Active(context.Context) (Active, error) { return m.active, nil }
func (m *memoryPublication) LoadSource(context.Context, int64) (Catalog, string, error) {
	return m.catalog, m.state, nil
}
func (m *memoryPublication) Artifact(context.Context, int64) (StoredArtifact, error) {
	return m.artifact, nil
}
func (m *memoryPublication) Prepare(_ context.Context, _ int64, a Artifact) error {
	if m.prepareErr != nil {
		return m.prepareErr
	}
	h, data, err := digest(a)
	if err != nil {
		return err
	}
	_, requirements, err := digest(a.Requirements)
	if err != nil {
		return err
	}
	m.artifact = StoredArtifact{Compiler: a.Compiler, SourceDigest: a.SourceDigest, ArtifactDigest: h, Requirements: requirements, Artifact: data}
	m.state = "prepared"
	return nil
}
func (m *memoryPublication) Publish(_ context.Context, id, generation int64, _ string) (int64, error) {
	if m.active.Generation != generation {
		return 0, errors.New("CAS conflict")
	}
	m.publishes++
	m.active = Active{BundleID: id, Generation: generation + 1}
	m.state = "published"
	return generation + 1, nil
}

type testCoordinator struct{ err error }

func (c testCoordinator) WithReady(ctx context.Context, _ Release, commit func(context.Context) error) error {
	if c.err != nil {
		return c.err
	}
	return commit(ctx)
}

func TestPublicationAndCorruptionIsolation(t *testing.T) {
	ctx := context.Background()
	store := &memoryPublication{catalog: fixture(), state: "sealed"}
	runtime := &Runtime{}
	p := &Publisher{Store: store, Validation: testValidation{}, Runtime: runtime, Coordinator: testCoordinator{}}
	if err := p.Prepare(ctx, 1); err != nil {
		t.Fatal(err)
	}
	if _, err := runtime.Capture(0); !errors.Is(err, ErrNotReady) {
		t.Fatal("prepare activated runtime")
	}
	result, err := p.Publish(ctx, 1, 0, "operation")
	if err != nil || !result.Applied || result.Generation != 1 {
		t.Fatalf("%+v %v", result, err)
	}
	inflight, err := runtime.Capture(1)
	if err != nil {
		t.Fatal(err)
	}
	store.catalog.Prices[0].Rates[0].Amount = "999"
	if err := p.Reconcile(ctx); err == nil {
		t.Fatal("tampered source accepted")
	}
	if _, err := runtime.Capture(0); !errors.Is(err, ErrNotReady) {
		t.Fatal("bad active did not block new requests")
	}
	if _, err := inflight.Resolve(1, Request{Model: "a"}); err != nil {
		t.Fatal("in-flight snapshot invalidated")
	}
}

func TestPublicationRequiresCoordinatorAndSuccessfulPrepare(t *testing.T) {
	ctx := context.Background()
	store := &memoryPublication{catalog: fixture(), state: "sealed", prepareErr: errors.New("database failure")}
	p := &Publisher{Store: store, Validation: testValidation{}, Runtime: &Runtime{}}
	if err := p.Prepare(ctx, 1); err == nil {
		t.Fatal("persistence failure ignored")
	}
	if store.state != "sealed" || store.active.Generation != 0 {
		t.Fatal("failed prepare activated bundle")
	}
	store.prepareErr = nil
	if err := p.Prepare(ctx, 1); err != nil {
		t.Fatal(err)
	}
	if _, err := p.Publish(ctx, 1, 0, "operation"); err == nil {
		t.Fatal("missing coordinator accepted")
	}
	p.Coordinator = testCoordinator{err: errors.New("node not ready")}
	if _, err := p.Publish(ctx, 1, 0, "operation"); err == nil {
		t.Fatal("unready node accepted")
	}
	if store.publishes != 0 {
		t.Fatal("committed before readiness")
	}
}

func TestArtifactJSONBNormalizationAndContract(t *testing.T) {
	c := fixture()
	_, a, err := compileArtifact(c, testValidation{})
	if err != nil {
		t.Fatal(err)
	}
	h, data, err := digest(a)
	if err != nil {
		t.Fatal(err)
	}
	_, requirements, _ := digest(a.Requirements)
	var object any
	if err := json.Unmarshal(data, &object); err != nil {
		t.Fatal(err)
	}
	indented, err := json.MarshalIndent(object, "", "  ")
	if err != nil {
		t.Fatal(err)
	}
	stored := StoredArtifact{Compiler: CompilerVersion, SourceDigest: a.SourceDigest, ArtifactDigest: h, Requirements: requirements, Artifact: indented}
	if _, err := Verify(c, stored, testValidation{}); err != nil {
		t.Fatal(err)
	}
	stored.Requirements = []byte(`{"execution_contract":999}`)
	if _, err := Verify(c, stored, testValidation{}); err == nil {
		t.Fatal("unsupported contract accepted")
	}
}

func TestDraftDoesNotBootAsActive(t *testing.T) {
	store := &memoryPublication{catalog: fixture(), state: "draft", active: Active{BundleID: 1, Generation: 1}}
	p := &Publisher{Store: store, Validation: testValidation{}, Runtime: &Runtime{}}
	if err := p.Reconcile(context.Background()); err == nil {
		t.Fatal("draft accepted as active")
	}
}
