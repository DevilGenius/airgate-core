package store

import (
	"context"
	"errors"
	"maps"
	"slices"
	"testing"
	"time"

	entsql "entgo.io/ent/dialect/sql"

	"github.com/DevilGenius/airgate-core/ent"
	entaccount "github.com/DevilGenius/airgate-core/ent/account"
	"github.com/DevilGenius/airgate-core/ent/migrate"
	"github.com/DevilGenius/airgate-core/internal/app/account"
	"github.com/DevilGenius/airgate-core/internal/testdb"
)

func TestImportMemberPriorityIsolationAndRefresh(t *testing.T) {
	db := testdb.OpenMemoryEnt(t, "import_member_priority", migrate.WithGlobalUniqueID(false))
	t.Cleanup(func() { _ = db.Close() })
	ctx := t.Context()
	repo := NewAccountStore(db)
	first := db.Group.Create().SetName("one").SaveX(ctx).ID
	second := db.Group.Create().SetName("two").SaveX(ctx).ID
	third := db.Group.Create().SetName("three").SaveX(ctx).ID
	db.Account.Create().SetName("existing").SetPlatform("openai").SetType("oauth").AddGroupIDs(first).SaveX(ctx)
	db.Account.Create().SetName("disabled").SetPlatform("openai").SetType("oauth").SetState(entaccount.StateDisabled).AddGroupIDs(first).SaveX(ctx)
	initial, step, size, zero := 1000, -2, 2, 0
	input := account.CreateInput{Platform: "openai", Type: "oauth", GroupIDs: []int64{int64(first), int64(second), int64(third)},
		ImportGroupPriorities: []account.ImportGroupPriority{
			{GroupID: int64(second), Mode: "fixed", Value: &zero},
			{GroupID: int64(first), Mode: "sequence", Initial: &initial, Step: &step, GroupSize: &size},
		},
	}
	assertPriority := func(id, group, want int) {
		t.Helper()
		rows, err := repo.ListAll(ctx, account.ListFilter{GroupID: group, IDs: []int{id}})
		if err != nil || len(rows) != 1 || rows[0].GroupPriority == nil || *rows[0].GroupPriority != want {
			t.Fatalf("account %d group %d: want %d, got %+v, %v", id, group, want, rows, err)
		}
	}
	for i, name := range []string{"a", "b", "c", "d"} {
		email := name + "@example.test"
		input.Email, input.Name = &email, name
		item, err := repo.Create(ctx, input)
		if err != nil {
			t.Fatal(err)
		}
		assertPriority(item.ID, first, 1000-((i+1)/2)*2)
		assertPriority(item.ID, second, 0)
		assertPriority(item.ID, third, 1000)
		refresh := input
		refresh.ImportGroupPriorities = []account.ImportGroupPriority{{GroupID: int64(first), Mode: "fixed", Value: &zero}}
		if _, err := repo.Create(ctx, refresh); err != nil {
			t.Fatal(err)
		}
		assertPriority(item.ID, first, 1000-((i+1)/2)*2)
	}
	input.Email, input.Name, input.GroupIDs = nil, "invalid", []int64{int64(first)}
	if _, err := repo.Create(ctx, input); err == nil || db.Account.Query().Where(entaccount.NameEQ("invalid")).ExistX(ctx) {
		t.Fatal("invalid membership priority did not roll back creation")
	}
}

