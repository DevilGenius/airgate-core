package attempt

import (
	"context"
	"testing"

	"github.com/DevilGenius/airgate-core/ent"
	"github.com/DevilGenius/airgate-core/internal/modelpolicy"
	"github.com/DevilGenius/airgate-core/internal/routegraph"
	"github.com/DevilGenius/airgate-core/internal/scheduler"
	"github.com/DevilGenius/airgate-sdk/execution"
	"github.com/DevilGenius/airgate-sdk/protocol"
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

func TestNativeUnknownTokensDoNotInventOrRejectContextBounds(t *testing.T) {
	caps := protocol.Capabilities{ContextWindow: 100, MaxOutputTokens: 50, Features: []string{"tools"}}
	if err := supportsNative(caps, protocol.Requirements{Features: []string{"tools"}}); err != nil {
		t.Fatal(err)
	}
	output := int64(51)
	if err := supportsNative(caps, protocol.Requirements{MaxOutputTokens: &output}); err == nil {
		t.Fatal("known output bound ignored")
	}
	input := int64(80)
	output = 30
	if err := supportsNative(caps, protocol.Requirements{InputTokens: &input, MaxOutputTokens: &output}); err == nil {
		t.Fatal("known context bound ignored")
	}
	if err := supportsNative(caps, protocol.Requirements{Features: []string{"images"}}); err == nil {
		t.Fatal("unsupported semantics accepted")
	}
}

func TestGroupLimitsUsesExecutionModelAndLiveMembership(t *testing.T) {
	a := &ent.Account{ID: 1, Platform: "claude", Type: "apikey", ModelPolicy: modelpolicy.Policy{Deny: []string{"blocked"}}}
	g := &ent.Group{ID: 1, Platform: "openai", Edges: ent.GroupEdges{Accounts: []*ent.Account{a}}}
	restore := routegraph.SetSnapshotForTesting([]*ent.Group{g})
	defer restore()
	lookup := (&NativeResolver{GroupID: 1, Scheduler: scheduler.NewScheduler(nil, nil)}).Limits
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
