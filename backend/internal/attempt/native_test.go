package attempt

import (
	"context"
	"testing"

	"github.com/DevilGenius/airgate-core/ent"
	"github.com/DevilGenius/airgate-core/internal/modelpolicy"
	"github.com/DevilGenius/airgate-core/internal/routegraph"
	"github.com/DevilGenius/airgate-core/internal/scheduler"
	"github.com/DevilGenius/airgate-sdk/execution"
)

func TestCredentialAccountIDsAreCanonicalAndBounded(t *testing.T) {
	for _, ids := range [][]string{{"0"}, {"-1"}, {"01"}, {"+1"}, {"account"}, {"1", "1"}} {
		if _, err := accountSet(ids); err == nil {
			t.Fatal("invalid account IDs accepted", ids)
		}
	}
	if got, err := accountSet([]string{"1", "2"}); err != nil || len(got) != 2 {
		t.Fatal(got, err)
	}
}

func TestGroupLimitsUsesExecutionModelAndLiveMembership(t *testing.T) {
	a := &ent.Account{ID: 1, Platform: "claude", Type: "apikey", ModelPolicy: modelpolicy.Policy{Deny: []string{"blocked"}}}
	g := &ent.Group{ID: 1, Platform: "openai", Edges: ent.GroupEdges{Accounts: []*ent.Account{a}}}
	restore := routegraph.SetSnapshotForTesting([]*ent.Group{g})
	defer restore()
	lookup := GroupLimits(1, scheduler.NewScheduler(nil, nil))
	request := execution.Request{Account: execution.Account{ID: "1", Platform: "claude", Type: "apikey"}, Model: "blocked"}
	if _, err := lookup(context.Background(), request); err == nil {
		t.Fatal("account model policy bypassed")
	}
	request.Account.ID = "2"
	request.Model = "allowed"
	if _, err := lookup(context.Background(), request); err == nil {
		t.Fatal("nonmember allowed")
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := lookup(ctx, request); err == nil {
		t.Fatal("canceled attempt allowed")
	}
}