func TestAccountStoreUpdateGroupsPreservesRetainedPriorityOverrides(t *testing.T) {
	db := testdb.OpenMemoryEnt(t, "account_group_priority", migrate.WithGlobalUniqueID(false))
	t.Cleanup(func() { _ = db.Close() })
	ctx := t.Context()
	createGroup := func(name string) int {
		t.Helper()
		group, err := db.Group.Create().SetName(name).Save(ctx)
		if err != nil {
			t.Fatal(err)
		}
		return group.ID
	}
	retained, removed, added := createGroup("retained"), createGroup("removed"), createGroup("added")
	item, err := db.Account.Create().SetName("credential").SetPlatform("openai").SetType("oauth").
		AddGroupIDs(retained, removed).Save(ctx)
	if err != nil {
		t.Fatal(err)
	}
	exec := func(query string, args ...any) {
		t.Helper()
		var result entsql.Result
		if err := db.Driver().Exec(ctx, query, args, &result); err != nil {
			t.Fatal(err)
		}
	}
	exec(`UPDATE account_groups SET priority = CASE WHEN group_id=? THEN 0 ELSE -5 END WHERE account_id=?`, retained, item.ID)
	assertOverrides := func(want map[int]int) {
		t.Helper()
		var rows entsql.Rows
		if err := db.Driver().Query(ctx, `SELECT group_id, priority FROM account_groups WHERE account_id = ?`, []any{item.ID}, &rows); err != nil {
			t.Fatal(err)
		}
		defer func() { _ = rows.Close() }()
		got := make(map[int]int)
		for rows.Next() {
			var groupID, priority int
			if err := rows.Scan(&groupID, &priority); err != nil {
				t.Fatal(err)
			}
			got[groupID] = priority
		}
		if err := rows.Err(); err != nil || !maps.Equal(got, want) {
			t.Fatalf("overrides = %v, want %v, error = %v", got, want, err)
		}
	}
	store := NewAccountStore(db)
	name := "renamed credential"
	if _, err := store.Update(ctx, item.ID, account.UpdateInput{
		Name: &name, HasGroupIDs: true, GroupIDs: []int64{int64(removed), int64(retained)},
	}); err != nil {
		t.Fatal(err)
	}
	assertOverrides(map[int]int{retained: 0, removed: -5})

	if _, err := store.Update(ctx, item.ID, account.UpdateInput{
		HasGroupIDs: true, GroupIDs: []int64{int64(retained), int64(added) + 100},
	}); err == nil {
		t.Fatal("expected unknown group to reject the update")
	}
	assertOverrides(map[int]int{retained: 0, removed: -5})

	updated, err := store.Update(ctx, item.ID, account.UpdateInput{
		HasGroupIDs: true, GroupIDs: []int64{int64(retained), int64(added)},
	})
	if err != nil {
		t.Fatal(err)
	}
	slices.Sort(updated.GroupIDs)
	if !slices.Equal(updated.GroupIDs, []int64{int64(retained), int64(added)}) {
		t.Fatalf("unexpected memberships: %v", updated.GroupIDs)
	}
	assertOverrides(map[int]int{retained: 0, added: 1000})
}

func TestAccountStoreObserveUsageGrowthTracksWindowPresence(t *testing.T) {
	db := enttestOpen(t)
	defer func() { _ = db.Close() }()
	ctx := context.Background()
	item, err := db.Account.Create().SetName("window-presence").SetPlatform("openai").SetType("oauth").Save(ctx)
	if err != nil {
		t.Fatal(err)
	}
	store := NewAccountStore(db)
	now := time.Date(2026, 9, 30, 12, 0, 0, 0, time.UTC)
	percent := 10.0
	for _, step := range []struct {
		offset time.Duration
		five   *float64
		want   bool
	}{
		{0, &percent, true},
		{time.Hour, nil, false},
		{time.Minute, &percent, false},
		{2 * time.Hour, &percent, true},
	} {
		err := store.ObserveUsageGrowth(ctx, item.ID, account.UsageGrowthObservation{
			Day: "2026-09-30", ObservedAt: now.Add(step.offset), FiveHourPercent: step.five, SevenDayPercent: &percent,
		})
		if err != nil {
			t.Fatal(err)
		}
		got, err := db.Account.Get(ctx, item.ID)
		if err != nil {
			t.Fatal(err)
		}
		if got.UsageEstimateMeta.HasFiveHour == nil || got.UsageEstimateMeta.HasFiveHourWindow() != step.want {
			t.Fatalf("offset %s: presence = %+v, want %v", step.offset, got.UsageEstimateMeta, step.want)
		}
	}
}

