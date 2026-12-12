package routingbundle

import "testing"

func TestBundleHasOneDSLIndependentOfGroups(t *testing.T) {
	c := fixture()
	snapshot, err := Compile(c, testValidation{})
	if err != nil {
		t.Fatal(err)
	}
	r := &Runtime{}
	if err := r.Replace(map[int64]*Snapshot{1: snapshot}, []GroupBinding{{GroupID: 1, BundleID: 1, Revision: 1}, {GroupID: 2, BundleID: 1, Revision: 1}}); err != nil {
		t.Fatal(err)
	}
	for _, id := range []int64{1, 2} {
		s, err := r.CaptureGroup(id, 0)
		if err != nil || s != snapshot {
			t.Fatal("bundle not shared", err)
		}
	}
	c.Requests[0].Contract = "missing"
	if _, err := Compile(c, testValidation{}); err == nil {
		t.Fatal("invalid DSL accepted")
	}
}
func TestPublishedSwapPreservesBoundGroupsAndInflightSnapshots(t *testing.T) {
	original, err := Compile(fixture(), testValidation{})
	if err != nil {
		t.Fatal(err)
	}
	catalog := fixture()
	catalog.ID = 3
	catalog.Targets[0].UpstreamModel = "new"
	next, err := Compile(catalog, testValidation{})
	if err != nil {
		t.Fatal(err)
	}
	r := &Runtime{}
	bindings := []GroupBinding{
		{GroupID: 1, BundleID: 1, Revision: 1},
		{GroupID: 2, BundleID: 1, Revision: 3, Priorities: map[int]int{10: 0}},
		{GroupID: 3, BundleID: 2, Revision: 1, Priorities: map[int]int{10: 5}},
	}
	if err := r.replace(map[int64]*Snapshot{1: original}, bindings, map[int64]string{2: "unavailable"}); err != nil {
		t.Fatal(err)
	}
	before := r.root.Load()
	r.swapPublished(1, next)
	if before.groups[1].snapshot != original || before.groups[2].snapshot.ID() != 1 {
		t.Fatal("mutated the previous root")
	}
	first, err := r.CaptureGroup(1, 1)
	if err != nil || first != next {
		t.Fatal("did not install new version", err)
	}
	second, err := r.CaptureGroup(2, 1)
	if err != nil || second.ID() != 3 || second.EffectivePriority(10, 50) != 0 {
		t.Fatal("lost priority", err)
	}
	if _, err := r.CaptureGroup(3, 2); err == nil {
		t.Fatal("changed unrelated configuration")
	}
	r.swapPublished(2, original)
	third, err := r.CaptureGroup(3, 2)
	if err != nil || third.EffectivePriority(10, 50) != 5 {
		t.Fatal("failed group did not recover with its priority", err)
	}
}

func TestOldConfigAndGroupFieldsRejected(t *testing.T) {
	for _, raw := range []string{`{"configs":[]}`, `{"groups":[]}`, `{"dsl":{}}`, `{"authorized_targets":[]}`, `{"models":[{"requestable":true}]}`} {
		var c Catalog
		if err := decodeStrict([]byte(raw), &c); err == nil {
			t.Fatal("old contract accepted")
		}
	}
}

func TestUnavailableBundleDoesNotBlockOtherGroups(t *testing.T) {
	s, err := Compile(fixture(), testValidation{})
	if err != nil {
		t.Fatal(err)
	}
	r := &Runtime{}
	if err := r.replace(map[int64]*Snapshot{1: s}, []GroupBinding{{GroupID: 1, BundleID: 1, Revision: 1}, {GroupID: 2, BundleID: 2, Revision: 1}}, map[int64]string{2: "contract unavailable"}); err != nil {
		t.Fatal(err)
	}
	if _, err := r.CaptureGroup(1, 1); err != nil {
		t.Fatal(err)
	}
	if _, err := r.CaptureGroup(2, 2); err == nil {
		t.Fatal("unavailable bundle admitted")
	}
}
