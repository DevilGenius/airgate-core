package store

import (
	"context"
	"strings"
	"testing"
	"time"

	appusage "github.com/DevilGenius/airgate-core/internal/app/usage"
)

func TestUsageStoreListPaginationUsesStableIDOrder(t *testing.T) {
	db := enttestOpen(t)
	defer func() {
		if err := db.Close(); err != nil {
			t.Fatalf("close db: %v", err)
		}
	}()

	ctx := context.Background()
	user := createTestUser(t, db, "usage-pagination@example.com")
	sameCreatedAt := time.Date(2026, 5, 23, 10, 0, 0, 0, time.UTC)

	for i := 0; i < 3; i++ {
		if _, err := db.UsageLog.Create().
			SetBillingEventID("bill_usage_pagination_" + string(rune('a'+i))).
			SetPlatform("openai").
			SetModel("gpt-5").
			SetUserID(user.ID).
			SetUserIDSnapshot(user.ID).
			SetUserEmailSnapshot(user.Email).
			SetCreatedAt(sameCreatedAt).
			Save(ctx); err != nil {
			t.Fatalf("create usage log: %v", err)
		}
	}

	store := NewUsageStore(db)

	t.Run("admin list", func(t *testing.T) {
		page1, hasMore, nextCursor, err := store.ListAdmin(ctx, appusage.ListFilter{Page: 1, PageSize: 2})
		if err != nil {
			t.Fatalf("ListAdmin page 1 returned error: %v", err)
		}
		if !hasMore {
			t.Fatalf("ListAdmin page 1 hasMore = false, want true")
		}
		if nextCursor == nil || *nextCursor != 2 {
			t.Fatalf("ListAdmin page 1 nextCursor = %v, want 2", nextCursor)
		}
		assertLogIDs(t, page1, 3, 2)

		page2, hasMore, nextCursor, err := store.ListAdmin(ctx, appusage.ListFilter{Page: 2, PageSize: 2, BeforeID: *nextCursor})
		if err != nil {
			t.Fatalf("ListAdmin page 2 returned error: %v", err)
		}
		if hasMore {
			t.Fatalf("ListAdmin page 2 hasMore = true, want false")
		}
		if nextCursor != nil {
			t.Fatalf("ListAdmin page 2 nextCursor = %v, want nil", *nextCursor)
		}
		assertLogIDs(t, page2, 1)
	})

	t.Run("user list", func(t *testing.T) {
		page1, hasMore, nextCursor, err := store.ListUser(ctx, int64(user.ID), appusage.ListFilter{Page: 1, PageSize: 2})
		if err != nil {
			t.Fatalf("ListUser page 1 returned error: %v", err)
		}
		if !hasMore {
			t.Fatalf("ListUser page 1 hasMore = false, want true")
		}
		if nextCursor == nil || *nextCursor != 2 {
			t.Fatalf("ListUser page 1 nextCursor = %v, want 2", nextCursor)
		}
		assertLogIDs(t, page1, 3, 2)

		page2, hasMore, nextCursor, err := store.ListUser(ctx, int64(user.ID), appusage.ListFilter{Page: 2, PageSize: 2, BeforeID: *nextCursor})
		if err != nil {
			t.Fatalf("ListUser page 2 returned error: %v", err)
		}
		if hasMore {
			t.Fatalf("ListUser page 2 hasMore = true, want false")
		}
		if nextCursor != nil {
			t.Fatalf("ListUser page 2 nextCursor = %v, want nil", *nextCursor)
		}
		assertLogIDs(t, page2, 1)
	})
}

func assertLogIDs(t *testing.T, got []appusage.LogRecord, want ...int64) {
	t.Helper()
	if len(got) != len(want) {
		t.Fatalf("len(got) = %d, want %d; got %+v", len(got), len(want), got)
	}
	for i, item := range got {
		if item.ID != want[i] {
			t.Fatalf("got[%d].ID = %d, want %d; got %+v", i, item.ID, want[i], got)
		}
	}
}

