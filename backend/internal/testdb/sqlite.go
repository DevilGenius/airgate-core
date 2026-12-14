package testdb

import (
	"context"
	"database/sql"
	"strings"
	"testing"

	"entgo.io/ent/dialect"
	entsql "entgo.io/ent/dialect/sql"
	entschema "entgo.io/ent/dialect/sql/schema"

	"github.com/DevilGenius/airgate-core/ent"
	"github.com/DevilGenius/airgate-core/ent/migrate"
)

// OpenEnt opens a SQLite-backed ent client for tests.
// The ent dialect stays SQLite while the database/sql driver is selected by
// build tags, so tests work both with cgo and with CGO_ENABLED=0.
func OpenEnt(t *testing.T, dsn string, migrateOpts ...entschema.MigrateOption) *ent.Client {
	t.Helper()

	db, err := sql.Open(sqliteDriverName, dsn)
	if err != nil {
		t.Fatalf("open sqlite test db: %v", err)
	}
	db.SetMaxOpenConns(1)
	if _, err := db.ExecContext(context.Background(), "PRAGMA foreign_keys = ON"); err != nil {
		_ = db.Close()
		t.Fatalf("enable sqlite foreign keys: %v", err)
	}

	client := ent.NewClient(ent.Driver(entsql.OpenDB(dialect.SQLite, db)))
	tables, err := entschema.CopyTables(migrate.Tables)
	if err != nil {
		_ = client.Close()
		t.Fatalf("copy migration tables: %v", err)
	}
	if err := migrate.Create(context.Background(), client.Schema, tables, migrateOpts...); err != nil {
		_ = client.Close()
		t.Fatalf("migrate sqlite test db: %v", err)
	}
	// Match the membership columns owned by the routing catalog migration.
	for _, column := range []string{
		"pool_key TEXT NOT NULL DEFAULT 'default' CHECK (length(pool_key) BETWEEN 1 AND 64 AND pool_key GLOB '[a-z0-9]*' AND pool_key NOT GLOB '*[^a-z0-9._-]*')",
		"priority INTEGER NOT NULL DEFAULT 1000 CHECK (priority BETWEEN -99999 AND 99999)",
	} {
		var exists int
		if err := db.QueryRow(`SELECT count(*) FROM pragma_table_info('account_groups') WHERE name=?`, strings.Fields(column)[0]).Scan(&exists); err != nil {
			t.Fatal(err)
		}
		if exists != 0 {
			continue
		}
		if _, err := db.ExecContext(context.Background(), "ALTER TABLE account_groups ADD COLUMN "+column); err != nil {
			_ = client.Close()
			t.Fatalf("create membership attributes: %v", err)
		}
	}
	if _, err := db.Exec(`CREATE INDEX IF NOT EXISTS account_groups_routing_idx ON account_groups(group_id, pool_key, priority DESC, account_id)`); err != nil {
		_ = client.Close()
		t.Fatalf("create membership index: %v", err)
	}
	// Only the columns read by the group overview are needed in SQLite.
	if _, err := db.Exec(`CREATE TABLE IF NOT EXISTS routing_bundles (
		id INTEGER PRIMARY KEY, active_version_id INTEGER, title TEXT NOT NULL
	); CREATE TABLE IF NOT EXISTS routing_group_bindings (
		group_id INTEGER PRIMARY KEY, bundle_id INTEGER
	)`); err != nil {
		_ = client.Close()
		t.Fatalf("create group routing tables: %v", err)
	}
	// SQL-managed table: intentionally separate from the accounts Ent schema.
	if _, err := db.ExecContext(context.Background(), `CREATE TABLE IF NOT EXISTS account_name_counters (
		platform TEXT NOT NULL,
		naming_date DATE NOT NULL,
		plan_type TEXT NOT NULL,
		last_index BIGINT NOT NULL DEFAULT 0 CHECK (last_index >= 0),
		PRIMARY KEY (platform, naming_date, plan_type)
	)`); err != nil {
		_ = client.Close()
		t.Fatalf("create account name counters: %v", err)
	}
	return client
}

func OpenMemoryEnt(t *testing.T, name string, migrateOpts ...entschema.MigrateOption) *ent.Client {
	t.Helper()
	return OpenEnt(t, "file:"+name+"?mode=memory&cache=shared&_fk=1", migrateOpts...)
}
