package routegraph

import (
	"testing"

	"github.com/DevilGenius/airgate-core/ent"
	"github.com/DevilGenius/airgate-core/internal/modelpolicy"
)

func TestCredentialAccountsSupportsMixedPlatformsAndLiveMembership(t *testing.T) {
	a := &ent.Account{ID: 1, Platform: "claude", Type: "apikey", ModelPolicy: modelpolicy.Policy{Deny: []string{"blocked"}}}
	g := &ent.Group{ID: 1, Platform: "openai", Edges: ent.GroupEdges{Accounts: []*ent.Account{a}}}
	node := buildGroupNode(g)
	allowed := map[int]bool{1: true}
	if got := node.CredentialAccounts("claude", "apikey", "model", allowed); len(got) != 1 {
		t.Fatal("mixed-platform account lost")
	}
	if len(node.CredentialAccounts("claude", "oauth", "model", allowed)) != 0 || len(node.CredentialAccounts("claude", "apikey", "blocked", allowed)) != 0 || len(node.CredentialAccounts("claude", "apikey", "model", nil)) != 0 {
		t.Fatal("credential scope widened")
	}
	s := &Snapshot{groupsByID: map[int]*GroupNode{1: node}, groupsByPlatform: map[string][]*GroupNode{"openai": {node}}}
	a.Edges.Groups = []*ent.Group{{ID: 1}}
	putAccountNode(s, buildAccountNode(a))
	if len(s.groupsByID[1].CredentialAccounts("claude", "apikey", "model", allowed)) != 1 {
		t.Fatal("incremental refresh removed mixed account")
	}
	a.Edges.Groups = nil
	putAccountNode(s, buildAccountNode(a))
	if len(s.groupsByID[1].CredentialAccounts("claude", "apikey", "model", allowed)) != 0 {
		t.Fatal("revoked member remained authorized")
	}
}
