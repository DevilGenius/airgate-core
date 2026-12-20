package catalog

import (
	"context"
	"database/sql"
	"encoding/json/v2"
	"errors"
	"slices"

	"github.com/lib/pq"

	rb "github.com/DevilGenius/airgate-core/internal/routingbundle"
)

func (r *Repository) Bindings(ctx context.Context) ([]rb.GroupBinding, error) {
	rows, err := r.db.QueryContext(ctx, `SELECT b.group_id,COALESCE(b.bundle_id,0),b.revision,COALESCE(c.active_version_id,0) FROM public.routing_group_bindings b LEFT JOIN public.routing_bundles c ON c.id=b.bundle_id ORDER BY b.group_id`)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	result := []rb.GroupBinding{}
	for rows.Next() {
		var b rb.GroupBinding
		if err := rows.Scan(&b.GroupID, &b.BundleID, &b.Revision, &b.VersionID); err != nil {
			return nil, err
		}
		result = append(result, b)
	}
	return result, rows.Err()
}

type PoolScope struct {
	Pool     string `json:"pool"`
	Platform string `json:"platform"`
	Type     string `json:"type"`
}

// PoolScopes is advisory editor data. It grants no access and is not a
// publication dependency. Do not send the credential inventory to the editor.
func (r *Repository) PoolScopes(ctx context.Context, groupID int64) ([]PoolScope, error) {
	query := `SELECT DISTINCT m.pool_key,a.platform,a.type FROM public.account_groups m JOIN public.accounts a ON a.id=m.account_id WHERE a.deleted_at IS NULL`
	var args []any
	if groupID != 0 {
		query += " AND m.group_id = $1"
		args = append(args, groupID)
	}
	rows, err := r.db.QueryContext(ctx, query+" ORDER BY 1,2,3", args...)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	out := []PoolScope{}
	for rows.Next() {
		var scope PoolScope
		if err := rows.Scan(&scope.Pool, &scope.Platform, &scope.Type); err != nil {
			return nil, err
		}
		out = append(out, scope)
	}
	return out, rows.Err()
}

func (r *Repository) GroupMembers(ctx context.Context, group int64) ([]rb.GroupMember, error) {
	rows, err := r.db.QueryContext(ctx, `
		SELECT a.id, a.name, a.platform, a.type, m.pool_key, m.priority
		FROM public.account_groups AS m
		JOIN public.accounts AS a ON a.id = m.account_id
		WHERE m.group_id = $1 AND a.deleted_at IS NULL
		ORDER BY m.pool_key, m.priority DESC, m.account_id`, group)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	out := []rb.GroupMember{}
	for rows.Next() {
		var item rb.GroupMember
		if err := rows.Scan(&item.ID, &item.Name, &item.Platform, &item.Type, &item.Pool, &item.Priority); err != nil {
			return nil, err
		}
		out = append(out, item)
	}
	return out, rows.Err()
}

func (r *Repository) SaveGroupMembers(ctx context.Context, group int64, changes []rb.MemberChange) error {
	ids, err := rb.MemberAccounts(group, changes)
	if err != nil {
		return err
	}
	return r.saveMembers(ctx, group, ids, changes, nil)
}

func (r *Repository) ApplyMemberPriorities(ctx context.Context, group int64, batch rb.MemberPriorityBatch) error {
	if err := batch.Validate(group); err != nil {
		return err
	}
	return r.saveMembers(ctx, group, batch.AccountIDs, nil, &batch)
}

func (r *Repository) saveMembers(ctx context.Context, group int64, ids []int64, changes []rb.MemberChange, batch *rb.MemberPriorityBatch) error {
	tx, err := r.db.BeginTx(ctx, &sql.TxOptions{Isolation: sql.LevelReadCommitted})
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	if batch != nil && batch.Sequence != nil {
		// Serialize sequences even when their target sets are disjoint. Read
		// occupancy in a subsequent statement to see the preceding commit.
		var id int64
		if err := tx.QueryRowContext(ctx, `SELECT id FROM public.groups WHERE id=$1 FOR NO KEY UPDATE`, group).Scan(&id); err != nil {
			return err
		}
	}
	current, err := lockedPriorities(ctx, tx, group, ids)
	if err != nil {
		return err
	}
	if len(current) != len(ids) {
		return &rb.DraftError{Err: errors.New("each credential must be authorized for the group")}
	}
	if batch != nil {
		var occupied map[int]int
		if batch.Sequence != nil {
			occupied, err = occupiedPriorities(ctx, tx, group, ids)
			if err != nil {
				return err
			}
		}
		changes, err = batch.Changes(current, occupied)
		if err != nil {
			return err
		}
	}
	payload, err := json.Marshal(changes)
	if err != nil {
		return err
	}
	_, err = tx.ExecContext(ctx, `
		UPDATE public.account_groups AS m SET
		 pool_key = COALESCE(d.pool, m.pool_key),
		 priority = COALESCE(d.priority, m.priority)
		FROM jsonb_to_recordset($2::jsonb) AS d(account_id bigint, pool text, priority integer)
		WHERE m.group_id=$1 AND m.account_id=d.account_id`, group, string(payload))
	if err != nil {
		return err
	}
	return tx.Commit()
}