func TestAccountStoreObserveUsageGrowthAccumulatesResetsAndDays(t *testing.T) {
	db := enttestOpen(t)
	defer func() {
		if err := db.Close(); err != nil {
			t.Fatalf("close db: %v", err)
		}
	}()

	ctx := context.Background()
	item, err := db.Account.Create().
		SetName("usage-growth").
		SetPlatform("openai").
		SetType("oauth").
		Save(ctx)
	if err != nil {
		t.Fatalf("create account: %v", err)
	}
	store := NewAccountStore(db)
	observe := func(day string, observedAt time.Time, five, seven *float64) {
		t.Helper()
		if err := store.ObserveUsageGrowth(ctx, item.ID, account.UsageGrowthObservation{
			Day: day, ObservedAt: observedAt, FiveHourPercent: five, SevenDayPercent: seven,
		}); err != nil {
			t.Fatalf("ObserveUsageGrowth(%s): %v", day, err)
		}
	}
	value := func(v float64) *float64 { return &v }
	firstObservedAt := time.Date(2026, 8, 24, 10, 0, 0, 0, time.Local)

	observe("2026-08-24", firstObservedAt, value(10), value(20))
	if _, err := db.UsageLog.Create().
		SetBillingEventID("bill_usage_growth_first_interval").
		SetPlatform("openai").
		SetModel("gpt-5").
		SetAccountCost(120).
		SetAccountID(item.ID).
		SetCreatedAt(firstObservedAt.Add(30 * time.Minute)).
		Save(ctx); err != nil {
		t.Fatalf("create first calibration usage: %v", err)
	}
	observe("2026-08-24", firstObservedAt.Add(time.Hour), value(70), value(36))
	if _, err := db.UsageLog.Create().
		SetBillingEventID("bill_usage_growth_reset_interval").
		SetPlatform("openai").
		SetModel("gpt-5").
		SetAccountCost(10).
		SetAccountID(item.ID).
		SetCreatedAt(firstObservedAt.Add(90 * time.Minute)).
		Save(ctx); err != nil {
		t.Fatalf("create reset calibration usage: %v", err)
	}
	observe("2026-08-24", firstObservedAt.Add(2*time.Hour), value(5), value(36))
	observe("2026-08-24", firstObservedAt.Add(2*time.Hour+time.Minute), value(5), nil)

	got, err := db.Account.Get(ctx, item.ID)
	if err != nil {
		t.Fatalf("get account: %v", err)
	}
	fiveHour := got.UsageEstimateMeta.FiveHour
	sevenDay := got.UsageEstimateMeta.SevenDay
	if fiveHour.GrowthDate != "2026-08-24" || fiveHour.DailyGrowth != 65 || fiveHour.LastPercent != 5 || fiveHour.PendingDecreasePercent != nil {
		t.Fatalf("5h growth state = %+v, want date=2026-08-24 growth=65 last=5 pending=false", fiveHour)
	}
	if sevenDay.GrowthDate != "2026-08-24" || sevenDay.DailyGrowth != 16 || sevenDay.LastPercent != 36 {
		t.Fatalf("7d growth state = %+v, want date=2026-08-24 growth=16 last=36", sevenDay)
	}
	if fiveHour.CostPerPercent != 2 || sevenDay.CostPerPercent != 7.5 || fiveHour.CalibratedAt == nil || sevenDay.CalibratedAt == nil {
		t.Fatalf("rolling calibration = (5h=%+v, 7d=%+v)", fiveHour, sevenDay)
	}
	if sevenDay.ObservedAt == nil || !sevenDay.ObservedAt.Equal(firstObservedAt.Add(2*time.Hour)) ||
		sevenDay.CalibrationCursorAt == nil || !sevenDay.CalibrationCursorAt.Equal(firstObservedAt.Add(time.Hour)) {
		t.Fatalf("unchanged 7d should refresh observation but retain calibration cursor: %+v", sevenDay)
	}

	observe("2026-08-25", firstObservedAt.Add(24*time.Hour), value(12), nil)
	got, err = db.Account.Get(ctx, item.ID)
	if err != nil {
		t.Fatalf("get next-day account: %v", err)
	}
	fiveHour = got.UsageEstimateMeta.FiveHour
	sevenDay = got.UsageEstimateMeta.SevenDay
	if fiveHour.GrowthDate != "2026-08-25" || fiveHour.DailyGrowth != 0 || fiveHour.LastPercent != 12 {
		t.Fatalf("next-day 5h state = %+v, want baseline date=2026-08-25 growth=0 last=12", fiveHour)
	}
	if sevenDay.GrowthDate != "2026-08-24" || sevenDay.DailyGrowth != 16 {
		t.Fatalf("missing next-day 7d observation changed state: %+v", sevenDay)
	}
	if fiveHour.CostPerPercent != 2 || sevenDay.CostPerPercent != 7.5 {
		t.Fatalf("cross-day baseline should retain calibration: (5h=%+v, 7d=%+v)", fiveHour, sevenDay)
	}
}

