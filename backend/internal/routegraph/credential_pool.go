package routegraph

import (
	"cmp"
	"hash/maphash"
	"slices"
	"sync/atomic"

	"github.com/DevilGenius/airgate-core/ent"
)

// A pool belongs to one group snapshot. Replacing the group (including a
// membership, policy or credential change) discards its cached authorizations.
// Never cache load, cooldown, quality or the result of a request filter here.
type credentialPool struct {
	nodes      []*AccountNode
	restricted bool
	all        []*ent.Account
	models     *modelSlots
}

// Bound both negative and positive entries even for arbitrary preview models.
// Hash collisions evict an entry; the full model name is checked on every hit.
type modelSlots [32]atomic.Pointer[modelAccounts]
type modelAccounts struct {
	model    string
	accounts []*ent.Account
}

var modelSeed = maphash.MakeSeed()

func (p *credentialPool) add(node *AccountNode) {
	p.nodes = append(p.nodes, node)
	p.restricted = p.restricted || node.modelPolicy.Restricts()
}

func (p *credentialPool) compile() {
	slices.SortFunc(p.nodes, func(a, b *AccountNode) int { return cmp.Compare(a.Account.ID, b.Account.ID) })
	if p.restricted {
		p.models = new(modelSlots)
		return
	}
	p.all = make([]*ent.Account, len(p.nodes))
	for i, n := range p.nodes {
		p.all[i] = n.Account
	}
	p.nodes = nil
}

func (p *credentialPool) forModel(model string) []*ent.Account {
	if p == nil {
		return nil
	}
	if p.models == nil {
		return p.all
	}
	slot := &p.models[maphash.String(modelSeed, model)%uint64(len(p.models))]
	if found := slot.Load(); found != nil && found.model == model {
		return found.accounts
	}
	var accounts []*ent.Account
	for _, node := range p.nodes {
		if !node.modelPolicy.Restricts() || node.modelPolicy.Allows(model) {
			accounts = append(accounts, node.Account)
		}
	}
	accounts = slices.Clip(accounts)
	// Do not retain arbitrarily large model strings or multiply the memory
	// of very large groups by the number of cached models.
	if len(model) <= 256 && len(accounts) <= 4096 {
		slot.Store(&modelAccounts{model: model, accounts: accounts})
	}
	return accounts
}
