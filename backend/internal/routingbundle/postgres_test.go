package routingbundle_test

import (
	"context"
	"database/sql"
	"encoding/json/jsontext"
	"encoding/json/v2"
	"errors"
	"os"
	"slices"
	"testing"
	"time"

	"github.com/google/uuid"

	store "github.com/DevilGenius/airgate-core/internal/infra/store/catalog"
	"github.com/DevilGenius/airgate-core/internal/routegraph"
	rb "github.com/DevilGenius/airgate-core/internal/routingbundle"
	"github.com/DevilGenius/airgate-core/internal/testdb/postgres"
	"github.com/DevilGenius/airgate-sdk/metering"
)

func testPostgresMemberPriorityBatch(t *testing.T, repo *store.Repository) {
	t.Helper()
	ctx := t.Context()
	assertPriorities := func(first, second int) {
		t.Helper()
		items, err := repo.GroupMembers(ctx, 1)
		if err != nil || len(items) != 2 || items[0].ID != 10 || items[0].Pool != "api-1" || items[0].Priority != first || items[1].Priority != second {
			t.Fatal(items, err)
		}
		peer, err := repo.GroupMembers(ctx, 2)
		if err != nil || len(peer) != 1 || peer[0].Priority != 1000 {
			t.Fatal("changed another group", peer, err)
		}
	}
	initial, offset := 1000, -3
	batch := rb.MemberPriorityBatch{AccountIDs: []int64{20}, Sequence: &rb.PrioritySequence{Initial: &initial, Step: -1, GroupSize: 1}}
	if err := repo.ApplyMemberPriorities(ctx, 1, batch); err != nil {
		t.Fatal(err)
	}
	assertPriorities(1000, 999)
	batch.AccountIDs = []int64{20, 10}
	if err := repo.ApplyMemberPriorities(ctx, 1, batch); err != nil {
		t.Fatal(err)
	}
	assertPriorities(999, 1000)
	batch.Sequence, batch.Offset = nil, &offset
	if err := repo.ApplyMemberPriorities(ctx, 1, batch); err != nil {
		t.Fatal(err)
	}
	assertPriorities(996, 997)
	offset = 99003
	if err := repo.ApplyMemberPriorities(ctx, 1, batch); err == nil {
		t.Fatal("accepted overflowing offset")
	}
	assertPriorities(996, 997)
	batch.Offset, batch.Priority = nil, &initial
	if err := repo.ApplyMemberPriorities(ctx, 1, batch); err != nil {
		t.Fatal(err)
	}
	assertPriorities(1000, 1000)
	batch.AccountIDs, batch.Priority = []int64{10, 999}, &offset
	if err := repo.ApplyMemberPriorities(ctx, 1, batch); err == nil {
		t.Fatal("accepted a nonmember")
	}
	assertPriorities(1000, 1000)
	pool := "changed"
	batch.AccountIDs, batch.Pool, batch.Priority = []int64{10}, &pool, &offset
	if err := repo.ApplyMemberPriorities(ctx, 1, batch); err != nil {
		t.Fatal(err)
	}
	items, err := repo.GroupMembers(ctx, 1)
	if err != nil || len(items) != 2 || items[0].ID != 10 || items[0].Pool != pool || items[0].Priority != offset || items[1].Pool != "default" {
		t.Fatalf("combined change: %+v, err=%v", items, err)
	}
}