func TestAccountStoreObserveUsageGrowthPersistsZeroPendingDecrease(t *testing.T) {
	db := enttestOpen(t)
	defer func() {
		if err := db.Close(); err != nil {
			t.Fatalf("close db: %v", err)
		}
	}()

	ctx := context.Background()
	item, err := db.Account.Create().
		SetName("usage-growth-pending-zero").
		SetPlatform("openai").
		SetType("oauth").
		Save(ctx)
	if err != nil {
		t.Fatalf("create account: %v", err)
	}
	store := NewAccountStore(db)
	base := time.Date(2026, 8, 24, 10, 0, 0, 0, time.Local)
	observe := func(offset time.Duration, percent float64) {
		t.Helper()
		if err := store.ObserveUsageGrowth(ctx, item.ID, account.UsageGrowthObservation{
			Day: "2026-08-24", ObservedAt: base.Add(offset), FiveHourPercent: &percent,
		}); err != nil {
			t.Fatalf("ObserveUsageGrowth(%v): %v", percent, err)
		}
	}

	observe(0, 70)
	observe(time.Minute, 0)
	pending, err := db.Account.Get(ctx, item.ID)
	if err != nil {
		t.Fatalf("get pending account: %v", err)
	}
	window := pending.UsageEstimateMeta.FiveHour
	if window.DailyGrowth != 0 || window.LastPercent != 70 ||
		window.PendingDecreasePercent == nil || *window.PendingDecreasePercent != 0 {
		t.Fatalf("pending zero decrease was not persisted: %+v", window)
	}
	if _, err := db.UsageLog.Create().
		SetBillingEventID("bill_usage_growth_pending_reset").
		SetPlatform("openai").
		SetModel("gpt-5").
		SetAccountCost(6).
		SetAccountID(item.ID).
		SetCreatedAt(base.Add(90 * time.Second)).
		Save(ctx); err != nil {
		t.Fatalf("create pending reset calibration usage: %v", err)
	}

	observe(2*time.Minute, 3)
	confirmed, err := db.Account.Get(ctx, item.ID)
	if err != nil {
		t.Fatalf("get confirmed account: %v", err)
	}
	window = confirmed.UsageEstimateMeta.FiveHour
	if window.DailyGrowth != 3 || window.LastPercent != 3 || window.PendingDecreasePercent != nil ||
		window.CostPerPercent != 2 || window.CalibrationWeight != 3 {
		t.Fatalf("confirmed different lower value = %+v, want growth=3 last=3 cost=2 weight=3 pending=nil", window)
	}
}

func TestAccountStoreObserveUsageGrowthAggregatesOutsideLockAndRetriesChangedMeta(t *testing.T) {
	db := enttestOpen(t)
	defer func() {
		if err := db.Close(); err != nil {
			t.Fatalf("close db: %v", err)
		}
	}()

	ctx := context.Background()
	item, err := db.Account.Create().
		SetName("usage-growth-retry").
		SetPlatform("openai").
		SetType("oauth").
		Save(ctx)
	if err != nil {
		t.Fatalf("create account: %v", err)
	}
	store := NewAccountStore(db)
	value := func(v float64) *float64 { return &v }
	observedAt := time.Date(2026, 8, 24, 10, 0, 0, 0, time.Local)
	if err := store.ObserveUsageGrowth(ctx, item.ID, account.UsageGrowthObservation{
		Day: "2026-08-24", ObservedAt: observedAt, FiveHourPercent: value(10),
	}); err != nil {
		t.Fatalf("create usage baseline: %v", err)
	}
	if _, err := db.UsageLog.Create().
		SetBillingEventID("bill_usage_growth_retry").
		SetPlatform("openai").
		SetModel("gpt-5").
		SetAccountCost(60).
		SetAccountID(item.ID).
		SetCreatedAt(observedAt.Add(30 * time.Minute)).
		Save(ctx); err != nil {
		t.Fatalf("create calibration usage: %v", err)
	}

	originalCostQuery := store.accountCostBetween
	queryCalls := 0
	store.accountCostBetween = func(
		ctx context.Context,
		client *ent.Client,
		accountID int,
		start time.Time,
		end time.Time,
	) (float64, error) {
		if client != db {
			return 0, errors.New("account cost query used the locked transaction client")
		}
		cost, err := originalCostQuery(ctx, client, accountID, start, end)
		if err != nil {
			return 0, err
		}
		queryCalls++
		if queryCalls == 1 {
			current, err := db.Account.Get(ctx, item.ID)
			if err != nil {
				return 0, err
			}
			meta := current.UsageEstimateMeta
			meta.Version = 99
			if err := db.Account.UpdateOneID(item.ID).SetUsageEstimateMeta(meta).Exec(ctx); err != nil {
				return 0, err
			}
		}
		return cost, nil
	}

	if err := store.ObserveUsageGrowth(ctx, item.ID, account.UsageGrowthObservation{
		Day: "2026-08-24", ObservedAt: observedAt.Add(time.Hour), FiveHourPercent: value(40),
	}); err != nil {
		t.Fatalf("observe usage after concurrent meta change: %v", err)
	}
	if queryCalls != 2 {
		t.Fatalf("account cost query calls = %d, want 2 after optimistic retry", queryCalls)
	}
	fresh, err := db.Account.Get(ctx, item.ID)
	if err != nil {
		t.Fatalf("get updated account: %v", err)
	}
	fiveHour := fresh.UsageEstimateMeta.FiveHour
	if fresh.UsageEstimateMeta.Version != 1 || fiveHour.DailyGrowth != 30 || fiveHour.LastPercent != 40 || fiveHour.CostPerPercent != 2 {
		t.Fatalf("usage estimate after retry = %+v", fresh.UsageEstimateMeta)
	}
}

