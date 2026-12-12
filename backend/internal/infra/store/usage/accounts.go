package usage

import (
	"context"
	"fmt"
	"strings"
	"time"

	"entgo.io/ent/dialect"
)

// TouchAccounts only advances timestamps. Accounts may already be deleted;
// unlike a missing billing owner, they do not invalidate historical usage.
func TouchAccounts(ctx context.Context, tx dialect.ExecQuerier, ids []int, latest map[int]time.Time) error {
	if len(ids) == 0 {
		return nil
	}
	args := make([]any, 0, 2*len(ids))
	values := make([]string, 0, len(ids))
	for _, id := range ids {
		args = append(args, id, latest[id])
		values = append(values, fmt.Sprintf("($%d::bigint,$%d::timestamptz)", len(args)-1, len(args)))
	}
	return tx.Exec(ctx, `WITH locked AS MATERIALIZED (
 SELECT a.id,v.used_at FROM accounts a JOIN (VALUES `+strings.Join(values, ",")+`) AS v(id,used_at) USING(id)
 WHERE a.deleted_at IS NULL AND (a.last_used_at IS NULL OR a.last_used_at<v.used_at)
 ORDER BY a.id FOR NO KEY UPDATE OF a
)
UPDATE accounts a SET last_used_at=l.used_at,updated_at=now() FROM locked l WHERE a.id=l.id`, args, nil)
}
