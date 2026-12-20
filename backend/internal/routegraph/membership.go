package routegraph

import (
	"context"
	"database/sql"
	"fmt"

	entsql "entgo.io/ent/dialect/sql"

	"github.com/DevilGenius/airgate-core/ent"
)

// The same Ent account may be shared by multiple memberships.
type membership struct {
	pool     string
	priority int
}
type membershipIndex map[int]map[int]membership

// Always read the join attributes in the same repeatable-read transaction as
// the Ent edge. A missing row must never expand access to a default pool.
func readMemberships(ctx context.Context, db *ent.Client, groupID, accountID int) (membershipIndex, error) {
	query := `SELECT group_id, account_id, pool_key, priority FROM account_groups`
	var args []any
	if groupID > 0 {
		query += ` WHERE group_id = $1`
		args = []any{groupID}
	} else if accountID > 0 {
		query += ` WHERE account_id = $1`
		args = []any{accountID}
	}
	var rows entsql.Rows
	if err := db.Driver().Query(ctx, query, args, &rows); err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	index := membershipIndex{}
	for rows.Next() {
		var g, id int
		var m membership
		if err := rows.Scan(&g, &id, &m.pool, &m.priority); err != nil {
			return nil, err
		}
		if index[g] == nil {
			index[g] = map[int]membership{}
		}
		index[g][id] = m
	}
	return index, rows.Err()
}

func (m membershipIndex) member(group int, original *AccountNode) *AccountNode {
	if m == nil { // synthetic memberships use the SQL defaults
		original.Priority = 1000
		return original
	}
	spec, ok := m[group][original.ID]
	if !ok {
		return nil
	}
	scoped := *original
	scoped.pool, scoped.Priority = spec.pool, spec.priority
	return &scoped
}

// Incremental updates use the same ordering discipline as a full refresh.
func refreshMemberEntity[T any](ctx context.Context, db *ent.Client, groupID, accountID int, read func(*ent.Client) (*T, error), apply func(*Snapshot, *T, membershipIndex)) error {
	return refreshSnapshot(ctx, func(base *Snapshot) (*Snapshot, error) {
		tx, err := db.BeginTx(ctx, &sql.TxOptions{Isolation: sql.LevelRepeatableRead, ReadOnly: true})
		if err != nil {
			return nil, err
		}
		defer func() { _ = tx.Rollback() }()
		item, err := read(tx.Client())
		if ent.IsNotFound(err) {
			item = nil
		} else if err != nil {
			return nil, err
		}
		members, err := readMemberships(ctx, tx.Client(), groupID, accountID)
		if err != nil {
			return nil, fmt.Errorf("read group scheduling: %w", err)
		}
		if err := tx.Commit(); err != nil {
			return nil, err
		}
		next := cloneSnapshot(base)
		apply(next, item, members)
		return next, nil
	})
}
