package routegraph

import (
	"testing"

	entsql "entgo.io/ent/dialect/sql"

	"github.com/DevilGenius/airgate-core/ent/migrate"
	"github.com/DevilGenius/airgate-core/internal/testdb"
)

func TestGroupPoolMembershipAcrossFullAndIncrementalRefresh(t *testing.T) {
	ctx := t.Context()
	defer SetSnapshotForTesting(nil)()
	db := testdb.OpenMemoryEnt(t, "named-pool-refresh", migrate.WithGlobalUniqueID(false))
	defer func() { _ = db.Close() }()
	a := db.Group.Create().SetName("A").SaveX(ctx)
	b := db.Group.Create().SetName("B").SaveX(ctx)
	first := db.Account.Create().SetName("one").SetPlatform("openai").SetType("apikey").AddGroupIDs(a.ID, b.ID).SaveX(ctx)
	second := db.Account.Create().SetName("two").SetPlatform("openai").SetType("apikey").AddGroupIDs(a.ID).SaveX(ctx)
	set := func(id, g int, pool string, priority int) {
		t.Helper()
		var result entsql.Result
		if err := db.Driver().Exec(ctx, `UPDATE account_groups SET pool_key=?,priority=? WHERE account_id=? AND group_id=?`, []any{pool, priority, id, g}, &result); err != nil {
			t.Fatal(err)
		}
	}
	set(first.ID, a.ID, "api-1", 0)
	set(first.ID, b.ID, "api-2", -7)
	set(second.ID, a.ID, "api-2", 90)
	check := func(g int, pool string, id, priority int) {
		t.Helper()
		accounts := Group(g).CredentialAccounts("openai", "apikey", pool, "astra")
		if len(accounts) != 1 || accounts[0].ID != id || accounts[0].Priority != priority {
			t.Fatalf("group %d pool %s: unexpected schedule %+v", g, pool, accounts)
		}
	}
	if err := RefreshSync(ctx, db); err != nil {
		t.Fatal(err)
	}
	check(a.ID, "api-1", first.ID, 0)
	check(a.ID, "api-2", second.ID, 90)
	check(b.ID, "api-2", first.ID, -7)
	before := Group(a.ID)
	if len(before.CredentialAccounts("openai", "apikey", "default", "astra")) != 0 {
		t.Fatal("unexpected wildcard pool")
	}
	set(first.ID, a.ID, "moved", 1)
	if err := RefreshAccount(ctx, db, first.ID); err != nil {
		t.Fatal(err)
	}
	check(a.ID, "moved", first.ID, 1)
	check(b.ID, "api-2", first.ID, -7)
	if Group(a.ID).CredentialAccount(first.ID, "openai", "apikey", "api-1", "astra") != nil || before.CredentialAccount(first.ID, "openai", "apikey", "api-1", "astra") == nil {
		t.Fatal("stale member admitted or previous snapshot mutated")
	}
	set(first.ID, b.ID, "api-3", 11)
	if err := RefreshGroup(ctx, db, b.ID); err != nil {
		t.Fatal(err)
	}
	check(b.ID, "api-3", first.ID, 11)
	if err := RefreshCredentialGroups(ctx, db); err != nil {
		t.Fatal(err)
	}
	check(a.ID, "moved", first.ID, 1)
	check(b.ID, "api-3", first.ID, 11)
}
