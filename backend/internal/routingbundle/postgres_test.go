package routingbundle

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"os"
	"testing"

	"github.com/DevilGenius/airgate-sdk/metering"
	"github.com/google/uuid"
)

func TestPostgresPublicationAndGroupPriority(t *testing.T) {
	dsn := os.Getenv("AIRGATE_ROUTING_EPHEMERAL_DSN")
	if dsn == "" {
		t.Skip("requires an empty disposable database named airgate_routing_test")
	}
	db, err := sql.Open("postgres", dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	var fresh bool
	if err = db.QueryRow(`SELECT current_database()='airgate_routing_test' AND NOT EXISTS(SELECT FROM pg_tables WHERE schemaname='public')`).Scan(&fresh); err != nil || !fresh {
		t.Fatal("requires an empty disposable database", err)
	}
	if _, err = db.Exec(`CREATE TABLE groups(id bigint PRIMARY KEY); CREATE TABLE accounts(id bigint PRIMARY KEY,name text,platform text,type text,priority int,deleted_at timestamptz); CREATE TABLE account_groups(account_id bigint REFERENCES accounts, group_id bigint REFERENCES groups, PRIMARY KEY(account_id,group_id));INSERT INTO groups VALUES(1),(2),(3),(4); INSERT INTO accounts VALUES(10,'team','openai','apikey',80,NULL);INSERT INTO account_groups VALUES(10,1),(10,2)`); err != nil {
		t.Fatal(err)
	}
	migration, err := os.ReadFile("../bootstrap/migrations/20261031000000_routing_catalog.sql")
	if err != nil {
		t.Fatal(err)
	}
	if _, err = db.Exec(string(migration)); err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	repo := &Repository{DB: db}
	pub := Publisher{Store: repo, Runtime: &Runtime{}, Validation: testValidation{}}
	source := fixture()
	source.ID = 0
	raw, _ := json.Marshal(source)
	id, err := repo.CreateDraft(ctx, nil, raw, "test")
	if err != nil {
		t.Fatal(err)
	}
	if _, err = repo.LoadPublished(ctx, id); !errors.Is(err, sql.ErrNoRows) {
		t.Fatalf("draft exposed as published: %v", err)
	}
	if _, err = pub.PublishDraft(ctx, repo, id, 1, uuid.NewString()); err != nil {
		t.Fatal(err)
	}
	if published, err := repo.LoadPublished(ctx, id); err != nil || published.ID != id {
		t.Fatalf("published bundle unavailable: %v", err)
	}
	unused, err := repo.CreateDraft(ctx, nil, raw, "test")
	if err != nil {
		t.Fatal(err)
	}
	if _, err = pub.PublishDraft(ctx, repo, unused, 1, uuid.NewString()); err != nil {
		t.Fatal(err)
	}
	if err = repo.DeleteBundle(ctx, unused, "test"); err != nil {
		t.Fatal(err)
	}
	if _, err = repo.LoadPublished(ctx, unused); !errors.Is(err, sql.ErrNoRows) {
		t.Fatalf("deleted bundle exposed as published: %v", err)
	}
	if _, err = repo.Artifact(ctx, unused); !errors.Is(err, sql.ErrNoRows) {
		t.Fatalf("deleted bundle artifact exposed: %v", err)
	}
	// A restart validates even unbound heads; a failing one remains editable
	// but cannot receive a group. No new revision is created by validation.
	pub.Validation = schemaValidation{schema: metering.Scheme{ID: "tokens", Version: 1, Dimensions: []string{"input", "output"}}}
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
	if _, err := repo.ChangeBindings(ctx, id, []BindingChange{{GroupID: 1, Action: "bind"}}, "test", pub.Runtime); err == nil {
		t.Fatal("bound a failed publication")
	}
	pub.Validation = testValidation{}
	if err := pub.Reconcile(ctx); err != nil {
		t.Fatal(err)
	}
	pub.Runtime.Annotate(rows)
	if rows[0].ValidationStatus != "passed" || rows[0].ValidationError != "" {
		t.Fatal(rows)
	}
	initial, err := repo.ChangeBindings(ctx, id, []BindingChange{{GroupID: 2, Action: "bind"}, {GroupID: 1, Action: "bind"}}, "test", pub.Runtime)
	if err != nil || len(initial) != 2 || initial[0].GroupID != 1 || initial[0].Revision != 1 || initial[1].BundleID != id {
		t.Fatal(initial, err)
	}
	value := 0
	if err = repo.SaveCredentialPriorities(ctx, 1, []CredentialPriorityChange{{AccountID: 10, Priority: &value}}); err != nil {
		t.Fatal(err)
	}
	if err = pub.Reconcile(ctx); err != nil {
		t.Fatal(err)
	}
	shot, err := pub.Runtime.CaptureGroup(1, id)
	if err != nil || shot.EffectivePriority(10, 80) != 0 {
		t.Fatal(err)
	}
	peer, err := pub.Runtime.CaptureGroup(2, id)
	if err != nil || peer.EffectivePriority(10, 80) != 80 {
		t.Fatal(err)
	}
	testPostgresReplacePublished(t, repo, &pub, id, raw)
	listed, err := repo.CredentialPriorities(ctx, 1)
	if err != nil || len(listed) != 1 || listed[0].Override == nil || *listed[0].Override != 0 {
		t.Fatal(listed, err)
	}
	if err = repo.SaveCredentialPriorities(ctx, 1, []CredentialPriorityChange{{AccountID: 10}, {AccountID: 999, Priority: &value}}); err == nil {
		t.Fatal("accepted batch with a nonmember")
	}
	listed, err = repo.CredentialPriorities(ctx, 1)
	if err != nil || len(listed) != 1 || listed[0].Override == nil || *listed[0].Override != 0 {
		t.Fatal("rejected batch changed a saved override", listed, err)
	}
	if _, err = db.Exec(`INSERT INTO accounts VALUES(20,'backup','openai','oauth',70,NULL); INSERT INTO account_groups VALUES(20,1)`); err != nil {
		t.Fatal(err)
	}
	fallback := -10
	if err = repo.SaveCredentialPriorities(ctx, 1, []CredentialPriorityChange{{AccountID: 10}, {AccountID: 20, Priority: &fallback}}); err != nil {
		t.Fatal(err)
	}
	listed, err = repo.CredentialPriorities(ctx, 1)
	if err != nil || len(listed) != 2 || listed[0].ID != 10 || listed[0].Override != nil || listed[1].ID != 20 || listed[1].Override == nil || *listed[1].Override != fallback {
		t.Fatal("batch did not clear and set priorities together", listed, err)
	}
	if err = repo.SaveCredentialPriorities(ctx, 1, []CredentialPriorityChange{{AccountID: 10, Priority: &value}}); err != nil {
		t.Fatal(err)
	}
	if _, err = db.Exec(`DELETE FROM account_groups WHERE account_id=10 AND group_id=1; INSERT INTO account_groups VALUES(10,1)`); err != nil {
		t.Fatal(err)
	}
	listed, err = repo.CredentialPriorities(ctx, 1)
	if err != nil || len(listed) != 2 || listed[0].ID != 10 || listed[0].Override != nil {
		t.Fatal("membership removal did not clear override", err)
	}
	testPostgresBatchBindings(t, repo, &pub, id, raw)
	source.Requests[0].Contract = "missing"
	raw, _ = json.Marshal(source)
	bad, err := repo.CreateDraft(ctx, nil, raw, "test")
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

func testPostgresReplacePublished(t *testing.T, repo *Repository, pub *Publisher, id int64, raw json.RawMessage) {
	t.Helper()
	ctx := t.Context()
	before, err := pub.Runtime.CaptureGroup(1, id)
	if err != nil {
		t.Fatal(err)
	}
	catalog, err := DecodeCatalog(raw)
	if err != nil {
		t.Fatal(err)
	}
	catalog.Targets[0].Key = "replacement"
	catalog.Targets[0].UpstreamModel = "new-upstream"
	privatePrice := testPrice()
	privatePrice.Rates[0].Amount = "7"
	catalog.Requests[0].Pricing = &privatePrice
	catalog.Requests = append(catalog.Requests, RequestModel{Key: "alias", PriceModel: "a", Models: []string{"b"}})
	payload, err := json.Marshal(catalog)
	if err != nil {
		t.Fatal(err)
	}
	change := Replacement{Revision: 1, Actor: "test", Title: "updated", Payload: payload}
	result, err := pub.ReplacePublished(ctx, repo, id, change)
	if err != nil || result.BundleID != id {
		t.Fatal(result, err)
	}
	first, err := pub.Runtime.CaptureGroup(1, id)
	if err != nil || first.ID() == id || first.EffectivePriority(10, 80) != 0 {
		t.Fatal("replacement did not preserve group priority", err)
	}
	second, err := pub.Runtime.CaptureGroup(2, id)
	if err != nil || second.ID() != first.ID() || second.EffectivePriority(10, 80) != 80 {
		t.Fatal("groups did not switch together", err)
	}
	for shot, want := range map[*Snapshot]string{before: "upstream-b", first: "new-upstream", second: "new-upstream"} {
		plan, err := shot.Resolve(Request{Model: "a"})
		if err != nil || plan.Candidates[0].UpstreamModel != want {
			t.Fatal("wrong execution version", err)
		}
	}
	for _, tc := range []struct {
		snapshot             *Snapshot
		request, key, amount string
	}{
		{before, "a", "model:a", "1"}, {first, "a", "request:a", "7"}, {second, "alias", "model:a", "1"},
	} {
		plan, err := tc.snapshot.Resolve(Request{Model: tc.request})
		if err != nil {
			t.Fatal(err)
		}
		cost, err := plan.Calculate(0, metering.Measurement{Scheme: "tokens", Version: 1, Complete: true, Items: []metering.Item{{Dimensions: map[string]string{"input": "1000000"}}}})
		if err != nil || cost.Charge.PriceKey != tc.key || cost.Charge.Amount.RatString() != tc.amount || cost.Actual.Amount.RatString() != "1" {
			t.Fatal(tc, cost, err)
		}
	}
	// Even an attempt starting after the swap can reference the original target.
	if _, err := repo.DB.Exec(`INSERT INTO routing_execution_requests(request_id,bundle_id,identity) VALUES('old-request',$1,'{}')`, id); err != nil {
		t.Fatal(err)
	}
	if _, err := repo.DB.Exec(`INSERT INTO routing_execution_attempts(attempt_id,request_id,bundle_id,target_key,identity) VALUES('old-attempt','old-request',$1,'primary','{}')`, id); err != nil {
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
	if err != nil || item.Revision != 2 || item.Title != "updated" || current.ID != id || current.Targets[1].Key != "replacement" || current.Targets[1].Platform != "openai" || current.Targets[1].ExecutionTemplate != "api_key" {
		t.Fatal(item, err)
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
	if _, err := repo.ChangeBindings(ctx, first.ID(), []BindingChange{{GroupID: 1, Action: "bind"}}, "test", pub.Runtime); err == nil {
		t.Fatal("internal version is bindable")
	}
	if err := pub.Reconcile(ctx); err != nil {
		t.Fatal(err)
	}
	if shot, err := pub.Runtime.CaptureGroup(1, id); err != nil || shot.ID() != first.ID() || shot.plans["a"].ChargePriceKey() != "request:a" || shot.plans["alias"].ChargePriceKey() != "model:a" {
		t.Fatal("reconciliation lost replacement", err)
	}
	change.Payload, change.Title = raw, "third"
	// Separate publishers have independent locks, as on two application nodes.
	other := &Publisher{Store: repo, Validation: testValidation{}, Runtime: &Runtime{}}
	start, outcomes := make(chan struct{}), make(chan error, 2)
	for _, node := range []*Publisher{pub, other} {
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

func testPostgresBatchBindings(t *testing.T, repo *Repository, pub *Publisher, first int64, raw json.RawMessage) {
	t.Helper()
	ctx := t.Context()
	second, err := repo.CreateDraft(ctx, nil, raw, "test")
	if err != nil {
		t.Fatal(err)
	}
	if _, err = pub.PublishDraft(ctx, repo, second, 1, uuid.NewString()); err != nil {
		t.Fatal(err)
	}
	if err := pub.Reconcile(ctx); err != nil {
		t.Fatal(err)
	}
	if _, err = repo.ChangeBindings(ctx, second, []BindingChange{{GroupID: 3, Action: "bind"}, {GroupID: 999, Action: "bind"}}, "test", pub.Runtime); err == nil {
		t.Fatal("accepted batch containing a missing group")
	}
	moved, err := repo.ChangeBindings(ctx, second, []BindingChange{{GroupID: 1, Action: "bind"}, {GroupID: 3, Action: "bind"}}, "test", pub.Runtime)
	if err != nil || len(moved) != 2 || moved[0].BundleID != second || moved[0].Revision != 2 || moved[1].Revision != 1 {
		t.Fatalf("batch did not move and add groups together: %+v %v", moved, err)
	}
	repeat, err := repo.ChangeBindings(ctx, second, []BindingChange{{GroupID: 1, Action: "bind"}}, "test", pub.Runtime)
	if err != nil || len(repeat) != 1 || repeat[0].Revision != moved[0].Revision {
		t.Fatalf("repeated bind changed revision: %+v %v", repeat, err)
	}
	unbound, err := repo.ChangeBindings(ctx, first, []BindingChange{{GroupID: 1, Action: "unbind"}, {GroupID: 2, Action: "unbind"}}, "test", pub.Runtime)
	if err != nil || len(unbound) != 2 || unbound[0].BundleID != second || unbound[0].Revision != 2 || unbound[1].BundleID != 0 || unbound[1].Revision != 2 {
		t.Fatalf("unbind did not preserve group already moved elsewhere: %+v %v", unbound, err)
	}
	started := make(chan struct{})
	results := make(chan error, 2)
	for _, bundleID := range []int64{first, second} {
		go func() {
			<-started
			_, err := repo.ChangeBindings(ctx, bundleID, []BindingChange{{GroupID: 4, Action: "bind"}}, "test", pub.Runtime)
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
