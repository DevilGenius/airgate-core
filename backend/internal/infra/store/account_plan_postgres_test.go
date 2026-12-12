package store_test

import (
	"testing"

	"github.com/DevilGenius/airgate-core/internal/app/account"
	"github.com/DevilGenius/airgate-core/internal/infra/store"
	"github.com/DevilGenius/airgate-core/internal/testdb/postgres"
)

func TestPostgresProviderPlanSurvivesManualEdit(t *testing.T) {
	_, client := postgres.Open(t, "AIRGATE_ACCOUNT_EPHEMERAL_DSN", "airgate_account_test", nil)
	ctx := t.Context()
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
