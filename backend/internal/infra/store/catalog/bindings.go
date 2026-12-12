package catalog

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"slices"

	rb "github.com/DevilGenius/airgate-core/internal/routingbundle"
	"github.com/lib/pq"
)

func (r *Repository) Bindings(ctx context.Context) ([]rb.GroupBinding, error) {
	rows, err := r.db.QueryContext(ctx, `SELECT b.group_id,COALESCE(b.bundle_id,0),b.revision,COALESCE(c.active_version_id,0),COALESCE((SELECT jsonb_object_agg(p.account_id,p.priority) FROM public.routing_group_account_priorities p WHERE p.group_id=b.group_id),'{}'::jsonb) FROM public.routing_group_bindings b LEFT JOIN public.routing_bundles c ON c.id=b.bundle_id ORDER BY b.group_id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	result := []rb.GroupBinding{}
	for rows.Next() {
		var b rb.GroupBinding
		var raw []byte
		if err := rows.Scan(&b.GroupID, &b.BundleID, &b.Revision, &b.VersionID, &raw); err != nil {
			return nil, err
		}
		if err := json.Unmarshal(raw, &b.Priorities); err != nil {
			return nil, err
		}
		result = append(result, b)
	}
	return result, rows.Err()
}

func (r *Repository) CredentialPriorities(ctx context.Context, group int64) ([]rb.CredentialPriority, error) {
	rows, err := r.db.QueryContext(ctx, `SELECT a.id,a.name,a.platform,a.type,a.priority,p.priority FROM public.account_groups m JOIN public.accounts a ON a.id=m.account_id LEFT JOIN public.routing_group_account_priorities p USING(group_id,account_id) WHERE m.group_id=$1 AND a.deleted_at IS NULL ORDER BY COALESCE(p.priority,a.priority) DESC,a.id`, group)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []rb.CredentialPriority{}
	for rows.Next() {
		var item rb.CredentialPriority
		if err := rows.Scan(&item.ID, &item.Name, &item.Platform, &item.Type, &item.Base, &item.Override); err != nil {
			return nil, err
		}
		out = append(out, item)
	}
	return out, rows.Err()
}

func (r *Repository) SaveCredentialPriorities(ctx context.Context, group int64, changes []rb.CredentialPriorityChange) error {
	ids, err := rb.PriorityAccounts(group, changes)
	if err != nil {
		return err
	}
	payload, err := json.Marshal(changes)
	if err != nil {
		return err
	}
	tx, err := r.db.BeginTx(ctx, &sql.TxOptions{Isolation: sql.LevelReadCommitted})
	if err != nil {
		return err
	}
	defer tx.Rollback()
	var authorized int
	err = tx.QueryRowContext(ctx, `
		SELECT count(*) FROM (
			SELECT membership.account_id FROM public.account_groups AS membership
			JOIN public.accounts AS account ON account.id = membership.account_id AND account.deleted_at IS NULL
			WHERE membership.group_id = $1 AND membership.account_id = ANY($2)
			ORDER BY membership.account_id FOR NO KEY UPDATE OF membership
		) AS locked`, group, pq.Array(ids)).Scan(&authorized)
	if err != nil {
		return err
	}
	if authorized != len(ids) {
		return &rb.DraftError{Err: errors.New("each credential must be authorized for the group")}
	}
	_, err = tx.ExecContext(ctx, `
		WITH desired AS (
			SELECT * FROM jsonb_to_recordset($2::jsonb) AS change(account_id bigint, priority integer)
		), cleared AS (
			DELETE FROM public.routing_group_account_priorities AS overrides USING desired
			WHERE overrides.group_id = $1 AND overrides.account_id = desired.account_id AND desired.priority IS NULL
		)
		INSERT INTO public.routing_group_account_priorities(group_id, account_id, priority)
		SELECT $1, account_id, priority FROM desired WHERE priority IS NOT NULL
		ON CONFLICT (group_id, account_id) DO UPDATE SET priority = excluded.priority`, group, string(payload))
	if err != nil {
		return err
	}
	return tx.Commit()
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
	defer tx.Rollback()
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
	defer rows.Close()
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
