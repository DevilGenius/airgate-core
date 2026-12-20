package store

import (
	"context"
	"fmt"
	"maps"
	"slices"

	"entgo.io/ent/dialect"
	"entgo.io/ent/dialect/sql"

	"github.com/DevilGenius/airgate-core/ent"
	appaccount "github.com/DevilGenius/airgate-core/internal/app/account"
)

// Apply within the creation transaction. A failed import must not consume a
// sequence slot, and credential-only refreshes must not move existing members.
func setImportMemberships(ctx context.Context, tx *ent.Tx, accountID int, input appaccount.CreateInput) error {
	if err := appaccount.ValidateImportMemberships(input.GroupIDs, input.ImportGroupPools, input.ImportGroupPriorities); err != nil {
		return err
	}
	// Merge both attributes so each membership is updated once, in lock order.
	type change struct {
		pool     string
		priority *appaccount.ImportGroupPriority
	}
	updates := make(map[int64]change, len(input.ImportGroupPools)+len(input.ImportGroupPriorities))
	for _, p := range input.ImportGroupPools {
		updates[p.GroupID] = change{pool: p.Pool}
	}
	for i := range input.ImportGroupPriorities {
		p := &input.ImportGroupPriorities[i]
		updates[p.GroupID] = change{pool: updates[p.GroupID].pool, priority: p}
	}
	for _, id := range slices.Sorted(maps.Keys(updates)) {
		entry := updates[id]
		builder := sql.Dialect(tx.Driver().Dialect()).Update("account_groups").
			Where(sql.And(sql.EQ("account_id", accountID), sql.EQ("group_id", id)))
		if entry.pool != "" {
			builder.Set("pool_key", entry.pool)
		}
		if p := entry.priority; p != nil {
			var full map[int]bool
			if p.Mode == "sequence" {
				var err error
				full, err = fullImportLevels(ctx, tx, accountID, *p)
				if err != nil {
					return err
				}
			}
			builder.Set("priority", p.NextPriority(full))
		}
		query, args := builder.Query()
		var result sql.Result
		if err := tx.Driver().Exec(ctx, query, args, &result); err != nil {
			return err
		}
		if n, err := result.RowsAffected(); err != nil || n != 1 {
			return fmt.Errorf("无法设置分组 %d 的成员属性", id)
		}
	}
	return nil
}

func fullImportLevels(ctx context.Context, tx *ent.Tx, accountID int, p appaccount.ImportGroupPriority) (map[int]bool, error) {
	// Same lock as the bulk sequence editor. The next statement sees the
	// latest committed occupancy, excluding this member's temporary default.
	if tx.Driver().Dialect() == dialect.Postgres {
		var result sql.Result
		if err := tx.Driver().Exec(ctx, `SELECT id FROM groups WHERE id=$1 FOR NO KEY UPDATE`, []any{p.GroupID}, &result); err != nil {
			return nil, err
		}
	}
	m, a := sql.Table("account_groups"), sql.Table("accounts")
	query, args := sql.Dialect(tx.Driver().Dialect()).Select(m.C("priority")).From(m).
		Join(a).On(a.C("id"), m.C("account_id")).
		Where(sql.And(sql.EQ(m.C("group_id"), p.GroupID), sql.NEQ(m.C("account_id"), accountID),
			sql.IsNull(a.C("deleted_at")), sql.NEQ(a.C("state"), "disabled"))).
		GroupBy(m.C("priority")).Having(sql.GTE(sql.Count("*"), *p.GroupSize)).Query()
	var rows sql.Rows
	if err := tx.Driver().Query(ctx, query, args, &rows); err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	full := make(map[int]bool)
	for rows.Next() {
		var level int
		if err := rows.Scan(&level); err != nil {
			return nil, err
		}
		full[level] = true
	}
	return full, rows.Err()
}
