package routingbundle

import (
	"context"
	"encoding/json/jsontext"
	"encoding/json/v2"
	"errors"
	"strings"
	"testing"

	"github.com/DevilGenius/airgate-sdk/execution"
	"github.com/DevilGenius/airgate-sdk/protocol/generation"
)

type memoryPublication struct {
	catalog  Catalog
	bindings []GroupBinding
	state    string
	artifact StoredArtifact
}

type capturedExecutor struct{ execution.Executor }

func TestReconcileSwapsConfigurationAndExecutorsTogether(t *testing.T) {
	ctx := context.Background()
	store := &memoryPublication{catalog: fixture(), state: "draft"}
	runtime := &Runtime{}
	first, second := &capturedExecutor{}, &capturedExecutor{}
	handles := map[string]execution.Executor{"openai": first, "claude": first}
	p := &Publisher{Store: store, Runtime: runtime, Discover: func(context.Context, Catalog) (Validation, map[string]execution.Executor, error) {
		return testValidation{}, handles, nil
	}}
	if err := prepareTestArtifact(p, store); err != nil {
		t.Fatal(err)
	}
	store.state, store.bindings = "published", []GroupBinding{{GroupID: 1, BundleID: 1, Revision: 1}}
	if err := p.Reconcile(ctx); err != nil {
		t.Fatal(err)
	}
	old, err := runtime.CaptureGroup(1, 1)
	if err != nil {
		t.Fatal(err)
	}
	handles["openai"], handles["claude"] = second, second
	if err := p.Reconcile(ctx); err != nil {
		t.Fatal(err)
	}
	current, err := runtime.CaptureGroup(1, 1)
	if err != nil {
		t.Fatal(err)
	}
	oldPlan, _ := old.Resolve(Request{Model: "a"})
	newPlan, _ := current.Resolve(Request{Model: "a"})
	if oldPlan.Candidates[0].Executor() != first || newPlan.Candidates[0].Executor() != second {
		t.Fatal("configuration/executor root was mixed")
	}
	delete(handles, "openai")
	if err := p.Reconcile(ctx); err != nil {
		t.Fatal(err)
	}
	if retained, err := runtime.CaptureGroup(1, 1); err != nil || retained != current || runtime.Validated(1) {
		t.Fatal("failed discovery should retain the last usable snapshot without authorizing new bindings", err)
	}
	if oldPlan.Candidates[0].Executor() != first {
		t.Fatal("inflight executor replaced")
	}
}

func TestPublishWithDormantPlatformAndReconcile(t *testing.T) {
	c, full := automaticFixture(t)
	c.Models[0].Pricing.Scheme = generation.MessagesTokens
	c.Models[0].Pricing.Version = 1
	store := &memoryPublication{catalog: c, state: "published", bindings: []GroupBinding{{GroupID: 1, BundleID: 1, Revision: 1}}}
	openai := "provider-responses"
	claude := "provider-messages"
	current, err := NewDiscovery(nil)
	if err != nil {
		t.Fatal(err)
	}
	current.platforms[openai] = full.platforms[openai]
	key := schemeKey(generation.ChatTokens, 1)
	current.schemes[key] = full.schemes[key]
	handles := map[string]execution.Executor{openai: &capturedExecutor{}}
	p := &Publisher{Store: store, Runtime: &Runtime{}, Discover: func(context.Context, Catalog) (Validation, map[string]execution.Executor, error) {
		return current, handles, nil
	}}
	if err := prepareTestArtifact(p, store); err != nil {
		t.Fatal(err)
	}
	check := func(platforms ...string) {
		t.Helper()
		if err := p.Reconcile(t.Context()); err != nil {
			t.Fatal(err)
		}
		snapshot, err := p.Runtime.CaptureGroup(1, 1)
		if err != nil {
			t.Fatal(err)
		}
		plan, err := snapshot.Resolve(Request{Model: "retail", Protocol: "messages"})
		if len(platforms) == 0 {
			if !errors.Is(err, ErrDenied) {
				t.Fatalf("expected no available route, got %v", err)
			}
			return
		}
		if err != nil || len(plan.Candidates) != len(platforms) {
			t.Fatalf("got %d candidates, want %v: %v", len(plan.Candidates), platforms, err)
		}
		for i, platform := range platforms {
			if plan.Candidates[i].Platform != platform || plan.Candidates[i].Executor() != handles[platform] {
				t.Fatalf("wrong binding for %s", platform)
			}
		}
	}
	check(openai)
	current = full
	handles[claude] = &capturedExecutor{}
	check(claude, openai)
	current, err = NewDiscovery(nil)
	if err != nil {
		t.Fatal(err)
	}
	clear(handles)
	check()
}

func TestCanceledReconcileKeepsLoadedGroup(t *testing.T) {
	store := &memoryPublication{catalog: fixture(), state: "published", bindings: []GroupBinding{{GroupID: 1, BundleID: 1, Revision: 1}}}
	publisher := &Publisher{Store: store, Runtime: &Runtime{}, Validation: testValidation{}}
	if err := prepareTestArtifact(publisher, store); err != nil {
		t.Fatal(err)
	}
	if err := publisher.Reconcile(t.Context()); err != nil {
		t.Fatal(err)
	}
	loaded, err := publisher.Runtime.CaptureGroup(1, 1)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	publisher.RefreshCredentials = func(ctx context.Context) error {
		cancel()
		return ctx.Err()
	}
	if err := publisher.Reconcile(ctx); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
	if current, err := publisher.Runtime.CaptureGroup(1, 1); current != loaded || err != nil {
		t.Fatalf("canceled refresh replaced the running snapshot: %v", err)
	}
}