func TestAccountStoreCreateRefreshesExistingOAuthByEmail(t *testing.T) {
	db := enttestOpen(t)
	defer func() {
		if err := db.Close(); err != nil {
			t.Fatalf("close db: %v", err)
		}
	}()

	ctx := context.Background()
	group, err := db.Group.Create().
		SetName("OAuth Group").
		Save(ctx)
	if err != nil {
		t.Fatalf("create group: %v", err)
	}
	proxy, err := db.Proxy.Create().
		SetName("OAuth Proxy").
		SetAddress("127.0.0.1").
		SetPort(8080).
		Save(ctx)
	if err != nil {
		t.Fatalf("create proxy: %v", err)
	}

	store := NewAccountStore(db)
	email := "oauth@example.com"
	proxyID := int64(proxy.ID)
	rate := 2.5
	existing, err := store.Create(ctx, account.CreateInput{
		Name:           "Keep Custom Name",
		Email:          &email,
		Platform:       "openai",
		Type:           "oauth",
		Credentials:    map[string]string{"access_token": "old-access", "old_only": "remove-me"},
		MaxConcurrency: 7,
		ProxyID:        &proxyID,
		RateMultiplier: &rate,
		GroupIDs:       []int64{int64(group.ID)},
		UpstreamIsPool: true,
		Extra:          map[string]any{"label": "keep"},
	})
	if err != nil {
		t.Fatalf("create existing OAuth account: %v", err)
	}
	stateUntil := time.Now().Add(time.Hour)
	if _, err := db.Account.UpdateOneID(existing.ID).
		SetState(entaccount.StateDisabled).
		SetStateUntil(stateUntil).
		SetErrorMsg("expired credentials").
		Save(ctx); err != nil {
		t.Fatalf("disable existing OAuth account: %v", err)
	}

	incomingEmail := " OAuth@Example.COM "
	incomingRate := 1.0
	refreshed, err := store.Create(ctx, account.CreateInput{
		Name:           "New OAuth Suggested Name",
		Email:          &incomingEmail,
		Platform:       "openai",
		Type:           "OAUTH",
		Credentials:    map[string]string{"access_token": "new-access", "refresh_token": "new-refresh"},
		MaxConcurrency: 10,
		RateMultiplier: &incomingRate,
	})
	if err != nil {
		t.Fatalf("refresh existing OAuth account: %v", err)
	}
	if refreshed.ID != existing.ID || refreshed.Name != existing.Name || refreshed.Email == nil || *refreshed.Email != email {
		t.Fatalf("refreshed identity = %+v, want existing account identity", refreshed)
	}
	if refreshed.Credentials["access_token"] != "new-access" || refreshed.Credentials["refresh_token"] != "new-refresh" ||
		refreshed.Credentials["email"] != email {
		t.Fatalf("refreshed credentials = %+v", refreshed.Credentials)
	}
	if _, ok := refreshed.Credentials["old_only"]; ok {
		t.Fatalf("stale credentials were retained: %+v", refreshed.Credentials)
	}
	if refreshed.State != entaccount.StateActive.String() || refreshed.StateUntil != nil || refreshed.ErrorMsg != "" {
		t.Fatalf("refreshed state = %q until=%v error=%q", refreshed.State, refreshed.StateUntil, refreshed.ErrorMsg)
	}
	if refreshed.MaxConcurrency != existing.MaxConcurrency ||
		refreshed.RateMultiplier != existing.RateMultiplier || !refreshed.UpstreamIsPool ||
		len(refreshed.GroupIDs) != 1 || refreshed.GroupIDs[0] != int64(group.ID) ||
		refreshed.Proxy == nil || refreshed.Proxy.ID != proxy.ID || refreshed.Extra["label"] != "keep" {
		t.Fatalf("existing routing configuration was not preserved: %+v", refreshed)
	}
}