func TestUsageRequestedModelVisibility(t *testing.T) {
	db := enttestOpen(t)
	defer func() { _ = db.Close() }()
	ctx := t.Context()
	uid := createTestUser(t, db, "mapped@example.com").ID
	for _, model := range []string{"private-a", "private-b"} {
		db.UsageLog.Create().SetBillingEventID(model).SetPlatform("openai").SetModel(model).
			SetUsageMetadata(map[string]string{"routing.requested_model": "public-alias"}).
			SetUserID(uid).SetUserIDSnapshot(uid).SetInputTokens(1).SetTotalCost(1).SetActualCost(1).SetBilledCost(1).SaveX(ctx)
	}
	store := NewUsageStore(db)
	id := int64(uid)
	for model, count := range map[string]int{"public !private": 2, "private": 0} {
		filter := appusage.ListFilter{Model: model, PageSize: 10, UserID: &id, RequestedModelOnly: true}
		rows, _, _, err := store.ListUser(ctx, id, filter)
		if err != nil || len(rows) != count {
			t.Fatalf("list %s: %d, %v", model, len(rows), err)
		}
		index, err := store.BuildPageIndex(ctx, filter)
		if err != nil || int(index.Total) != count {
			t.Fatalf("index %s: %+v, %v", model, index, err)
		}
	}
	stats, err := appusage.NewService(store).UserStatsWithModels(ctx, id, appusage.StatsFilter{Model: "public"})
	if err != nil || len(stats.ByModel) != 1 || stats.ByModel[0].Model != "public-alias" || stats.ByModel[0].Requests != 2 || stats.Summary.TotalRequests != 2 {
		t.Fatalf("user stats: %+v, %v", stats, err)
	}
	admin, err := store.StatsByModel(ctx, appusage.StatsFilter{UserID: &id, Model: "private"})
	if err != nil || len(admin) != 2 {
		t.Fatalf("admin stats: %+v, %v", admin, err)
	}
}

func TestUsageStoreModelFilterIncludeExclude(t *testing.T) {
	db := enttestOpen(t)
	defer func() {
		if err := db.Close(); err != nil {
			t.Fatalf("close db: %v", err)
		}
	}()

	ctx := context.Background()
	user := createTestUser(t, db, "usage-model-filter@example.com")
	models := []string{"gpt-5.4", "gpt-5.4-mini", "gpt-5.4-mini-fast", "gpt-5.5", "gpt-5.5-mini", "claude-sonnet-4"}
	for i, model := range models {
		if _, err := db.UsageLog.Create().
			SetBillingEventID("bill_usage_model_filter_" + string(rune('a'+i))).
			SetPlatform("openai").
			SetModel(model).
			SetInputTokens(1).
			SetTotalCost(1).
			SetActualCost(1).
			SetBilledCost(1).
			SetUserID(user.ID).
			SetUserIDSnapshot(user.ID).
			SetUserEmailSnapshot(user.Email).
			SetCreatedAt(time.Date(2026, 7, 12, i, 0, 0, 0, time.UTC)).
			Save(ctx); err != nil {
			t.Fatalf("create usage log for %s: %v", model, err)
		}
	}

	store := NewUsageStore(db)
	include, _, _, err := store.ListUser(ctx, int64(user.ID), appusage.ListFilter{PageSize: 10, Model: "gpt-5.4-mini"})
	if err != nil {
		t.Fatalf("ListUser include returned error: %v", err)
	}
	if len(include) != 2 {
		t.Fatalf("include records = %+v, want 2 mini models", include)
	}

	multiInclude, _, _, err := store.ListAdmin(ctx, appusage.ListFilter{PageSize: 10, Model: "gpt-5.4 gpt-5.5"})
	if err != nil {
		t.Fatalf("ListAdmin multiple includes returned error: %v", err)
	}
	if len(multiInclude) != 5 {
		t.Fatalf("multiple include records = %+v, want 5 GPT models", multiInclude)
	}

	combined, _, _, err := store.ListUser(ctx, int64(user.ID), appusage.ListFilter{PageSize: 10, Model: "gpt-5.4 !gpt-5.4-mini"})
	if err != nil {
		t.Fatalf("ListUser combined filter returned error: %v", err)
	}
	if len(combined) != 1 || combined[0].Model != "gpt-5.4" {
		t.Fatalf("combined filter records = %+v, want only gpt-5.4", combined)
	}

	excludeFilter := " ! gpt-5.4-mini "
	excluded, _, _, err := store.ListAdmin(ctx, appusage.ListFilter{PageSize: 10, Model: excludeFilter})
	if err != nil {
		t.Fatalf("ListAdmin exclude returned error: %v", err)
	}
	if len(excluded) != 4 {
		t.Fatalf("exclude records = %+v, want 4 models not containing gpt-5.4-mini", excluded)
	}
	for _, record := range excluded {
		if strings.Contains(record.Model, "gpt-5.4-mini") {
			t.Fatalf("excluded model still present: %s", record.Model)
		}
	}

	statsFilter := appusage.StatsFilter{UserID: storePtr(int64(user.ID)), Model: excludeFilter, StartDate: "2026-07-12", EndDate: "2026-07-12", TZ: "UTC"}
	summary, err := store.SummaryAdmin(ctx, statsFilter)
	if err != nil {
		t.Fatalf("SummaryAdmin exclude returned error: %v", err)
	}
	if summary.TotalRequests != 4 || summary.TotalTokens != 4 || summary.TotalCost != 4 {
		t.Fatalf("exclude summary = %+v, want 4 records/tokens/cost", summary)
	}
	byModel, err := store.StatsByModel(ctx, statsFilter)
	if err != nil {
		t.Fatalf("StatsByModel exclude returned error: %v", err)
	}
	if len(byModel) != 4 {
		t.Fatalf("exclude model stats = %+v, want 4", byModel)
	}
	trend, err := store.TrendEntries(ctx, appusage.TrendFilter{StatsFilter: statsFilter, Granularity: "hour"})
	if err != nil {
		t.Fatalf("TrendEntries exclude returned error: %v", err)
	}
	if len(trend) != 4 {
		t.Fatalf("exclude trend = %+v, want 4", trend)
	}

	all, _, _, err := store.ListUser(ctx, int64(user.ID), appusage.ListFilter{PageSize: 10, Model: "!"})
	if err != nil {
		t.Fatalf("ListUser bare ! returned error: %v", err)
	}
	if len(all) != len(models) {
		t.Fatalf("bare ! records = %d, want %d", len(all), len(models))
	}
}

