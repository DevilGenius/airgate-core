package routegraph

import (
	"strconv"
	"testing"

	"github.com/DevilGenius/airgate-core/ent"
	"github.com/DevilGenius/airgate-core/internal/modelpolicy"
)

func TestExecutionProxyUpdateDoesNotMutateCapturedGroup(t *testing.T) {
	original := &ent.Proxy{ID: 8, Address: "first"}
	account := &ent.Account{ID: 1, Platform: "one", Type: "oauth", Edges: ent.AccountEdges{Proxy: original}}
	restore := SetSnapshotForTesting([]*ent.Group{{ID: 1, Edges: ent.GroupEdges{Accounts: []*ent.Account{account}}}})
	defer restore()
	before := Group(1)
	SetExecutionProxy(8, &ent.Proxy{ID: 8, Address: "second"})
	if Group(1).CredentialAccounts("one", "oauth", "default", "m")[0].Edges.Proxy.Address != "second" || before.CredentialAccounts("one", "oauth", "default", "m")[0].Edges.Proxy != original {
		t.Fatal("proxy refresh was not an immutable swap")
	}
	SetExecutionProxy(8, nil)
	if Group(1).CredentialAccounts("one", "oauth", "default", "m")[0].Edges.Proxy != nil {
		t.Fatal("deleted proxy retained")
	}
}

func TestCredentialAccountsSupportsMixedPlatformsAndLiveMembership(t *testing.T) {
	a := &ent.Account{ID: 1, Platform: "claude", Type: "apikey", ModelPolicy: modelpolicy.Policy{Deny: []string{"blocked"}}}
	other := &ent.Account{ID: 2, Platform: "openai", Type: "apikey"}
	g := &ent.Group{ID: 1, Edges: ent.GroupEdges{Accounts: []*ent.Account{a, other}}}
	node := buildGroupNode(g)
	if got := node.CredentialAccounts("claude", "apikey", "default", "model"); len(got) != 1 || got[0].Account != a {
		t.Fatal("mixed-platform account lost")
	}
	if len(node.CredentialAccounts("claude", "oauth", "default", "model")) != 0 || len(node.CredentialAccounts("claude", "apikey", "default", "blocked")) != 0 {
		t.Fatal("credential scope widened")
	}
	s := &Snapshot{groupsByID: map[int]*GroupNode{1: node}}
	a.Edges.Groups = []*ent.Group{{ID: 1}}
	membershipIndex(nil).putAccountNode(s, buildAccountNode(a))
	if len(s.groupsByID[1].CredentialAccounts("claude", "apikey", "default", "model")) != 1 {
		t.Fatal("incremental refresh removed mixed account")
	}
	a.Edges.Groups = nil
	membershipIndex(nil).putAccountNode(s, buildAccountNode(a))
	if got := s.groupsByID[1].CredentialAccounts("openai", "apikey", "default", "model"); len(got) != 1 || got[0].Account != other {
		t.Fatal("revocation affected the other platform")
	}
	if len(s.groupsByID[1].CredentialAccounts("claude", "apikey", "default", "model")) != 0 {
		t.Fatal("revoked member remained authorized")
	}
}

func TestAPIKeyPoolsUseAccountBaseURL(t *testing.T) {
	local := &ent.Account{ID: 1, Name: "Local", Type: "apikey", Platform: "openai", Credentials: map[string]string{"base_url": "http://local.example/v1"}, ModelPolicy: modelpolicy.Policy{Allow: []string{"qwen3.8-flash-next"}}}
	official := &ent.Account{ID: 2, Type: "apikey", Platform: "openai", ModelPolicy: modelpolicy.Policy{Allow: []string{"gpt-*"}}}
	g := buildGroupNode(&ent.Group{ID: 1, Edges: ent.GroupEdges{Accounts: []*ent.Account{local, official}}})
	if pool := g.CredentialAccounts("openai", "apikey", "default", "qwen3.8-flash-next"); len(pool) != 1 || pool[0].Account != local {
		t.Fatal("local credential did not qualify", pool)
	}
	if g.CredentialAccount(1, "openai", "apikey", "default", "qwen3.8-flash-next").Account != local || g.CredentialAccount(2, "openai", "apikey", "default", "qwen3.8-flash-next") != nil {
		t.Fatal("live authorization disagrees with candidate selection")
	}
}

func TestCachedPolicyIsSnapshotLocalAndConcurrent(t *testing.T) {
	a := &ent.Account{ID: 1, Platform: "openai", Type: "apikey", ModelPolicy: modelpolicy.Policy{Allow: []string{"m-*"}, Deny: []string{"m-denied"}}}
	first := buildGroupNode(&ent.Group{ID: 1, Edges: ent.GroupEdges{Accounts: []*ent.Account{a}}})
	if len(first.CredentialAccounts("openai", "apikey", "default", "m-1")) != 1 || len(first.CredentialAccounts("openai", "apikey", "default", "m-denied")) != 0 {
		t.Fatal("invalid initial authorization")
	}
	updated := *a
	updated.ModelPolicy = modelpolicy.Policy{Allow: []string{"m-denied"}}
	second := withAccountNodes(first, []*AccountNode{buildAccountNode(&updated)})
	if len(second.CredentialAccounts("openai", "apikey", "default", "m-1")) != 0 || len(second.CredentialAccounts("openai", "apikey", "default", "m-denied")) != 1 {
		t.Fatal("stale positive or negative cache after policy change")
	}
	for worker := range 8 {
		t.Run(strconv.Itoa(worker), func(t *testing.T) {
			t.Parallel()
			for i := range 256 {
				model := "m-" + strconv.Itoa(i+worker)
				if len(first.CredentialAccounts("openai", "apikey", "default", model)) != 1 || len(first.CredentialAccounts("openai", "apikey", "default", "m-denied")) != 0 || len(second.CredentialAccounts("openai", "apikey", "default", model)) != 0 {
					t.Fatal("concurrent model cache collision changed authorization")
				}
			}
		})
	}
}

func TestCredentialPoolsAreGroupOwnedAndReflectAdditions(t *testing.T) {
	a := &ent.Account{ID: 1, Platform: "openai", Type: "oauth"}
	b := &ent.Account{ID: 2, Platform: "openai", Type: "oauth"}
	g1 := buildGroupNode(&ent.Group{ID: 1, Edges: ent.GroupEdges{Accounts: []*ent.Account{a}}})
	g2 := buildGroupNode(&ent.Group{ID: 2, Edges: ent.GroupEdges{Accounts: []*ent.Account{b}}})
	if g1.CredentialAccounts("openai", "oauth", "default", "m")[0].ID != 1 || g2.CredentialAccounts("openai", "oauth", "default", "m")[0].ID != 2 {
		t.Fatal("groups shared an unauthorized account")
	}
	empty := buildGroupNode(&ent.Group{ID: 3})
	if len(empty.CredentialAccounts("openai", "oauth", "default", "m")) != 0 {
		t.Fatal("empty group expanded to platform pool")
	}
	s := &Snapshot{groupsByID: map[int]*GroupNode{1: g1, 2: g2}}
	b.Edges.Groups = []*ent.Group{{ID: 1}, {ID: 2}}
	membershipIndex(nil).putAccountNode(s, buildAccountNode(b))
	if len(s.groupsByID[1].CredentialAccounts("openai", "oauth", "default", "m")) != 2 {
		t.Fatal("new membership required catalog republication")
	}
}
