// Package usage holds shared PostgreSQL postings. Both Ent batches and the
// routing journal pass their existing transaction; this package never commits.
package usage

import (
	"context"
	"errors"

	"entgo.io/ent/dialect"
	entsql "entgo.io/ent/dialect/sql"
	"github.com/lib/pq"
)

var ErrMismatch = errors.New("usage posting: owner, key or quota mismatch")

type Delta struct {
	UserID, KeyID int64
	Debit, Billed string
}

// PostBalances aggregates decimal amounts inside PostgreSQL. Lock users before
// keys, each in stable ID order. A mismatched owner or negative resulting quota
// must abort the caller's transaction, not silently update fewer rows.
func PostBalances(ctx context.Context, tx dialect.ExecQuerier, batch []Delta) error {
	if len(batch) == 0 {
		return nil
	}
	owners := make(map[int64]struct{}, len(batch))
	keys := make(map[int64]int64, len(batch))
	users := make([]int64, len(batch))
	debits := make([]string, len(batch))
	var keyIDs, keyOwners []int64
	var actual, billed []string
	for i, d := range batch {
		if d.UserID <= 0 || d.KeyID < 0 {
			return ErrMismatch
		}
		users[i], debits[i] = d.UserID, d.Debit
		owners[d.UserID] = struct{}{}
		if d.KeyID == 0 {
			continue
		}
		if prior, exists := keys[d.KeyID]; exists && prior != d.UserID {
			return ErrMismatch
		}
		keys[d.KeyID] = d.UserID
		keyIDs = append(keyIDs, d.KeyID)
		keyOwners = append(keyOwners, d.UserID)
		actual = append(actual, d.Debit)
		billed = append(billed, d.Billed)
	}
	exec := func(expected int, query string, args ...any) error {
		var result entsql.Result
		if err := tx.Exec(ctx, query, args, &result); err != nil {
			return err
		}
		n, err := result.RowsAffected()
		if err != nil {
			return err
		}
		if n != int64(expected) {
			return ErrMismatch
		}
		return nil
	}
	err := exec(len(owners), `WITH amounts AS (
 SELECT id,sum(cost::numeric(20,8)) AS debit FROM unnest($1::bigint[],$2::numeric[]) AS d(id,cost) GROUP BY id
), locked AS MATERIALIZED (
 SELECT u.id,a.debit FROM users u JOIN amounts a USING(id) ORDER BY u.id FOR NO KEY UPDATE OF u
)
UPDATE users u SET balance=u.balance-l.debit,updated_at=now() FROM locked l WHERE u.id=l.id`, pq.Array(users), pq.Array(debits))
	if err != nil || len(keys) == 0 {
		return err
	}
	return exec(len(keys), `WITH amounts AS (
 SELECT id,owner_id,sum(debit::numeric(20,8)) AS actual,sum(billed::numeric(20,8)) AS billed
 FROM unnest($1::bigint[],$2::bigint[],$3::numeric[],$4::numeric[]) AS d(id,owner_id,debit,billed)
 GROUP BY id,owner_id
), locked AS MATERIALIZED (
 SELECT k.id,a.actual,a.billed FROM api_keys k JOIN amounts a ON k.id=a.id AND k.user_api_keys=a.owner_id
 WHERE k.used_quota+a.billed>=0 AND k.used_quota_actual+a.actual>=0
 ORDER BY k.id FOR NO KEY UPDATE OF k
)
UPDATE api_keys k SET used_quota=k.used_quota+l.billed,used_quota_actual=k.used_quota_actual+l.actual,
 updated_at=now() FROM locked l WHERE k.id=l.id`, pq.Array(keyIDs), pq.Array(keyOwners), pq.Array(actual), pq.Array(billed))
}
