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
