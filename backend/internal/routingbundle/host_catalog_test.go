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
	priority := func(id int64) (int, bool) { return int(id), id != 3 }
	for _, tc := range []struct{ requested, want int64 }{{0, 2}, {1, 1}, {2, 2}} {
		id, s, err := r.CaptureRequest(tc.requested, "/v1/chat/completions", "public", priority)
		if err != nil || id != tc.want || s.ID() != 1 {
			t.Fatal(id, s, err)
		}
	}
	if _, _, err := r.CaptureRequest(3, "/v1/chat/completions", "secret", priority); !errors.Is(err, ErrDenied) {
		t.Fatal(err)
	}
	if _, _, err := r.CaptureRequest(3, "/v1/chat/completions", "public", priority); !errors.Is(err, ErrDenied) {
		t.Fatal("explicit group silently replaced", err)
	}
	r.Block("offline")
	if _, err := r.RequestModels(allow, platform, ""); !errors.Is(err, ErrNotReady) {
		t.Fatal(err)
	}
}