func TestAccountStoreCreateDoesNotOverwriteIncompatibleEmailAccount(t *testing.T) {
	db := enttestOpen(t)
	defer func() {
		if err := db.Close(); err != nil {
			t.Fatalf("close db: %v", err)
		}
	}()

	ctx := context.Background()
	store := NewAccountStore(db)
	email := "shared@example.com"
	if _, err := store.Create(ctx, account.CreateInput{
		Name: "OpenAI OAuth", Email: &email, Platform: "openai", Type: "oauth", Credentials: map[string]string{"access_token": "keep"},
	}); err != nil {
		t.Fatalf("create existing account: %v", err)
	}

	for _, input := range []account.CreateInput{
		{Name: "Claude OAuth", Email: &email, Platform: "claude", Type: "oauth", Credentials: map[string]string{"access_token": "claude"}},
		{Name: "OpenAI API Key", Email: &email, Platform: "openai", Type: "apikey", Credentials: map[string]string{"api_key": "sk-test"}},
	} {
		if _, err := store.Create(ctx, input); !errors.Is(err, account.ErrAccountEmailExists) {
			t.Fatalf("Create(%s/%s) error = %v, want ErrAccountEmailExists", input.Platform, input.Type, err)
		}
	}
}

func TestAccountStoreKeywordSearchMatchesOAuthEmail(t *testing.T) {
	db := enttestOpen(t)
	defer func() {
		if err := db.Close(); err != nil {
			t.Fatalf("close db: %v", err)
		}
	}()

	ctx := context.Background()
	if _, err := db.Account.Create().
		SetName("Claude Key").
		SetEmail("claude@example.com").
		SetPlatform("openai").
		SetType("oauth").
		SetCredentials(map[string]string{"access_token": "token"}).
		Save(ctx); err != nil {
		t.Fatalf("create oauth account: %v", err)
	}
	if _, err := db.Account.Create().
		SetName("Other Key").
		SetPlatform("openai").
		SetType("apikey").
		SetCredentials(map[string]string{"api_key": "sk-test"}).
		Save(ctx); err != nil {
		t.Fatalf("create api key account: %v", err)
	}

	store := NewAccountStore(db)
	items, total, err := store.List(ctx, account.ListFilter{Page: 1, PageSize: 20, Keyword: "CLAUDE@"})
	if err != nil {
		t.Fatalf("List returned error: %v", err)
	}
	if total != 1 {
		t.Fatalf("total = %d, want 1", total)
	}
	if len(items) != 1 || items[0].Name != "Claude Key" {
		t.Fatalf("items = %+v", items)
	}
}

func TestAccountStoreCredentialStringFilterMatchesPluginDeclaredPlan(t *testing.T) {
	db := enttestOpen(t)
	defer func() {
		if err := db.Close(); err != nil {
			t.Fatalf("close db: %v", err)
		}
	}()

	ctx := context.Background()
	cases := []struct {
		name        string
		platform    string
		accountType string
		credentials map[string]string
	}{
		{name: "OpenAI OAuth Free", platform: "openai", accountType: "oauth", credentials: map[string]string{"plan_type": "free"}},
		{name: "Claude OAuth Plus", platform: "claude", accountType: "oauth", credentials: map[string]string{"plan_type": "Claude Plus"}},
		{name: "Kiro OAuth Pro", platform: "kiro", accountType: "oauth", credentials: map[string]string{"plan_type": "Builder Id Pro"}},
		{name: "Claude OAuth Unknown", platform: "claude", accountType: "oauth", credentials: map[string]string{}},
		{name: "Kiro API Key", platform: "kiro", accountType: "apikey", credentials: map[string]string{"plan_type": "Builder Id Plus"}},
	}
	for _, item := range cases {
		if _, err := db.Account.Create().
			SetName(item.name).
			SetPlatform(item.platform).
			SetType(item.accountType).
			SetCredentials(item.credentials).
			Save(ctx); err != nil {
			t.Fatalf("create account %q: %v", item.name, err)
		}
	}

	store := NewAccountStore(db)
	items, total, err := store.List(ctx, account.ListFilter{
		Page:     1,
		PageSize: 20,
		Credentials: []account.CredentialStringFilter{{
			Platform:    "claude",
			AccountType: "oauth",
			Key:         "plan_type",
			Values:      []string{"Claude Plus"},
			MatchMode:   "exact",
		}},
	})
	if err != nil {
		t.Fatalf("List returned error: %v", err)
	}
	if total != 1 || len(items) != 1 || items[0].Name != "Claude OAuth Plus" || items[0].Platform != "claude" {
		t.Fatalf("exact credential filter items = %+v total = %d, want only Claude OAuth Plus", items, total)
	}

	items, total, err = store.List(ctx, account.ListFilter{
		Page:     1,
		PageSize: 20,
		Platform: "kiro",
		Credentials: []account.CredentialStringFilter{{
			Platform:    "kiro",
			AccountType: "oauth",
			Key:         "plan_type",
			Values:      []string{"Pro"},
			MatchMode:   "contains",
		}},
	})
	if err != nil {
		t.Fatalf("List returned error: %v", err)
	}
	if total != 1 || len(items) != 1 || items[0].Name != "Kiro OAuth Pro" {
		t.Fatalf("contains credential filter items = %+v total = %d, want only Kiro OAuth Pro", items, total)
	}

	items, total, err = store.List(ctx, account.ListFilter{
		Page:     1,
		PageSize: 20,
		Platform: "openai",
		Credentials: []account.CredentialStringFilter{{
			Platform:    "claude",
			AccountType: "oauth",
			Key:         "plan_type",
			Values:      []string{"Claude Plus"},
			MatchMode:   "exact",
		}},
	})
	if err != nil {
		t.Fatalf("List returned error: %v", err)
	}
	if total != 0 || len(items) != 0 {
		t.Fatalf("conflicting platform filter items = %+v total = %d, want no matches", items, total)
	}

	items, total, err = store.List(ctx, account.ListFilter{Page: 1, PageSize: 20, AccountType: "oauth"})
	if err != nil {
		t.Fatalf("List returned error: %v", err)
	}
	if total != 4 || len(items) != 4 {
		t.Fatalf("oauth total = %d len = %d, want all four OAuth accounts", total, len(items))
	}

	all, err := store.ListAll(ctx, account.ListFilter{
		Credentials: []account.CredentialStringFilter{{
			Platform:    "openai",
			AccountType: "oauth",
			Key:         "plan_type",
			Values:      []string{"free"},
			MatchMode:   "exact",
		}},
	})
	if err != nil {
		t.Fatalf("ListAll returned error: %v", err)
	}
	if len(all) != 1 || all[0].Name != "OpenAI OAuth Free" {
		t.Fatalf("ListAll credential filter items = %+v, want only OpenAI OAuth Free", all)
	}

	items, total, err = store.List(ctx, account.ListFilter{
		Page:     1,
		PageSize: 20,
		Credentials: []account.CredentialStringFilter{{
			Platform:    "claude",
			AccountType: "oauth",
			Key:         "plan_type",
			MatchMode:   "empty",
		}},
	})
	if err != nil {
		t.Fatalf("List returned error: %v", err)
	}
	if total != 1 || len(items) != 1 || items[0].Name != "Claude OAuth Unknown" {
		t.Fatalf("empty credential filter items = %+v total = %d, want only Claude OAuth Unknown", items, total)
	}
}