func TestUsageStoreAdminAccountSearchIncludesSoftDeletedAccounts(t *testing.T) {
	db := enttestOpen(t)
	defer func() {
		if err := db.Close(); err != nil {
			t.Fatalf("close db: %v", err)
		}
	}()

	ctx := context.Background()
	user := createTestUser(t, db, "usage-account-search@example.com")
	group, err := db.Group.Create().SetName("Account Search Group").Save(ctx)
	if err != nil {
		t.Fatalf("create group: %v", err)
	}
	activeAccount, err := db.Account.Create().
		SetName("Primary OAuth Credential").
		SetEmail("primary-credential@example.com").
		SetPlatform("openai").
		SetType("oauth").
		SetCredentials(map[string]string{}).
		Save(ctx)
	if err != nil {
		t.Fatalf("create active account: %v", err)
	}
	deletedAccount, err := db.Account.Create().
		SetName("Legacy Team Credential").
		SetEmail("retired-credential@example.com").
		SetPlatform("openai").
		SetType("team").
		SetCredentials(map[string]string{}).
		Save(ctx)
	if err != nil {
		t.Fatalf("create deleted account: %v", err)
	}

	createdAt := time.Date(2026, 7, 12, 10, 0, 0, 0, time.UTC)
	for _, item := range []struct {
		billingEventID string
		model          string
		accountID      int
		cost           float64
	}{
		{billingEventID: "usage_account_search_active", model: "gpt-active", accountID: activeAccount.ID, cost: 1},
		{billingEventID: "usage_account_search_deleted", model: "gpt-deleted", accountID: deletedAccount.ID, cost: 2},
	} {
		if _, err := db.UsageLog.Create().
			SetBillingEventID(item.billingEventID).
			SetPlatform("openai").
			SetModel(item.model).
			SetInputTokens(10).
			SetOutputTokens(5).
			SetTotalCost(item.cost).
			SetActualCost(item.cost).
			SetBilledCost(item.cost).
			SetUserID(user.ID).
			SetUserIDSnapshot(user.ID).
			SetUserEmailSnapshot(user.Email).
			SetAccountID(item.accountID).
			SetGroupID(group.ID).
			SetCreatedAt(createdAt).
			Save(ctx); err != nil {
			t.Fatalf("create usage log %s: %v", item.billingEventID, err)
		}
	}
	if _, err := db.Account.UpdateOneID(deletedAccount.ID).SetDeletedAt(createdAt.Add(time.Hour)).Save(ctx); err != nil {
		t.Fatalf("soft delete account: %v", err)
	}

	store := NewUsageStore(db)
	records, hasMore, nextCursor, err := store.ListAdmin(ctx, appusage.ListFilter{
		PageSize:      10,
		AccountSearch: "  legacy TEAM  ",
	})
	if err != nil {
		t.Fatalf("ListAdmin by account name returned error: %v", err)
	}
	if len(records) != 1 || hasMore || nextCursor != nil || records[0].AccountID != int64(deletedAccount.ID) ||
		!records[0].AccountDeleted || records[0].AccountEmail != "retired-credential@example.com" {
		t.Fatalf("ListAdmin by deleted account name = %+v hasMore=%v next=%v", records, hasMore, nextCursor)
	}

	filter := appusage.StatsFilter{AccountSearch: "RETIRED-CREDENTIAL@EXAMPLE.COM", StartDate: "2026-07-12", EndDate: "2026-07-12", TZ: "UTC"}
	summary, err := store.SummaryAdmin(ctx, filter)
	if err != nil {
		t.Fatalf("SummaryAdmin by account email returned error: %v", err)
	}
	if summary.TotalRequests != 1 || summary.TotalTokens != 15 || summary.TotalCost != 2 {
		t.Fatalf("SummaryAdmin by account email = %+v", summary)
	}
	models, err := store.StatsByModel(ctx, filter)
	if err != nil || len(models) != 1 || models[0].Model != "gpt-deleted" {
		t.Fatalf("StatsByModel by account = %+v, err=%v", models, err)
	}
	users, err := store.StatsByUser(ctx, filter)
	if err != nil || len(users) != 1 || users[0].UserID != int64(user.ID) || users[0].Requests != 1 {
		t.Fatalf("StatsByUser by account = %+v, err=%v", users, err)
	}
	accounts, err := store.StatsByAccount(ctx, filter)
	if err != nil || len(accounts) != 1 || accounts[0].AccountID != int64(deletedAccount.ID) || accounts[0].Name != deletedAccount.Name {
		t.Fatalf("StatsByAccount by account = %+v, err=%v", accounts, err)
	}
	groups, err := store.StatsByGroup(ctx, filter)
	if err != nil || len(groups) != 1 || groups[0].GroupID != int64(group.ID) || groups[0].Requests != 1 {
		t.Fatalf("StatsByGroup by account = %+v, err=%v", groups, err)
	}
	trend, err := store.TrendEntries(ctx, appusage.TrendFilter{StatsFilter: filter})
	if err != nil || len(trend) != 1 || trend[0].StandardCost != 2 {
		t.Fatalf("TrendEntries by account = %+v, err=%v", trend, err)
	}

	activeRecords, _, _, err := store.ListAdmin(ctx, appusage.ListFilter{PageSize: 10, AccountSearch: "PRIMARY-CREDENTIAL@"})
	if err != nil || len(activeRecords) != 1 || activeRecords[0].AccountID != int64(activeAccount.ID) {
		t.Fatalf("ListAdmin by active account email = %+v, err=%v", activeRecords, err)
	}
	empty, err := store.SummaryAdmin(ctx, appusage.StatsFilter{AccountSearch: "missing credential"})
	if err != nil || empty != (appusage.Summary{}) {
		t.Fatalf("SummaryAdmin by missing account = %+v, err=%v", empty, err)
	}
}

func TestUsageStoreEmptySummaryReturnsZero(t *testing.T) {
	db := enttestOpen(t)
	defer func() {
		if err := db.Close(); err != nil {
			t.Fatalf("close db: %v", err)
		}
	}()

	summary, err := NewUsageStore(db).SummaryAdmin(t.Context(), appusage.StatsFilter{})
	if err != nil {
		t.Fatalf("SummaryAdmin empty returned error: %v", err)
	}
	if summary != (appusage.Summary{}) {
		t.Fatalf("SummaryAdmin empty = %+v, want zero summary", summary)
	}
}