func (m *memoryPublication) PublishedVersions(context.Context) ([]int64, error) {
	if m.state != "published" {
		return nil, nil
	}
	return []int64{m.catalog.ID}, nil
}
func (m *memoryPublication) Bindings(context.Context) ([]GroupBinding, error) { return m.bindings, nil }
func (m *memoryPublication) LoadPublished(context.Context, int64) (Catalog, error) {
	if m.state != "published" {
		return Catalog{}, errors.New("bundle not published")
	}
	return m.catalog, nil
}
func (m *memoryPublication) Artifact(context.Context, int64) (StoredArtifact, error) {
	return m.artifact, nil
}

// Build stored bytes for reconciliation tests without pretending to publish.
func prepareTestArtifact(p *Publisher, m *memoryPublication) error {
	v, _, err := p.discover(context.Background(), m.catalog)
	if err != nil {
		return err
	}
	_, a, err := compileArtifact(m.catalog, v)
	if err != nil {
		return err
	}
	h, data, err := digest(a)
	if err != nil {
		return err
	}
	m.artifact = StoredArtifact{Compiler: a.Compiler, SourceDigest: a.SourceDigest, ArtifactDigest: h, Artifact: data}
	return nil
}

func TestPublicationAndCorruptionIsolation(t *testing.T) {
	ctx := context.Background()
	store := &memoryPublication{catalog: fixture(), state: "draft"}
	runtime := &Runtime{}
	p := &Publisher{Store: store, Validation: testValidation{}, Runtime: runtime}
	if err := prepareTestArtifact(p, store); err != nil {
		t.Fatal(err)
	}
	if _, err := runtime.CaptureGroup(1, 0); !errors.Is(err, ErrNotReady) {
		t.Fatal("prepare activated runtime")
	}
	store.state, store.bindings = "published", []GroupBinding{{GroupID: 1, BundleID: 1, Revision: 1}}
	if err := p.Reconcile(ctx); err != nil {
		t.Fatal(err)
	}
	inflight, err := runtime.CaptureGroup(1, 1)
	if err != nil {
		t.Fatal(err)
	}
	store.catalog.Models[0].Pricing.Rates[0].Amount = "999"
	if err := p.Reconcile(ctx); err != nil {
		t.Fatal(err)
	}
	if _, err := runtime.CaptureGroup(1, 0); !errors.Is(err, ErrNotReady) {
		t.Fatal("bad active did not block new requests")
	}
	if _, err := inflight.Resolve(Request{Model: "a"}); err != nil {
		t.Fatal("in-flight snapshot invalidated")
	}
}

func TestDraftPublicationRequiresValidOperation(t *testing.T) {
	p := &Publisher{Runtime: &Runtime{}}
	if _, err := p.PublishDraft(context.Background(), nil, 1, 1, "invalid-uuid"); err == nil {
		t.Fatal("invalid operation accepted")
	}
}
func TestCanonicalJSONPreservesLargeIDsAndSortsNestedObjects(t *testing.T) {
	got, err := canonical([]byte(`{ "z": 1, "a": {"z": 9007199254740993, "a": 1.2500} }`))
	if err != nil || string(got) != `{"a":{"a":1.2500,"z":9007199254740993},"z":1}` {
		t.Fatalf("canonical JSON: %s (%v)", got, err)
	}
	if _, err := canonical([]byte(`{"x":1,"x":2}`)); err == nil {
		t.Fatal("ambiguous object accepted")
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
	if strings.Contains(string(data), `"requirements"`) {
		t.Fatal("new publication includes protocol requirements")
	}
	var object any
	if err := json.Unmarshal(data, &object); err != nil {
		t.Fatal(err)
	}
	indented, err := json.Marshal(object, jsontext.WithIndent("  "), json.Deterministic(true))
	if err != nil {
		t.Fatal(err)
	}
	stored := StoredArtifact{Compiler: CompilerVersion, SourceDigest: a.SourceDigest, ArtifactDigest: h, Artifact: indented}
	if _, err := Verify(c, stored, testValidation{}); err != nil {
		t.Fatal(err)
	}
	stored.ArtifactDigest = "corrupt"
	if _, err := Verify(c, stored, testValidation{}); err == nil {
		t.Fatal("corrupt receipt accepted")
	}
}

func TestDraftDoesNotBootAsActive(t *testing.T) {
	store := &memoryPublication{catalog: fixture(), state: "draft", bindings: []GroupBinding{{GroupID: 1, BundleID: 1, Revision: 1}}}
	p := &Publisher{Store: store, Validation: testValidation{}, Runtime: &Runtime{}}
	if err := p.Reconcile(context.Background()); err != nil {
		t.Fatal(err)
	}
	if _, err := p.Runtime.CaptureGroup(1, 0); !errors.Is(err, ErrNotReady) {
		t.Fatal("draft admitted", err)
	}
}