func TestAccountStoreNormalizedCredentialFilterMatchesPlanAliases(t *testing.T) {
	db := enttestOpen(t)
	defer func() { _ = db.Close() }()
	ctx := context.Background()
	accounts := []struct {
		name string
		plan string
	}{
		{name: "team", plan: "TEAM"},
		{name: "k12", plan: "K12"},
		{name: "snake", plan: "SELF_SERVE_BUSINESS_PROLITE"},
		{name: "label", plan: "ChatGPT ProLite"},
		{name: "separated", plan: "pro_lite"},
		{name: "plus", plan: "plus"},
	}
	for _, item := range accounts {
		if _, err := db.Account.Create().
			SetName(item.name).
			SetPlatform("openai").
			SetType("oauth").
			SetCredentials(map[string]string{"plan_type": item.plan}).
			Save(ctx); err != nil {
			t.Fatalf("create account %q: %v", item.name, err)
		}
	}

	items, total, err := NewAccountStore(db).List(ctx, account.ListFilter{
		Page: 1, PageSize: 20,
		Credentials: []account.CredentialStringFilter{{
			Platform:    "openai",
			AccountType: "oauth",
			Key:         "plan_type",
			Values:      []string{"team", "k12", "prolite"},
			MatchMode:   "normalized_contains",
		}},
	})
	if err != nil {
		t.Fatalf("List normalized credential filter: %v", err)
	}
	if total != 5 || len(items) != 5 {
		t.Fatalf("normalized credential filter total=%d items=%+v, want five Team aliases", total, items)
	}
	for _, item := range items {
		if item.Name == "plus" {
			t.Fatalf("normalized Team filter included Plus account: %+v", item)
		}
	}
}