func TestPostgresPublicationAndGroupPriority(t *testing.T) {
	const env = "AIRGATE_ROUTING_EPHEMERAL_DSN"
	db, client := postgres.Open(t, env, "airgate_routing_test", func(db *sql.DB) {
		// Simulate pre-redesign Group columns on the real Ent schema.
		if _, err := db.Exec(`ALTER TABLE groups ADD COLUMN dispatch_dsl jsonb, ADD COLUMN model_routing jsonb, ADD COLUMN model_policy jsonb, ADD COLUMN account_type_model_policies jsonb`); err != nil {
			t.Fatal(err)
		}
	})
	dsn := os.Getenv(env)
	for _, name := range []string{"one", "two", "three", "four"} {
		client.Group.Create().SetName(name).SaveX(t.Context())
	}
	if _, err := db.Exec(`SELECT setval(pg_get_serial_sequence('accounts','id'),10,false)`); err != nil {
		t.Fatal(err)
	}
	client.Account.Create().SetName("team").SetPlatform("openai").SetType("apikey").AddGroupIDs(1, 2).SaveX(t.Context())
	ctx, cancel := context.WithCancel(t.Context())
	changes := make(chan struct{}, 1)
	done := make(chan struct{})
	go func() { defer close(done); store.ListenChanges(ctx, dsn, changes) }()
	defer func() {
		cancel()
		select {
		case <-done:
		case <-time.After(5 * time.Second):
			t.Error("listener did not close")
		}
	}()
	awaitChange := func() {
		t.Helper()
		select {
		case <-changes:
		case <-time.After(5 * time.Second):
			t.Fatal("missing catalog notification")
		}
	}
	awaitChange()
	var obsolete int
	if err := db.QueryRow(`SELECT count(*) FROM information_schema.columns WHERE table_schema='public' AND table_name='groups' AND column_name IN ('dispatch_dsl','model_routing','model_policy','account_type_model_policies')`).Scan(&obsolete); err != nil || obsolete != 0 {
		t.Fatal(obsolete, err)
	}
	if _, err := db.Exec(`UPDATE accounts SET model_policy='{}'::jsonb WHERE id=10`); err != nil {
		t.Fatal(err)
	}
	awaitChange()
	client.Group.UpdateOneID(1).SetPriority(23).ExecX(ctx)
	awaitChange()
	repo := store.New(db)
	pub := rb.Publisher{Store: repo, Runtime: &rb.Runtime{}, Validation: rb.FixtureValidation()}
	source := rb.PublicationFixture()
	source.ID = 0
	raw, _ := json.Marshal(source)
	id, err := repo.CreateDraft(ctx, nil, "Initial", raw, "test")
	if err != nil {
		t.Fatal(err)
	}
	if _, err = repo.LoadPublished(ctx, id); !errors.Is(err, sql.ErrNoRows) {
		t.Fatalf("draft exposed as published: %v", err)
	}
	if next, err := repo.SaveDraft(ctx, id, 1, "Main", raw, "editor"); err != nil || next.DraftVersion != 2 {
		t.Fatal("draft version did not advance", next, err)
	}
	if draft, err := repo.Draft(ctx, id); err != nil || draft.Revision != 0 || draft.DraftVersion != 2 {
		t.Fatal("saving created a publication revision", draft, err)
	}
	operation := uuid.NewString()
	if _, err = pub.PublishDraft(ctx, repo, id, 1, operation); err == nil {
		t.Fatal("published stale draft version")
	}
	first, err := pub.PublishDraft(ctx, repo, id, 2, operation)
	if err != nil {
		t.Fatal(err)
	}
	awaitChange()
	if first.Revision != 1 {
		t.Fatalf("first publication must start at revision 1: %+v", first)
	}
	// Replaying the same operation after a lost reply must return the original event.
	if again, err := pub.PublishDraft(ctx, repo, id, 2, operation); err != nil || again != first {
		t.Fatal("publication was not idempotent", first, again, err)
	}
	if published, err := repo.LoadPublished(ctx, id); err != nil || published.ID != id {
		t.Fatalf("published bundle unavailable: %v", err)
	}
	// A global diagnostic reads registered keys, including unused text models.
	// Aliases, upstream spellings, disabled models and old versions are excluded.
	probeSource := rb.PublicationFixture()
	probeSource.ID = 0
	probeIndex := len(probeSource.Models)
	probeSource.Models = append(probeSource.Models,
		rb.Model{Key: "gpt-original", Enabled: true, Pricing: probeSource.Models[0].Pricing},
		rb.Model{Key: "gpt-disabled", Pricing: probeSource.Models[0].Pricing},
	)
	probeSource.Requests[0].Layers[0].Routes[0].UpstreamModel = "gpt-wire"
	probeSource.Requests = append(probeSource.Requests, rb.RequestModel{Key: "gpt-alias", PriceModel: "a", Layers: probeSource.Requests[0].Layers[:1]})
	probePayload, err := json.Marshal(probeSource)
	if err != nil {
		t.Fatal(err)
	}
	assertKeys := func(want ...string) {
		t.Helper()
		keys, err := repo.PublishedModelKeys(ctx, "gpt")
		if err != nil || !slices.Equal(keys, want) {
			t.Fatalf("global registered keys=%v, want %v, err=%v", keys, want, err)
		}
	}
	unused, err := repo.CreateDraft(ctx, nil, "Probe", probePayload, "test")
	if err != nil {
		t.Fatal(err)
	}
	if _, err = pub.PublishDraft(ctx, repo, unused, 1, operation); err == nil {
		t.Fatal("reused operation on another bundle")
	}
	assertKeys()
	if _, err = pub.PublishDraft(ctx, repo, unused, 1, uuid.NewString()); err != nil {
		t.Fatal(err)
	}
	assertKeys("gpt-original")
	probeSource.Models[probeIndex].Key = "gpt-replacement"
	probePayload, err = json.Marshal(probeSource)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = pub.ReplacePublished(ctx, repo, unused, rb.Replacement{Revision: 1, Actor: "test", Title: "new", Payload: probePayload}); err != nil {
		t.Fatal(err)
	}
	assertKeys("gpt-replacement")
	if err = repo.DeleteBundle(ctx, unused, "test"); err != nil {
		t.Fatal(err)
	}
	assertKeys()
	if _, err = repo.LoadPublished(ctx, unused); !errors.Is(err, sql.ErrNoRows) {
		t.Fatalf("deleted bundle exposed as published: %v", err)
	}
	if _, err = repo.Artifact(ctx, unused); !errors.Is(err, sql.ErrNoRows) {
		t.Fatalf("deleted bundle artifact exposed: %v", err)
	}
	// A restart validates even unbound heads; a failing one remains editable
	// but cannot receive a group. No new revision is created by validation.
	pub.Validation = rb.FixtureWithSchema(metering.Scheme{ID: "tokens", Version: 1, Dimensions: []string{"input", "output"}})
	if err := pub.Reconcile(ctx); err != nil {
		t.Fatal(err)
	}
	rows, err := repo.Bundles(ctx, 0, 50)
	if err != nil || len(rows) != 1 {
		t.Fatal(rows, err)
	}
	pub.Runtime.Annotate(rows)
	if rows[0].ValidationStatus != "failed" || rows[0].ValidationError == "" {
		t.Fatal(rows)
	}
	if _, err := repo.ChangeBindings(ctx, id, []rb.BindingChange{{GroupID: 1, Action: "bind"}}, "test", pub.Runtime.Validated); err == nil {
		t.Fatal("bound a failed publication")
	}
	pub.Validation = rb.FixtureValidation()
	if err := pub.Reconcile(ctx); err != nil {
		t.Fatal(err)
	}
	pub.Runtime.Annotate(rows)
	if rows[0].ValidationStatus != "passed" || rows[0].ValidationError != "" {
		t.Fatal(rows)
	}
	initial, err := repo.ChangeBindings(ctx, id, []rb.BindingChange{{GroupID: 2, Action: "bind"}, {GroupID: 1, Action: "bind"}}, "test", pub.Runtime.Validated)
	if err != nil || len(initial) != 2 || initial[0].GroupID != 1 || initial[0].Revision != 1 || initial[1].BundleID != id {
		t.Fatal(initial, err)
	}
	value, reset := 0, 1000
	pool := "api-1"
	if err = repo.SaveGroupMembers(ctx, 1, []rb.MemberChange{{AccountID: 10, Priority: &value, Pool: &pool}}); err != nil {
		t.Fatal(err)
	}
	defer routegraph.SetSnapshotForTesting(nil)()
	if err = routegraph.RefreshSync(ctx, client); err != nil {
		t.Fatal(err)
	}
	if got := routegraph.Group(1).Priority; got != 23 {
		t.Fatalf("group priority overwritten by member priority: %d", got)
	}
	if got := routegraph.Group(1).CredentialAccount(10, "openai", "apikey", pool, "m"); got == nil || got.Priority != 0 {
		t.Fatal("membership schedule not installed")
	}
	if routegraph.Group(2).CredentialAccount(10, "openai", "apikey", pool, "m") != nil {
		t.Fatal("pool leaked across groups")
	}
	if items, err := repo.PoolScopes(ctx, 0); err != nil || len(items) != 2 || items[0].Pool != pool {
		t.Fatal(items, err)
	}
	if items, err := repo.PoolScopes(ctx, 2); err != nil || len(items) != 1 || items[0].Pool != "default" {
		t.Fatal(items, err)
	}
	if err = pub.Reconcile(ctx); err != nil {
		t.Fatal(err)
	}
	peer, err := repo.GroupMembers(ctx, 2)
	if err != nil || len(peer) != 1 || peer[0].Priority != 1000 || peer[0].Pool != "default" {
		t.Fatal(peer, err)
	}
	testPostgresReplacePublished(t, db, repo, &pub, id, raw)
	listed, err := repo.GroupMembers(ctx, 1)
	if err != nil || len(listed) != 1 || listed[0].Priority != 0 {
		t.Fatal(listed, err)
	}
	if err = repo.SaveGroupMembers(ctx, 1, []rb.MemberChange{{AccountID: 10, Priority: &reset}, {AccountID: 999, Priority: &value}}); err == nil {
		t.Fatal("accepted batch with a nonmember")
	}
	listed, err = repo.GroupMembers(ctx, 1)
	if err != nil || len(listed) != 1 || listed[0].Priority != 0 {
		t.Fatal("rejected batch changed a saved override", listed, err)
	}
	if _, err = db.Exec(`SELECT setval(pg_get_serial_sequence('accounts','id'),20,false)`); err != nil {
		t.Fatal(err)
	}
	client.Account.Create().SetName("backup").SetPlatform("openai").SetType("oauth").AddGroupIDs(1).SaveX(ctx)
	fallback := -10
	if err = repo.SaveGroupMembers(ctx, 1, []rb.MemberChange{{AccountID: 10, Priority: &reset}, {AccountID: 20, Priority: &fallback}}); err != nil {
		t.Fatal(err)
	}
	listed, err = repo.GroupMembers(ctx, 1)
	if err != nil || len(listed) != 2 || listed[0].ID != 10 || listed[0].Priority != reset || listed[1].ID != 20 || listed[1].Priority != fallback || listed[0].Pool != pool {
		t.Fatal("priority batch changed another member attribute", listed, err)
	}
	testPostgresMemberPriorityBatch(t, repo)
	if err = repo.SaveGroupMembers(ctx, 1, []rb.MemberChange{{AccountID: 10, Priority: &value}}); err != nil {
		t.Fatal(err)
	}
	if _, err = db.Exec(`DELETE FROM account_groups WHERE account_id=10 AND group_id=1; INSERT INTO account_groups(account_id,group_id) VALUES(10,1)`); err != nil {
		t.Fatal(err)
	}
	listed, err = repo.GroupMembers(ctx, 1)
	if err != nil || len(listed) != 2 || listed[0].ID != 10 || listed[0].Priority != 1000 || listed[0].Pool != "default" {
		t.Fatal("membership removal did not reset schedule", err)
	}
	testPostgresDraftRevisions(t, db, repo, id)
	testPostgresBatchBindings(t, repo, &pub, id, raw)
	source.Requests[0].Contract = "missing"
	raw, _ = json.Marshal(source)
	bad, err := repo.CreateDraft(ctx, nil, "Invalid", raw, "test")
	if err != nil {
		t.Fatal(err)
	}
	if _, err = pub.PublishDraft(ctx, repo, bad, 1, uuid.NewString()); err == nil {
		t.Fatal("invalid publication succeeded")
	}
	var clean bool
	if err = db.QueryRow(`SELECT state='draft' AND draft_payload IS NOT NULL AND request_models IS NULL AND NOT EXISTS(SELECT FROM routing_models WHERE bundle_id=$1) FROM routing_bundles WHERE id=$1`, bad).Scan(&clean); err != nil || !clean {
		t.Fatal("failed publication leaked state", err)
	}
}

