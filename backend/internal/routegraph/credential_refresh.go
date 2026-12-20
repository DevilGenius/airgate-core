package routegraph

import (
	"context"
	"database/sql"
	"errors"

	"github.com/DevilGenius/airgate-core/ent"
	entuser "github.com/DevilGenius/airgate-core/ent/user"
	"github.com/DevilGenius/airgate-core/internal/accountscope"
)

func RefreshCredentialGroups(ctx context.Context, db *ent.Client) error {
	if db == nil {
		return errors.New("credential snapshot database unavailable")
	}
	base := Current()
	if base == nil {
		return RefreshSync(ctx, db)
	}
	tx, err := db.BeginTx(ctx, &sql.TxOptions{Isolation: sql.LevelRepeatableRead, ReadOnly: true})
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	groups, err := tx.Group.Query().WithAllowedUsers(func(query *ent.UserQuery) { query.Select(entuser.FieldID) }).WithAccounts(func(query *ent.AccountQuery) { query.Where(accountscope.NotDeleted()).WithProxy() }).All(ctx)
	if err != nil {
		return err
	}
	members, err := readMemberships(ctx, tx.Client(), 0, 0)
	if err != nil {
		return err
	}
	if err = tx.Commit(); err != nil {
		return err
	}
	fresh := make(map[int]*GroupNode, len(groups))
	for _, group := range groups {
		fresh[group.ID] = members.groupNode(group)
	}
	updateSnapshot(func(next *Snapshot) {
		for id, old := range base.groupsByID {
			if fresh[id] == nil && next.groupsByID[id] == old {
				removeGroupNode(next, id)
			}
		}
		for id, group := range fresh {
			if next.groupsByID[id] == base.groupsByID[id] {
				putGroupNode(next, group)
			}
		}
	})
	return nil
}

func SetExecutionProxy(id int, proxy *ent.Proxy) {
	if Current() == nil {
		return
	}
	updateSnapshot(func(next *Snapshot) {
		var changed []*GroupNode
		for _, group := range next.groupsByID {
			var accounts []*AccountNode
			for index, node := range group.Accounts {
				if node == nil || node.Account == nil {
					continue
				}
				old := node.Edges.Proxy
				if old == nil || old.ID != id || proxy != nil && old.UpdatedAt.After(proxy.UpdatedAt) {
					continue
				}
				if accounts == nil {
					accounts = append([]*AccountNode(nil), group.Accounts...)
				}
				account := *node.Account
				account.Edges.Proxy = proxy
				if proxy == nil {
					account.ProxySlot = nil
				}
				replacement := *node
				replacement.Account = &account
				accounts[index] = &replacement
			}
			if accounts != nil {
				changed = append(changed, withAccountNodes(group, accounts))
			}
		}
		for _, group := range changed {
			putGroupNode(next, group)
		}
	})
}