func TestAccountStoreListSortsGroupPriorityBeforePagination(t *testing.T) {
	db := testdb.OpenMemoryEnt(t, "account_list_group_priority", migrate.WithGlobalUniqueID(false))
	t.Cleanup(func() { _ = db.Close() })
	ctx := t.Context()
	createGroup := func(name string) int {
		t.Helper()
		item, err := db.Group.Create().SetName(name).Save(ctx)
		if err != nil {
			t.Fatal(err)
		}
		return item.ID
	}
	selected, other := createGroup("selected"), createGroup("other")
	createAccount := func(name string, groupIDs ...int) int {
		t.Helper()
		item, err := db.Account.Create().SetName(name).SetPlatform("openai").SetType("apikey").
			AddGroupIDs(groupIDs...).Save(ctx)
		if err != nil {
			t.Fatal(err)
		}
		return item.ID
	}
	shared := createAccount("Shared", selected, other)
	zero := createAccount("Zero", selected)
	negative := createAccount("Negative", selected)
	createAccount("Nonmember", other)
	createAccount("Ungrouped")
	var result entsql.Result
	for _, row := range [][]any{{0, zero, selected}, {-5, negative, selected}, {-100, shared, other}} {
		if err := db.Driver().Exec(ctx, `UPDATE account_groups SET priority=? WHERE account_id=? AND group_id=?`, row, &result); err != nil {
			t.Fatal(err)
		}
	}
	if err := db.Driver().Exec(ctx, `UPDATE account_groups SET pool_key='backup' WHERE group_id=?`, []any{other}, &result); err != nil {
		t.Fatal(err)
	}
	store := NewAccountStore(db)
	for _, test := range []struct {
		group int
		pools []string
		want  int
	}{
		{selected, []string{"backup"}, 0},
		{selected, []string{"default", "backup"}, 3},
		{other, []string{"backup"}, 2},
		{0, []string{"backup"}, 2},
		{0, []string{"default", "backup"}, 4},
	} {
		filter := account.ListFilter{GroupID: test.group, Pools: test.pools, Page: 1, PageSize: 1}
		items, total, err := store.List(ctx, filter)
		if err != nil || int(total) != test.want || len(items) != min(1, test.want) {
			t.Fatalf("pool page %+v: total %d, %v", test, total, err)
		}
		all, err := store.ListAll(ctx, filter)
		if err != nil || len(all) != test.want {
			t.Fatalf("pool export %+v: count %d, %v", test, len(all), err)
		}
		for _, item := range all {
			if item.GroupPool != map[int]string{selected: "default", other: "backup"}[test.group] {
				t.Fatalf("wrong group pool for %s: %q", item.Name, item.GroupPool)
			}
		}
	}
	for _, test := range []struct {
		direction string
		pages     [][]string
	}{
		{"desc", [][]string{{"Shared", "Zero"}, {"Negative"}}},
		{"asc", [][]string{{"Negative", "Zero"}, {"Shared"}}},
	} {
		for index, expected := range test.pages {
			items, total, err := store.List(ctx, account.ListFilter{
				Page: index + 1, PageSize: 2, SortBy: "priority", SortDir: test.direction, GroupID: selected,
			})
			if err != nil || total != 3 {
				t.Fatalf("group %s page %d: total = %d, error = %v", test.direction, index+1, total, err)
			}
			assertAccountNames(t, items, expected)
			for _, row := range items {
				if row.GroupPriority == nil || *row.GroupPriority != map[string]int{"Shared": 1000, "Zero": 0, "Negative": -5}[row.Name] {
					t.Fatalf("wrong group priority: %+v", row.GroupPriority)
				}
			}
		}
	}
	// Composite state filters use ListAll before slicing the visible page.
	all, err := store.ListAll(ctx, account.ListFilter{GroupID: other, SortBy: "priority", SortDir: "asc"})
	if err != nil || len(all) != 2 || all[0].ID != shared || all[0].GroupPriority == nil || *all[0].GroupPriority != -100 {
		t.Fatalf("second membership: %+v, %v", all, err)
	}
	for _, ungrouped := range []bool{false, true} {
		rows, total, err := store.List(ctx, account.ListFilter{Page: 1, PageSize: 10, Ungrouped: ungrouped})
		if err != nil || total != map[bool]int64{false: 5, true: 1}[ungrouped] || len(rows) != int(total) {
			t.Fatalf("ungrouped=%t: total=%d, err=%v", ungrouped, total, err)
		}
		for _, row := range rows {
			if row.GroupPriority != nil || (ungrouped && row.Name != "Ungrouped") {
				t.Fatalf("unexpected group context: %+v", row)
			}
		}
	}
}

func assertAccountNames(t *testing.T, got []account.Account, want []string) {
	t.Helper()
	if len(got) != len(want) {
		t.Fatalf("len(got) = %d, want %d: %+v", len(got), len(want), got)
	}
	for index, name := range want {
		if got[index].Name != name {
			t.Fatalf("got[%d].Name = %q, want %q; all = %+v", index, got[index].Name, name, got)
		}
	}
}

func enttestOpen(t *testing.T) *ent.Client {
	t.Helper()
	return testdb.OpenMemoryEnt(t, "account_store", migrate.WithGlobalUniqueID(false))
}
