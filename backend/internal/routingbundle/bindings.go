package routingbundle

import "context"

func (r *Repository) Bindings(ctx context.Context) ([]GroupBinding, error) {
	rows, err := r.DB.QueryContext(ctx, `SELECT group_id,COALESCE(bundle_id,0),revision FROM public.routing_group_bindings ORDER BY group_id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	result := []GroupBinding{}
	for rows.Next() {
		var b GroupBinding
		if err := rows.Scan(&b.GroupID, &b.BundleID, &b.Revision); err != nil {
			return nil, err
		}
		result = append(result, b)
	}
	return result, rows.Err()
}

func (r *Repository) BindGroup(ctx context.Context, groupID, bundleID, revision int64, actor string) (int64, error) {
	var target any
	if bundleID > 0 {
		target = bundleID
	}
	var next int64
	err := r.DB.QueryRowContext(ctx, `SELECT public.routing_bind_group($1,$2,$3,$4)`, groupID, target, revision, actor).Scan(&next)
	return next, err
}
