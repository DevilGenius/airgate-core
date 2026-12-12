package store

import (
	"strings"
	"testing"

	sdk "github.com/DevilGenius/airgate-sdk/sdkgo"

	"github.com/DevilGenius/airgate-core/ent"
	appaccount "github.com/DevilGenius/airgate-core/internal/app/account"
	"github.com/DevilGenius/airgate-core/internal/plantype"
	"github.com/DevilGenius/airgate-core/internal/routegraph"
)

func TestUnknownPlanPoliciesAcrossPlatforms(t *testing.T) {
	for _, test := range []struct {
		platform, known string
		definitions     []sdk.AccountPlan
	}{
		{"kiro", "Builder Id Power", []sdk.AccountPlan{{Key: "power", MatchMode: "contains", Matches: []string{"Power"}}}},
		{"example", "custom_max", []sdk.AccountPlan{{Key: "max", Matches: []string{"custom_max"}}}},
		{"custom", "plus", []sdk.AccountPlan{{Key: "plus"}}},
	} {
		t.Run(test.platform, func(t *testing.T) {
			routegraph.SetPlatformAccountPlans(test.platform, test.definitions)
			defer routegraph.SetPlatformAccountPlans(test.platform, nil)
			db := enttestOpen(t)
			defer func() { _ = db.Close() }()
			group := &ent.Group{ID: 123, Platform: test.platform}
			plans := []string{test.known, "", "unrecognized_plan"}
			if test.platform == "kiro" {
				plans = append(plans, strings.ToLower(test.known))
			}
			for _, plan := range plans {
				item := db.Account.Create().SetName("account-" + plan).SetPlatform(test.platform).SetType("oauth").SetCredentials(map[string]string{"plan_type": plan}).SaveX(t.Context())
				group.Edges.Accounts = append(group.Edges.Accounts, item)
			}
			restore := routegraph.SetSnapshotForTesting([]*ent.Group{group})
			defer restore()
			filter := appaccount.CredentialStringFilter{Platform: test.platform, AccountType: "oauth", Key: "plan_type", MatchMode: "unknown"}
			for _, known := range plantype.ResolveFilters(test.definitions) {
				if known.Known() {
					filter.KnownPlans = append(filter.KnownPlans, appaccount.CredentialStringFilter{Key: known.CredentialKey, MatchMode: known.MatchMode, Values: known.Matches})
				}
			}
			unknown, total, err := NewAccountStore(db).List(t.Context(), appaccount.ListFilter{Page: 1, PageSize: 20, Credentials: []appaccount.CredentialStringFilter{filter}})
			if err != nil || total != int64(len(plans)-1) {
				t.Fatalf("unknown query: total=%d err=%v", total, err)
			}
			for _, item := range unknown {
				if item.ID == group.Edges.Accounts[0].ID {
					t.Fatal("known plan matched unknown filter")
				}
			}
			for _, defs := range [][]sdk.AccountPlan{nil, test.definitions} {
				routegraph.SetPlatformAccountPlans(test.platform, defs)
				if got := routegraph.Group(group.ID).AccountsForModel("any-model"); len(got) != len(plans) {
					t.Fatal("plan metadata changed routing authorization", got)
				}
			}
		})
	}
}
