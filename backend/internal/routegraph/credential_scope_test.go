package routegraph

import (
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
	if Group(1).CredentialAccounts("one", "oauth", "m")[0].Edges.Proxy.Address != "second" || before.CredentialAccounts("one", "oauth", "m")[0].Edges.Proxy != original {
		t.Fatal("proxy refresh was not an immutable swap")
	}
	SetExecutionProxy(8, nil)
	if Group(1).CredentialAccounts("one", "oauth", "m")[0].Edges.Proxy != nil {
		t.Fatal("deleted proxy retained")
	}
}

func TestCredentialAccountsSupportsMixedPlatformsAndLiveMembership(t *testing.T) {
	a := &ent.Account{ID: 1, Platform: "claude", Type: "apikey", ModelPolicy: modelpolicy.Policy{Deny: []string{"blocked"}}}
	g := &ent.Group{ID: 1, Platform: "openai", Edges: ent.GroupEdges{Accounts: []*ent.Account{a}}}
	node := buildGroupNode(g)
	if got := node.CredentialAccounts("claude", "apikey", "model"); len(got) != 1 {
		t.Fatal("mixed-platform account lost")
	}
	if len(node.CredentialAccounts("claude", "oauth", "model")) != 0 || len(node.CredentialAccounts("claude", "apikey", "blocked")) != 0 {
		t.Fatal("credential scope widened")
	}
	s := &Snapshot{groupsByID: map[int]*GroupNode{1: node}, groupsByPlatform: map[string][]*GroupNode{"openai": {node}}}
	a.Edges.Groups = []*ent.Group{{ID: 1}}
	putAccountNode(s, buildAccountNode(a))
	if len(s.groupsByID[1].CredentialAccounts("claude", "apikey", "model")) != 1 {
		t.Fatal("incremental refresh removed mixed account")
	}
	a.Edges.Groups = nil
	putAccountNode(s, buildAccountNode(a))
	if len(s.groupsByID[1].CredentialAccounts("claude", "apikey", "model")) != 0 {
		t.Fatal("revoked member remained authorized")
	}
}

func TestCredentialPoolsAreGroupOwnedAndReflectAdditions(t *testing.T) {
	a := &ent.Account{ID: 1, Platform: "openai", Type: "oauth"}
	b := &ent.Account{ID: 2, Platform: "openai", Type: "oauth"}
	g1 := buildGroupNode(&ent.Group{ID: 1, Edges: ent.GroupEdges{Accounts: []*ent.Account{a}}})
	g2 := buildGroupNode(&ent.Group{ID: 2, Edges: ent.GroupEdges{Accounts: []*ent.Account{b}}})
	if g1.CredentialAccounts("openai", "oauth", "m")[0].ID != 1 || g2.CredentialAccounts("openai", "oauth", "m")[0].ID != 2 {
		t.Fatal("groups shared an unauthorized account")
	}
	empty := buildGroupNode(&ent.Group{ID: 3})
	if len(empty.CredentialAccounts("openai", "oauth", "m")) != 0 {
		t.Fatal("empty group expanded to platform pool")
	}
	s := &Snapshot{groupsByID: map[int]*GroupNode{1: g1, 2: g2}, groupsByPlatform: map[string][]*GroupNode{}}
	b.Edges.Groups = []*ent.Group{{ID: 1}, {ID: 2}}
	putAccountNode(s, buildAccountNode(b))
	if len(s.groupsByID[1].CredentialAccounts("openai", "oauth", "m")) != 2 {
		t.Fatal("new membership required catalog republication")
	}
}