func testPostgresDraftRevisions(t *testing.T, db *sql.DB, repo *store.Repository, base int64) {
	t.Helper()
	ctx := t.Context()
	payload := jsontext.Value(`{"models":[],"requests":[],"contracts":[]}`)
	id, err := repo.CreateDraft(ctx, &base, "Copy", payload, "creator")
	if err != nil {
		t.Fatal(err)
	}
	draft, err := repo.Draft(ctx, id)
	if err != nil || draft.Revision != 0 || draft.DraftVersion != 1 || draft.Title != "Copy" || draft.BaseBundleID == nil || *draft.BaseBundleID != base {
		t.Fatal("expected unpublished copy at draft version 1", draft, err)
	}
	reordered := jsontext.Value(`{ "contracts": [], "requests": [], "models": [] }`)
	if next, err := repo.SaveDraft(ctx, id, 1, "Copy", reordered, "other"); err != nil || next.DraftVersion != 1 {
		t.Fatal("equivalent JSON changed draft version", next, err)
	}
	var untouched bool
	if err := db.QueryRowContext(ctx, `SELECT updated_by='creator' AND updated_at=created_at AND draft_payload=$2::jsonb FROM routing_bundles WHERE id=$1`, id, string(payload)).Scan(&untouched); err != nil || !untouched {
		t.Fatal("no-op changed draft metadata", err)
	}
	if next, err := repo.SaveDraft(ctx, id, 1, "Renamed", payload, "editor"); err != nil || next.DraftVersion != 2 {
		t.Fatal("rename did not advance once", next, err)
	}
	if _, err := repo.SaveDraft(ctx, id, 1, "Renamed", payload, "stale"); err == nil {
		t.Fatal("stale writer bypassed CAS with identical content")
	}
	if next, err := repo.SaveDraft(ctx, id, 2, "Renamed", jsontext.Value(`{"models":[],"requests":[],"contracts":[{"key":"new"}]}`), "editor"); err != nil || next.DraftVersion != 3 {
		t.Fatal("content change did not advance once", next, err)
	}
	if draft, err := repo.Draft(ctx, id); err != nil || draft.Revision != 0 || draft.DraftVersion != 3 {
		t.Fatal("saving draft created a revision", draft, err)
	}
}