func lockedPriorities(ctx context.Context, tx *sql.Tx, group int64, ids []int64) (map[int64]int, error) {
	rows, err := tx.QueryContext(ctx, `
		SELECT m.account_id, m.priority FROM public.account_groups m
		JOIN public.accounts a ON a.id=m.account_id AND a.deleted_at IS NULL
		WHERE m.group_id=$1 AND m.account_id=ANY($2)
		ORDER BY m.account_id FOR NO KEY UPDATE OF m`, group, pq.Array(ids))
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	out := make(map[int64]int, len(ids))
	for rows.Next() {
		var id int64
		var priority int
		if err := rows.Scan(&id, &priority); err != nil {
			return nil, err
		}
		out[id] = priority
	}
	return out, rows.Err()
}

func occupiedPriorities(ctx context.Context, tx *sql.Tx, group int64, ids []int64) (map[int]int, error) {
	rows, err := tx.QueryContext(ctx, `
		SELECT m.priority, count(*) FROM public.account_groups m
		JOIN public.accounts a ON a.id=m.account_id AND a.deleted_at IS NULL
		WHERE m.group_id=$1 AND m.account_id<>ALL($2)
		GROUP BY m.priority`, group, pq.Array(ids))
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	out := make(map[int]int)
	for rows.Next() {
		var priority, count int
		if err := rows.Scan(&priority, &count); err != nil {
			return nil, err
		}
		out[priority] = count
	}
	return out, rows.Err()
}

func (r *Repository) ChangeBindings(ctx context.Context, bundleID int64, changes []rb.BindingChange, actor string, validated func(int64) bool) ([]rb.GroupBinding, error) {
	ids, attach, err := rb.BindingGroups(bundleID, changes, actor)
	if err != nil {
		return nil, err
	}
	tx, err := r.db.BeginTx(ctx, &sql.TxOptions{Isolation: sql.LevelReadCommitted})
	if err != nil {
		return nil, err
	}
	defer func() { _ = tx.Rollback() }()
	var locked int
	if err := tx.QueryRowContext(ctx, `SELECT count(*) FROM (SELECT id FROM public.groups WHERE id=ANY($1) ORDER BY id FOR UPDATE) AS locked`, pq.Array(ids)).Scan(&locked); err != nil {
		return nil, err
	}
	if locked != len(ids) {
		return nil, sql.ErrNoRows
	}
	items, err := applyBindingChanges(ctx, tx, ids, attach, bundleID, actor)
	if err != nil {
		return nil, err
	}
	// routing_bind_group holds a share lock on the head for changed binds.
	// Read it after that lock, before committing either the binding or outbox.
	// Unbinding must also work while the plugin or configuration is invalid.
	var version int64
	err = tx.QueryRowContext(ctx, `SELECT active_version_id FROM public.routing_bundles WHERE id=$1 AND active_version_id IS NOT NULL AND deleted_at IS NULL`, bundleID).Scan(&version)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, &rb.DraftError{Err: errors.New("only published bundles can be bound")}
	}
	if err != nil {
		return nil, err
	}
	if slices.Contains(attach, true) && (validated == nil || !validated(version)) {
		return nil, &rb.DraftError{Err: errors.New("当前配置尚未通过路由校验，无法绑定新分组")}
	}
	if err := tx.Commit(); err != nil {
		return nil, err
	}
	return items, nil
}

func applyBindingChanges(ctx context.Context, tx *sql.Tx, ids []int64, attach []bool, bundleID int64, actor string) ([]rb.GroupBinding, error) {
	rows, err := tx.QueryContext(ctx, `
		WITH desired AS (
			SELECT change.group_id, COALESCE(b.bundle_id, 0) AS previous, COALESCE(b.revision, 0) AS revision,
				CASE WHEN change.attach THEN $3::bigint
				     WHEN b.bundle_id = $3 THEN 0
				     ELSE COALESCE(b.bundle_id, 0) END AS target
			FROM unnest($1::bigint[], $2::boolean[]) AS change(group_id, attach)
			LEFT JOIN public.routing_group_bindings b USING (group_id)
		)
		SELECT group_id, target, CASE WHEN target = previous THEN revision
			ELSE public.routing_bind_group(group_id, NULLIF(target, 0), revision, $4) END
		FROM desired ORDER BY group_id`, pq.Array(ids), pq.Array(attach), bundleID, actor)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	items := make([]rb.GroupBinding, 0, len(ids))
	for rows.Next() {
		var item rb.GroupBinding
		if err := rows.Scan(&item.GroupID, &item.BundleID, &item.Revision); err != nil {
			return nil, err
		}
		items = append(items, item)
	}
	return items, rows.Err()
}
