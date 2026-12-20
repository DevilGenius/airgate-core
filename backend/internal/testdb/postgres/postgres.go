// Package postgres prepares opt-in, empty disposable databases. It never
// resets a schema or bypasses the production migration checksum checks.
package postgres

import (
	"database/sql"
	"os"
	"testing"

	"entgo.io/ent/dialect"
	entsql "entgo.io/ent/dialect/sql"
	"entgo.io/ent/dialect/sql/schema"
	_ "github.com/lib/pq"

	"github.com/DevilGenius/airgate-core/ent"
	"github.com/DevilGenius/airgate-core/internal/bootstrap"
)

func Open(t *testing.T, env, database string, beforeUpgrade func(*sql.DB)) (*sql.DB, *ent.Client) {
	t.Helper()
	dsn := os.Getenv(env)
	if dsn == "" {
		t.Skipf("requires an empty disposable %s database", database)
	}
	db, err := sql.Open("postgres", dsn)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := db.Close(); err != nil {
			t.Error(err)
		}
	})
	ctx := t.Context()
	var empty bool
	if err = db.QueryRowContext(ctx, `SELECT current_database()=$1 AND NOT EXISTS (SELECT FROM pg_tables WHERE schemaname='public')`, database).Scan(&empty); err != nil || !empty {
		t.Fatalf("requires an empty disposable %s database: %v", database, err)
	}
	driver := entsql.OpenDB(dialect.Postgres, db)
	client := ent.NewClient(ent.Driver(driver))
	if err = client.Schema.Create(ctx, schema.WithHooks(bootstrap.DeferUsageIndexes)); err != nil {
		t.Fatal(err)
	}
	if beforeUpgrade != nil {
		beforeUpgrade(db)
	}
	if err = bootstrap.RunSystemUpgrades(ctx, driver); err != nil {
		t.Fatal(err)
	}
	return db, client
}