func testPostgresReplacePublished(t *testing.T, db *sql.DB, repo *store.Repository, pub *rb.Publisher, id int64, raw jsontext.Value) {
	t.Helper()
	ctx := t.Context()
	before, err := pub.Runtime.CaptureGroup(1, id)
	if err != nil {
		t.Fatal(err)
	}
	unchanged := rb.Replacement{Revision: 1, Actor: "test", Title: "Main", Payload: raw}
	if result, err := pub.ReplacePublished(ctx, repo, id, unchanged); err != nil || result.Revision != 1 || result.EventID != 0 {
		t.Fatal("same source created a published version", result, err)
	}
	catalog, err := rb.DecodeCatalog(raw)
	if err != nil {
		t.Fatal(err)
	}
	catalog.Requests[0].Layers[0].Routes[0].Key = "replacement"
	catalog.Requests[0].Layers[0].Routes[0].UpstreamModel = "new-upstream"
	catalog.ToolPolicies = map[string]rb.ToolPolicy{"web_search": {Action: "bill", Price: "10", Cost: "5", Per: "1000"}}
	catalog.Models[0].ToolCosts = map[string]string{"web_search": "0.002"}
	catalog.Requests[0].ToolPolicies = map[string]rb.ToolPolicy{"file_search": {Action: "deny"}}
	catalog.Requests[0].Layers[0].Routes[0].ToolCosts = map[string]string{"web_search": "0.001"}
	privatePrice := rb.PublicationFixture().Models[0].Pricing
	privatePrice.Rates[0].Amount = "7"
	catalog.Requests[0].Pricing = &privatePrice
	catalog.Requests = append(catalog.Requests, rb.RequestModel{Key: "alias", PriceModel: "a", Layers: catalog.Requests[0].Layers[:1]})
	payload, err := json.Marshal(catalog)
	if err != nil {
		t.Fatal(err)
	}
	change := rb.Replacement{Revision: 1, Actor: "test", Title: "updated", Payload: payload}
	draftID, err := repo.CreateUpdateDraft(ctx, id, unchanged)
	if err != nil {
		t.Fatal(err)
	}
	noop := uuid.NewString()
	want := rb.PublishResult{BundleID: id, Revision: 1}
	for range 2 {
		if result, err := pub.PublishDraft(ctx, repo, draftID, 1, noop); err != nil || result != want {
			t.Fatal("unchanged draft should reuse the live revision", result, err)
		}
	}
	if _, err := repo.Draft(ctx, draftID); err == nil {
		t.Fatal("unchanged publication left an editable draft")
	}
	var emitted bool
	if err := db.QueryRowContext(ctx, `SELECT EXISTS(SELECT FROM routing_outbox WHERE operation_id=$1)`, noop).Scan(&emitted); err != nil || emitted {
		t.Fatal("unchanged publication emitted an event", err)
	}
	draftID, err = repo.CreateUpdateDraft(ctx, id, unchanged)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := pub.PublishDraft(ctx, repo, draftID, 1, noop); err == nil {
		t.Fatal("unchanged operation ID reused for another draft")
	}
	staleID, err := repo.CreateUpdateDraft(ctx, id, change)
	if err != nil {
		t.Fatal(err)
	}
	saved, err := repo.SaveDraft(ctx, draftID, 1, "updated", payload, "editor")
	if err != nil || saved.DraftVersion != 2 || saved.Revision != 1 || saved.BaseBundleID == nil || *saved.BaseBundleID != id {
		t.Fatal("update draft lost its base", saved, err)
	}
	if head, _, err := repo.PublishedConfig(ctx, id); err != nil || head.Revision != 1 || head.Title != "Main" {
		t.Fatal("saving changed the live configuration", head, err)
	}
	if shot, err := pub.Runtime.CaptureGroup(1, id); err != nil || shot != before {
		t.Fatal("saving changed the live snapshot", err)
	}
	op := uuid.NewString()
	result, err := pub.PublishDraft(ctx, repo, draftID, saved.DraftVersion, op)
	if err != nil || result.BundleID != id || result.Revision != 2 || result.EventID == 0 {
		t.Fatal(result, err)
	}
	if again, err := pub.PublishDraft(ctx, repo, draftID, saved.DraftVersion, op); err != nil || again != result {
		t.Fatal("update retry lost the stable bundle ID", again, err)
	}
	if _, err := pub.PublishDraft(ctx, repo, staleID, 1, uuid.NewString()); err == nil {
		t.Fatal("stale update draft replaced a newer head")
	}
	if draft, err := repo.Draft(ctx, staleID); err != nil || draft.Revision != 1 {
		t.Fatal("failed publication lost the draft", draft, err)
	}
	if err := repo.DeleteBundle(ctx, staleID, "editor"); err != nil {
		t.Fatal(err)
	}
	first, err := pub.Runtime.CaptureGroup(1, id)
	if err != nil || first.ID() == id {
		t.Fatal("replacement did not preserve group priority", err)
	}
	second, err := pub.Runtime.CaptureGroup(2, id)
	if err != nil || second.ID() != first.ID() {
		t.Fatal("groups did not switch together", err)
	}
	for shot, want := range map[*rb.Snapshot]string{before: "upstream-b", first: "new-upstream", second: "new-upstream"} {
		plan, err := shot.Resolve(rb.Request{Model: "a"})
		if err != nil || plan.Candidates[0].UpstreamModel != want {
			t.Fatal("wrong execution version", err)
		}
	}
	for _, tc := range []struct {
		snapshot             *rb.Snapshot
		request, key, amount string
	}{
		{before, "a", "model:a", "1"}, {first, "a", "request:a", "7"}, {second, "alias", "model:a", "1"},
	} {
		plan, err := tc.snapshot.Resolve(rb.Request{Model: tc.request})
		if err != nil {
			t.Fatal(err)
		}
		cost, err := plan.Calculate(0, metering.Measurement{Scheme: "tokens", Version: 1, Complete: true, Items: []metering.Item{{Dimensions: map[string]string{"input": "1000000"}}}})
		if err != nil || cost.Charge.PriceKey != tc.key || cost.Charge.Amount.RatString() != tc.amount || cost.Actual.Amount.RatString() != "1" {
			t.Fatal(tc, cost, err)
		}
	}
	// Even an attempt starting after the swap can reference the original target.
	if _, err := db.Exec(`INSERT INTO routing_execution_requests(request_id,bundle_id,identity) VALUES('old-request',$1,'{}')`, id); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`INSERT INTO routing_execution_attempts(attempt_id,request_id,bundle_id,route_id,identity) VALUES('old-attempt','old-request',$1,'primary','{}')`, id); err != nil {
		t.Fatal(err)
	}
	if _, err := pub.ReplacePublished(ctx, repo, id, change); err == nil {
		t.Fatal("stale revision accepted")
	}
	catalog.Requests[0].Contract = "missing"
	change.Revision, change.Title = 2, "invalid"
	change.Payload, err = json.Marshal(catalog)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := pub.ReplacePublished(ctx, repo, id, change); err == nil {
		t.Fatal("invalid replacement accepted")
	}
	if shot, err := pub.Runtime.CaptureGroup(1, id); err != nil || shot != first {
		t.Fatal("failed save replaced snapshot", err)
	}
	item, current, err := repo.PublishedConfig(ctx, id)
	if err != nil || item.Revision != 2 || item.Title != "updated" || current.ID != id || current.Requests[0].Layers[0].Routes[0].Key != "replacement" || current.Requests[0].Layers[0].Routes[0].Platform != "openai" || current.Requests[0].Layers[0].Routes[0].ExecutionTemplate != "api_key" {
		t.Fatal(item, err)
	}
	currentPayload, err := json.Marshal(current)
	if err != nil {
		t.Fatal(err)
	}
	for _, same := range []jsontext.Value{payload, currentPayload} {
		repeat := rb.Replacement{Revision: 2, Actor: "test", Title: item.Title, Payload: same}
		if result, err := pub.ReplacePublished(ctx, repo, id, repeat); err != nil || result.Revision != 2 || result.EventID != 0 {
			t.Fatal("unchanged replacement created another version", result, err)
		}
	}
	if shot, err := pub.Runtime.CaptureGroup(1, id); err != nil || shot != first {
		t.Fatal("unchanged replacement swapped the snapshot", err)
	}
	if current.ToolPolicies["web_search"].Price != "10" || current.Models[0].ToolCosts["web_search"] != "0.002" || current.Requests[0].ToolPolicies["file_search"].Action != "deny" || current.Requests[0].Layers[0].Routes[0].ToolCosts["web_search"] != "0.001" {
		t.Fatal("published tool policies or cost overrides lost")
	}
	if current.Requests[0].Pricing == nil || current.Requests[0].Pricing.Rates[0].Amount != "7" || current.Requests[1].PriceModel != "a" {
		t.Fatal("published request pricing not preserved", current.Requests)
	}
	rows, err := repo.Bundles(ctx, 0, 50)
	if err != nil || len(rows) != 1 || rows[0].ID != id || rows[0].Revision != 2 {
		t.Fatal(rows, err)
	}
	if drafts, err := repo.Drafts(ctx, 50); err != nil || len(drafts) != 0 {
		t.Fatal("save leaked drafts", drafts, err)
	}
	if _, err := repo.ChangeBindings(ctx, first.ID(), []rb.BindingChange{{GroupID: 1, Action: "bind"}}, "test", pub.Runtime.Validated); err == nil {
		t.Fatal("internal version is bindable")
	}
	if err := pub.Reconcile(ctx); err != nil {
		t.Fatal(err)
	}
	shot, err := pub.Runtime.CaptureGroup(1, id)
	if err != nil || shot.ID() != first.ID() {
		t.Fatal("reconciliation lost replacement", err)
	}
	for key, want := range map[string]string{"a": "request:a", "alias": "model:a"} {
		plan, err := shot.Resolve(rb.Request{Model: key})
		if err != nil || plan.ChargePriceKey() != want {
			t.Fatal("reconciliation lost price", key, err)
		}
	}
	change.Payload, change.Title = raw, "third"
	// Separate publishers have independent locks, as on two application nodes.
	other := &rb.Publisher{Store: repo, Validation: rb.FixtureValidation(), Runtime: &rb.Runtime{}}
	start, outcomes := make(chan struct{}), make(chan error, 2)
	for _, node := range []*rb.Publisher{pub, other} {
		go func() {
			<-start
			_, err := node.ReplacePublished(ctx, repo, id, change)
			outcomes <- err
		}()
	}
	close(start)
	var successes int
	for range 2 {
		if err := <-outcomes; err == nil {
			successes++
		} else {
			var conflict interface{ SQLState() string }
			if !errors.As(err, &conflict) || conflict.SQLState() != "40001" {
				t.Fatalf("expected a revision conflict: %v", err)
			}
		}
	}
	if successes != 1 {
		t.Fatalf("concurrent saves: %d succeeded", successes)
	}
	if item, _, err := repo.PublishedConfig(ctx, id); err != nil || item.Revision != 3 || item.Title != "third" {
		t.Fatal(item, err)
	}
}

