package attempt

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json/v2"
	"testing"

	"github.com/go-redis/redismock/v9"

	"github.com/DevilGenius/airgate-core/internal/routegraph"
	"github.com/DevilGenius/airgate-core/internal/scheduler"
)

func TestContinuationNarrowsLivePoolAcrossRetries(t *testing.T) {
	snap, req, r := localRoutingFixture(t, 3, false)
	plan, err := snap.Resolve(req)
	if err != nil {
		t.Fatal(err)
	}
	group := routegraph.Group(r.GroupID)
	binding := plan.Candidates[0]
	accounts, endpoint := r.EligibleAccounts(group, binding)
	if len(accounts) != 3 {
		t.Fatal(accounts)
	}
	target := accounts[1]
	rdb, mock := redismock.NewClientMock()
	t.Cleanup(func() { _ = rdb.Close() })
	r.Scheduler = scheduler.NewScheduler(nil, rdb)
	bound := routeTarget(target.Account, endpoint)
	sum := sha256.Sum256([]byte("prior"))
	bound.Anchor = hex.EncodeToString(sum[:])
	raw, _ := json.Marshal(bound)
	mock.Regexp().ExpectGet(`^ag:routing:affinity:.*:state:responses:`).SetVal(string(raw))
	r.Affinity, err = r.Scheduler.ResolveAffinity(t.Context(), "scope", "responses", "session", "prior", false)
	if err != nil {
		t.Fatal(err)
	}
	got, _ := r.EligibleAccounts(group, binding)
	if len(got) != 1 || got[0] != target {
		t.Fatal("not pinned", got)
	}
	got, _ = r.eligibleAccounts(group, &binding, map[int]bool{target.ID: true})
	if len(got) != 0 {
		t.Fatal("excluded credential allowed state to migrate", got)
	}
	r.Filter = func(f UpstreamFacts) bool { return f.AccountID != target.ID }
	got, _ = r.EligibleAccounts(group, binding)
	if len(got) != 0 {
		t.Fatal("affinity overrode authorization", got)
	}
	r.Filter = nil
	other := *target.Account
	other.Credentials = map[string]string{"base_url": "https://other.invalid"}
	if r.acceptsState(&other, endpoint) {
		t.Fatal("anchor followed a changed endpoint")
	}
	endpoint.Protocol = "chat"
	if r.acceptsState(target.Account, endpoint) {
		t.Fatal("anchor entered a bridge")
	}
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatal(err)
	}
}
