package routingbundle

import (
	"errors"
	"slices"
	"testing"

	"github.com/DevilGenius/airgate-sdk/execution"
)

func TestHostCatalogSeparatesPermissionsAliasesAndProbeModels(t *testing.T) {
	makeBundle := func(id int64, alias, physical string) *Snapshot {
		c := fixture()
		c.ID = id
		c.Requests = []RequestModel{{Key: alias, PriceModel: "a", Layers: c.Requests[0].Layers[:1]}}
		c.Requests[0].Layers[0].Routes[0].UpstreamModel = physical
		s, err := Compile(c, responsePaths{})
		if err != nil {
			t.Fatal(err)
		}
		s.executors = map[string]execution.Executor{c.Requests[0].Layers[0].Routes[0].Platform: &capturedExecutor{}}
		return s
	}
	public, private := makeBundle(1, "public", "Provider/NEW"), makeBundle(2, "secret", "Provider/Private")
	r := &Runtime{}
	if err := r.Replace(map[int64]*Snapshot{1: public, 2: private}, []GroupBinding{{GroupID: 1, BundleID: 1, Revision: 1}, {GroupID: 2, BundleID: 1, Revision: 1}, {GroupID: 3, BundleID: 2, Revision: 1}}); err != nil {
		t.Fatal(err)
	}
	allow := func(id int64) bool { return id == 2 }
	platform := fixture().Requests[0].Layers[0].Routes[0].Platform
	if !public.HasHostPool("/v1/chat/completions", "PUBLIC", func(p, _, _, model string) bool { return p == platform && model == "Provider/NEW" }) || public.HasHostPool("/wrong", "public", func(_, _, _, _ string) bool { return true }) {
		t.Fatal("incorrect model/endpoint pool index")
	}
	models, err := r.RequestModels(allow, platform, "generate")
	if err != nil || !slices.Equal(models, []string{"public"}) {
		t.Fatal(models, err)
	}
	if m, err := r.RequestModels(allow, platform, "image"); err != nil || len(m) != 0 {
		t.Fatal(m, err)
	}
	if m := r.ProbeModels(platform, 2); !slices.Equal(m, []string{"Provider/NEW"}) {
		t.Fatal(m)
	}
	priority := func(id int64) (int, float64, bool) { return int(id), float64(id), id != 3 }
	for _, tc := range []struct{ requested, want int64 }{{0, 2}, {1, 1}, {2, 2}} {
		routes, err := r.HostRoutes(tc.requested, "/v1/chat/completions", "public", priority)
		if err != nil || routes[0].GroupID != tc.want || routes[0].Snapshot.ID() != 1 || tc.requested != 0 && len(routes) != 1 {
			t.Fatal(routes, err)
		}
	}
	if _, err := r.HostRoutes(3, "/v1/chat/completions", "secret", priority); !errors.Is(err, ErrDenied) {
		t.Fatal(err)
	}
	if _, err := r.HostRoutes(3, "/v1/chat/completions", "public", priority); !errors.Is(err, ErrDenied) {
		t.Fatal("explicit group silently replaced", err)
	}
	cheaper, err := r.HostRoutes(0, "/v1/chat/completions", "public", func(id int64) (int, float64, bool) { return 7, 1 / float64(id), true })
	if err != nil || len(cheaper) != 2 || cheaper[0].GroupID != 2 {
		t.Fatal(cheaper, err)
	}
	tied, err := r.HostRoutes(0, "/v1/chat/completions", "public", func(id int64) (int, float64, bool) {
		if id == 3 {
			t.Fatal("unrelated group visited")
		}
		return 7, 1, true
	})
	if err != nil || len(tied) != 2 || tied[0].GroupID == tied[1].GroupID {
		t.Fatal(tied, err)
	}
	r.InvalidateBindings([]GroupBinding{{GroupID: 1, Revision: 2}})
	left, err := r.HostRoutes(0, "/v1/chat/completions", "public", priority)
	if err != nil || len(left) != 1 || left[0].GroupID != 2 || len(tied) != 2 {
		t.Fatal(left, err)
	}
	r.Block("offline")
	if _, err := r.RequestModels(allow, platform, ""); !errors.Is(err, ErrNotReady) {
		t.Fatal(err)
	}
}

func TestHostRoutesRejectsFailedGroupWithSnapshot(t *testing.T) {
	c := fixture()
	c.ID = 1
	c.Requests = []RequestModel{{Key: "public", PriceModel: "a", Layers: c.Requests[0].Layers[:1]}}
	s, err := Compile(c, responsePaths{})
	if err != nil {
		t.Fatal(err)
	}
	s.executors = map[string]execution.Executor{c.Requests[0].Layers[0].Routes[0].Platform: &capturedExecutor{}}

	r := &Runtime{}
	r.root.Store((&runtimeRoot{
		groups: map[int64]groupRoute{
			1: {bundleID: 1, revision: 1, snapshot: s, failure: "validation failed"},
			2: {bundleID: 1, revision: 1, snapshot: s},
		},
		checks: map[int64]string{1: "validation failed"},
	}).indexed())
	allowAll := func(id int64) (int, float64, bool) { return int(id), 1, true }

	// Explicit failed group must return ErrDenied and never degrade to another healthy group.
	if routes, err := r.HostRoutes(1, "/v1/chat/completions", "public", allowAll); !errors.Is(err, ErrDenied) || len(routes) != 0 {
		t.Fatalf("explicit failed group: routes=%v err=%v", routes, err)
	}
	// Auto selection excludes the failed group and keeps only the healthy group.
	auto, err := r.HostRoutes(0, "/v1/chat/completions", "public", allowAll)
	if err != nil || len(auto) != 1 || auto[0].GroupID != 2 {
		t.Fatalf("auto selection with failed group: routes=%v err=%v", auto, err)
	}
	// Republishing clears failure and restores routing for both explicit and automatic selection.
	r.swapPublished(1, s)
	explicit, err := r.HostRoutes(1, "/v1/chat/completions", "public", allowAll)
	if err != nil || len(explicit) != 1 || explicit[0].GroupID != 1 {
		t.Fatalf("republished explicit group: routes=%v err=%v", explicit, err)
	}
	autoAfter, err := r.HostRoutes(0, "/v1/chat/completions", "public", allowAll)
	if err != nil || len(autoAfter) != 2 {
		t.Fatalf("republished auto selection: routes=%v err=%v", autoAfter, err)
	}
}