func testPostgresBatchBindings(t *testing.T, repo *store.Repository, pub *rb.Publisher, first int64, raw jsontext.Value) {
	t.Helper()
	ctx := t.Context()
	second, err := repo.CreateDraft(ctx, nil, "Second", raw, "test")
	if err != nil {
		t.Fatal(err)
	}
	if _, err = pub.PublishDraft(ctx, repo, second, 1, uuid.NewString()); err != nil {
		t.Fatal(err)
	}
	if err := pub.Reconcile(ctx); err != nil {
		t.Fatal(err)
	}
	if _, err = repo.ChangeBindings(ctx, second, []rb.BindingChange{{GroupID: 3, Action: "bind"}, {GroupID: 999, Action: "bind"}}, "test", pub.Runtime.Validated); err == nil {
		t.Fatal("accepted batch containing a missing group")
	}
	moved, err := repo.ChangeBindings(ctx, second, []rb.BindingChange{{GroupID: 1, Action: "bind"}, {GroupID: 3, Action: "bind"}}, "test", pub.Runtime.Validated)
	if err != nil || len(moved) != 2 || moved[0].BundleID != second || moved[0].Revision != 2 || moved[1].Revision != 1 {
		t.Fatalf("batch did not move and add groups together: %+v %v", moved, err)
	}
	repeat, err := repo.ChangeBindings(ctx, second, []rb.BindingChange{{GroupID: 1, Action: "bind"}}, "test", pub.Runtime.Validated)
	if err != nil || len(repeat) != 1 || repeat[0].Revision != moved[0].Revision {
		t.Fatalf("repeated bind changed revision: %+v %v", repeat, err)
	}
	unbound, err := repo.ChangeBindings(ctx, first, []rb.BindingChange{{GroupID: 1, Action: "unbind"}, {GroupID: 2, Action: "unbind"}}, "test", pub.Runtime.Validated)
	if err != nil || len(unbound) != 2 || unbound[0].BundleID != second || unbound[0].Revision != 2 || unbound[1].BundleID != 0 || unbound[1].Revision != 2 {
		t.Fatalf("unbind did not preserve group already moved elsewhere: %+v %v", unbound, err)
	}
	started := make(chan struct{})
	results := make(chan error, 2)
	for _, bundleID := range []int64{first, second} {
		go func() {
			<-started
			_, err := repo.ChangeBindings(ctx, bundleID, []rb.BindingChange{{GroupID: 4, Action: "bind"}}, "test", pub.Runtime.Validated)
			results <- err
		}()
	}
	close(started)
	for range 2 {
		if err := <-results; err != nil {
			t.Fatal(err)
		}
	}
	bindings, err := repo.Bindings(ctx)
	if err != nil || len(bindings) != 4 || bindings[3].GroupID != 4 || bindings[3].Revision != 2 || (bindings[3].BundleID != first && bindings[3].BundleID != second) {
		t.Fatalf("concurrent binds did not serialize to one effective binding: %+v %v", bindings, err)
	}
}
