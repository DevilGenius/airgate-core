package store_test

import (
	"database/sql"
	"testing"

	"github.com/DevilGenius/airgate-core/internal/app/account"
	"github.com/DevilGenius/airgate-core/internal/infra/store"
	"github.com/DevilGenius/airgate-core/internal/testdb/postgres"
)

func TestPostgresProviderPlanSurvivesManualEdit(t *testing.T) {
	ctx := t.Context()
	db, client := postgres.Open(t, "AIRGATE_ACCOUNT_EPHEMERAL_DSN", "airgate_account_test", func(db *sql.DB) {
		// Simulate a pre-redesign installation as well as fresh Ent databases.
		if _, err := db.ExecContext(ctx, `
			ALTER TABLE public.accounts ADD COLUMN priority integer DEFAULT 50;
			ALTER TABLE public.groups ADD COLUMN sort_weight bigint NOT NULL DEFAULT 0;
			INSERT INTO public.groups (name, sort_weight, created_at, updated_at) VALUES ('existing', -23, now(), now())`); err != nil {
			t.Fatal(err)
		}
	})
	t.Run("membership only scheduling", func(t *testing.T) {
		var obsolete int
		if err := db.QueryRowContext(ctx, `SELECT count(*) FROM information_schema.columns WHERE table_schema='public' AND
			((table_name='accounts' AND column_name IN ('priority','scheduling_weight')) OR
			(table_name='groups' AND column_name='sort_weight'))`).Scan(&obsolete); err != nil || obsolete != 0 {
			t.Fatalf("obsolete schedule columns=%d: %v", obsolete, err)
		}
		if existing := client.Group.Query().OnlyX(ctx); existing.Priority != -23 {
			t.Fatalf("existing group priority = %d, want -23", existing.Priority)
		}
		var columns string
		if err := db.QueryRowContext(ctx, `SELECT string_agg(column_name, ',' ORDER BY ordinal_position)
			FROM information_schema.columns WHERE table_schema='public' AND table_name='account_groups'`).Scan(&columns); err != nil || columns != "account_id,group_id,pool_key,priority" {
			t.Fatalf("unexpected membership schema %q: %v", columns, err)
		}
		group := client.Group.Create().SetName("selected").SaveX(ctx)
		if group.Priority != 0 {
			t.Fatalf("new group priority = %d, want 0", group.Priority)
		}
		client.Account.Create().SetName("member").SetPlatform("openai").SetType("apikey").AddGroupIDs(group.ID).SaveX(ctx)
		rows, total, err := store.NewAccountStore(client).List(ctx, account.ListFilter{GroupID: group.ID, SortBy: "priority", Page: 1, PageSize: 10})
		if err != nil || total != 1 || len(rows) != 1 || rows[0].GroupPriority == nil || *rows[0].GroupPriority != 1000 {
			t.Fatalf("membership priority: %+v, total=%d, err=%v", rows, total, err)
		}
		initial, step, size := 1000, -5, 1
		input := account.CreateInput{Name: "imported", Type: "apikey", Platform: "openai", GroupIDs: []int64{int64(group.ID)},
			ImportGroupPools:      []account.ImportGroupPool{{GroupID: int64(group.ID), Pool: "secondary"}},
			ImportGroupPriorities: []account.ImportGroupPriority{{GroupID: int64(group.ID), Mode: "sequence", Initial: &initial, Step: &step, GroupSize: &size}},
		}
		repo := store.NewAccountStore(client)
		created, err := repo.Create(ctx, input)
		if err != nil {
			t.Fatal(err)
		}
		rows, total, err = repo.List(ctx, account.ListFilter{GroupID: group.ID, Pools: []string{"secondary", "other"}, Page: 1, PageSize: 5})
		if err != nil || total != 1 || len(rows) != 1 || rows[0].ID != created.ID || rows[0].GroupPool != "secondary" || rows[0].GroupPriority == nil || *rows[0].GroupPriority != 995 {
			t.Fatalf("imported priority: %+v, err=%v", rows, err)
		}
	})
	repo := store.NewAccountStore(client)
	item := client.Account.Create().SetName("account").SetPlatform("openai").SetType("oauth").
		SetCredentials(map[string]string{"plan_type": "plus", "base_url": "https://example.test"}).SaveX(ctx)
	// A refresh changes the plan after an administrator opened the editor.
	refreshed, err := repo.Update(ctx, item.ID, account.UpdateInput{
		AutomaticCredentials: true, Credentials: map[string]string{"plan_type": "pro"},
	})
	if err != nil || refreshed.Credentials["plan_type"] != "pro" || refreshed.Credentials["base_url"] != "https://example.test" {
		t.Fatalf("automatic update failed: %v", err)
	}
	for _, credentials := range []map[string]string{
		{"plan_type": "plus", "base_url": "https://other.test"},
		{"base_url": "https://third.test"},
	} {
		updated, err := repo.Update(ctx, item.ID, account.UpdateInput{HasEmail: true, Credentials: credentials})
		if err != nil || updated.Credentials["plan_type"] != "pro" || updated.Credentials["base_url"] != credentials["base_url"] {
			t.Fatalf("manual edit changed provider metadata or lost editable fields: %v", err)
		}
	}
}
