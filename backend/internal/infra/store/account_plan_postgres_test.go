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
		if _, err := db.ExecContext(ctx, `ALTER TABLE public.accounts ADD COLUMN priority integer DEFAULT 50`); err != nil {
			t.Fatal(err)
		}
	})
	t.Run("membership only scheduling", func(t *testing.T) {
		var obsolete int
		if err := db.QueryRowContext(ctx, `SELECT count(*) FROM information_schema.columns WHERE table_schema='public' AND
			((table_name='accounts' AND column_name IN ('priority','scheduling_weight')) OR
			(table_name='account_groups' AND column_name='routing_weight'))`).Scan(&obsolete); err != nil || obsolete != 0 {
			t.Fatalf("obsolete schedule columns=%d: %v", obsolete, err)
		}
		group := client.Group.Create().SetName("selected").SaveX(ctx)
		client.Account.Create().SetName("member").SetPlatform("openai").SetType("apikey").AddGroupIDs(group.ID).SaveX(ctx)
		rows, total, err := store.NewAccountStore(client).List(ctx, account.ListFilter{GroupID: group.ID, SortBy: "priority", Page: 1, PageSize: 10})
		if err != nil || total != 1 || len(rows) != 1 || rows[0].GroupPriority == nil || *rows[0].GroupPriority != 1000 {
			t.Fatalf("membership priority: %+v, total=%d, err=%v", rows, total, err)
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
