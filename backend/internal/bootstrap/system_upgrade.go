package bootstrap

import (
	"context"
	"crypto/sha256"
	stdsql "database/sql"
	"database/sql/driver"
	"embed"
	"encoding/hex"
	"errors"
	"fmt"
	"io/fs"
	"log/slog"
	"path/filepath"
	"sort"
	"strings"
	"time"

	entsql "entgo.io/ent/dialect/sql"

	sdk "github.com/DevilGenius/airgate-sdk/sdkgo"
)

const (
	systemUpgradeQualifiedTable        = "public.system_upgrade"
	systemUpgradeAdvisoryLockKey int64 = 2026052809517
)

//go:embed migrations/*.sql
var systemUpgradeFiles embed.FS

type systemUpgrade struct {
	ID          string
	Description string
	Checksum    string
	SQL         string
}

// RunSystemUpgrades applies required versioned SQL before serving requests.
// Lock contention retries until ctx is canceled; other failures return to the caller.
func RunSystemUpgrades(ctx context.Context, drv *entsql.Driver) error {
	if drv == nil {
		return nil
	}
	upgrades := loadSystemUpgrades()
	if len(upgrades) == 0 {
		return nil
	}

	connectionCtx, cancel := context.WithTimeout(ctx, 30*time.Second)
	conn, err := drv.DB().Conn(connectionCtx)
	cancel()
	if err != nil {
		return fmt.Errorf("open system upgrade connection: %w", err)
	}
	defer func() { _ = conn.Close() }()
	if err := execSystemUpgrade(ctx, conn, "set migration lock deadline", `SET lock_timeout='2s'`); err != nil {
		return fmt.Errorf("set migration lock deadline: %w", err)
	}
	defer func() {
		cleanup, stop := context.WithTimeout(context.Background(), 2*time.Second)
		defer stop()
		if _, err := conn.ExecContext(cleanup, `RESET lock_timeout`); err != nil {
			_ = conn.Raw(func(any) error { return driver.ErrBadConn })
		}
	}()

	defer func() {
		cleanup, stop := context.WithTimeout(context.Background(), 2*time.Second)
		defer stop()
		if _, err := conn.ExecContext(cleanup, `SELECT pg_advisory_unlock($1)`, systemUpgradeAdvisoryLockKey); err != nil {
			slog.Warn("system_upgrade_unlock_failed", sdk.LogFieldError, err)
			_ = conn.Raw(func(any) error { return driver.ErrBadConn })
		}
	}()
	if err := execSystemUpgrade(ctx, conn, "lock system upgrades", `SELECT pg_advisory_lock($1)`, systemUpgradeAdvisoryLockKey); err != nil {
		return fmt.Errorf("lock system upgrades: %w", err)
	}

	if err := prepareSystemUpgradeTable(ctx, conn); err != nil {
		return fmt.Errorf("prepare system_upgrade table: %w", err)
	}

	for _, upgrade := range upgrades {
		var appliedChecksum stdsql.NullString
		const appliedSQL = `SELECT checksum FROM public.system_upgrade WHERE id = $1`
		err := retrySystemUpgradeLock(ctx, "check system upgrade "+upgrade.ID, func(attemptCtx context.Context) error {
			queryCtx, cancel := context.WithTimeout(attemptCtx, 30*time.Second)
			defer cancel()
			return conn.QueryRowContext(queryCtx, appliedSQL, upgrade.ID).Scan(&appliedChecksum)
		})
		if err == nil {
			if appliedChecksum.Valid && appliedChecksum.String != "" && appliedChecksum.String != upgrade.Checksum {
				return fmt.Errorf("verify system upgrade checksum %s: recorded=%s current=%s", upgrade.ID, appliedChecksum.String, upgrade.Checksum)
			}
			if !appliedChecksum.Valid || appliedChecksum.String == "" {
				const updateSQL = `UPDATE public.system_upgrade
					SET checksum = $2, description = $3
					WHERE id = $1 AND checksum = ''`
				if err := execSystemUpgrade(ctx, conn, "backfill system upgrade checksum "+upgrade.ID, updateSQL, upgrade.ID, upgrade.Checksum, upgrade.Description); err != nil {
					return fmt.Errorf("backfill system upgrade checksum %s: %w", upgrade.ID, err)
				}
			}
			continue
		}
		if !errors.Is(err, stdsql.ErrNoRows) {
			return fmt.Errorf("check system upgrade %s: %w", upgrade.ID, err)
		}
		if maintenanceOnly(upgrade) {
			slog.Info("system_upgrade_deferred", "id", upgrade.ID, "reason", "concurrent index maintenance runs after HTTP startup")
			continue
		}

		start := time.Now()
		slog.Info("system_upgrade_start", "id", upgrade.ID)
		if atomicSystemUpgrade(upgrade.SQL) {
			if err := executeAtomicSystemUpgrade(ctx, conn, upgrade); err != nil {
				return fmt.Errorf("run atomic system upgrade %s: %w", upgrade.ID, err)
			}
			slog.Info("system_upgrade_done", "id", upgrade.ID, "duration_ms", time.Since(start).Milliseconds())
			continue
		}
		if err := executeSystemUpgradeSQL(ctx, conn, upgrade); err != nil {
			return fmt.Errorf("run system upgrade %s: %w", upgrade.ID, err)
		}
		duration := time.Since(start).Milliseconds()
		const insertSQL = `INSERT INTO public.system_upgrade (id, description, checksum, duration_ms)
			VALUES ($1, $2, $3, $4)
			ON CONFLICT (id) DO NOTHING`
		if err := execSystemUpgrade(ctx, conn, "record system upgrade "+upgrade.ID, insertSQL, upgrade.ID, upgrade.Description, upgrade.Checksum, duration); err != nil {
			return fmt.Errorf("record system upgrade %s: %w", upgrade.ID, err)
		}
		slog.Info("system_upgrade_done", "id", upgrade.ID, "duration_ms", duration)
	}
	return nil
}

func prepareSystemUpgradeTable(ctx context.Context, conn *stdsql.Conn) error {
	const createTableSQL = `CREATE TABLE IF NOT EXISTS public.system_upgrade (
		id text PRIMARY KEY,
		description text NOT NULL DEFAULT '',
		checksum text NOT NULL DEFAULT '',
		applied_at timestamptz NOT NULL DEFAULT now(),
		duration_ms bigint NOT NULL DEFAULT 0
	)`
	if err := execSystemUpgrade(ctx, conn, "create system_upgrade table", createTableSQL); err != nil {
		return fmt.Errorf("create %s table: %w", systemUpgradeQualifiedTable, err)
	}
	if err := ensureSystemUpgradeColumns(ctx, conn, systemUpgradeQualifiedTable); err != nil {
		return err
	}
	if err := normalizeSystemUpgradePrimaryKey(ctx, conn); err != nil {
		return err
	}

	return nil
}

func ensureSystemUpgradeColumns(ctx context.Context, conn *stdsql.Conn, table string) error {
	statements := []string{
		"ALTER TABLE " + table + " ADD COLUMN IF NOT EXISTS id text",
		"ALTER TABLE " + table + " ADD COLUMN IF NOT EXISTS description text",
		"ALTER TABLE " + table + " ADD COLUMN IF NOT EXISTS checksum text",
		"ALTER TABLE " + table + " ADD COLUMN IF NOT EXISTS applied_at timestamptz",
		"ALTER TABLE " + table + " ADD COLUMN IF NOT EXISTS duration_ms bigint",
		"UPDATE " + table + " SET description = '' WHERE description IS NULL",
		"UPDATE " + table + " SET checksum = '' WHERE checksum IS NULL",
		"UPDATE " + table + " SET applied_at = now() WHERE applied_at IS NULL",
		"UPDATE " + table + " SET duration_ms = 0 WHERE duration_ms IS NULL",
		"ALTER TABLE " + table + " ALTER COLUMN description SET DEFAULT ''",
		"ALTER TABLE " + table + " ALTER COLUMN description SET NOT NULL",
		"ALTER TABLE " + table + " ALTER COLUMN checksum SET DEFAULT ''",
		"ALTER TABLE " + table + " ALTER COLUMN checksum SET NOT NULL",
		"ALTER TABLE " + table + " ALTER COLUMN applied_at SET DEFAULT now()",
		"ALTER TABLE " + table + " ALTER COLUMN applied_at SET NOT NULL",
		"ALTER TABLE " + table + " ALTER COLUMN duration_ms SET DEFAULT 0",
		"ALTER TABLE " + table + " ALTER COLUMN duration_ms SET NOT NULL",
	}
	for _, statement := range statements {
		if err := execSystemUpgrade(ctx, conn, "ensure system_upgrade columns", statement); err != nil {
			return fmt.Errorf("ensure %s columns: %w", table, err)
		}
	}
	return nil
}

func normalizeSystemUpgradePrimaryKey(ctx context.Context, conn *stdsql.Conn) error {
	const ensurePrimaryKeySQL = `DO $$
	BEGIN
		IF NOT EXISTS (
			SELECT 1
			FROM pg_constraint c
			JOIN pg_class t ON t.oid = c.conrelid
			JOIN pg_namespace n ON n.oid = t.relnamespace
			WHERE n.nspname = 'public'
				AND t.relname = 'system_upgrade'
				AND c.contype = 'p'
		) THEN
			ALTER TABLE public.system_upgrade ADD CONSTRAINT system_upgrade_pkey PRIMARY KEY (id);
		END IF;
	END $$`
	if err := execSystemUpgrade(ctx, conn, "ensure system_upgrade primary key", ensurePrimaryKeySQL); err != nil {
		return fmt.Errorf("ensure %s primary key: %w", systemUpgradeQualifiedTable, err)
	}
	return nil
}

func loadSystemUpgrades() []systemUpgrade {
	entries, err := fs.ReadDir(systemUpgradeFiles, "migrations")
	if err != nil {
		panicSystemUpgrade("read system upgrade files", err)
	}
	sort.Slice(entries, func(i, j int) bool {
		return entries[i].Name() < entries[j].Name()
	})

	upgrades := make([]systemUpgrade, 0, len(entries))
	for _, entry := range entries {
		if entry.IsDir() || filepath.Ext(entry.Name()) != ".sql" {
			continue
		}
		if err := validateSystemUpgradeFilename(entry.Name()); err != nil {
			panicSystemUpgrade("validate system upgrade "+entry.Name(), err)
		}
		path := filepath.ToSlash(filepath.Join("migrations", entry.Name()))
		data, err := systemUpgradeFiles.ReadFile(path)
		if err != nil {
			panicSystemUpgrade("read system upgrade "+entry.Name(), err)
		}
		id := strings.TrimSuffix(entry.Name(), ".sql")
		sql := normalizeSystemUpgradeSQL(data)
		upgrades = append(upgrades, systemUpgrade{
			ID:          id,
			Description: systemUpgradeDescription(sql, id),
			Checksum:    systemUpgradeChecksum(sql),
			SQL:         sql,
		})
	}
	return upgrades
}

func normalizeSystemUpgradeSQL(data []byte) string {
	sql := string(data)
	sql = strings.ReplaceAll(sql, "\r\n", "\n")
	sql = strings.ReplaceAll(sql, "\r", "\n")
	return sql
}

func systemUpgradeChecksum(sql string) string {
	hash := sha256.Sum256([]byte(sql))
	return hex.EncodeToString(hash[:])
}

func validateSystemUpgradeFilename(name string) error {
	id := strings.TrimSuffix(name, ".sql")
	if len(id) < len("20060102150405_")+1 || id[14] != '_' {
		return fmt.Errorf("must use YYYYMMDDHHMMSS_description.sql")
	}
	if _, err := time.Parse("20060102150405", id[:14]); err != nil {
		return fmt.Errorf("invalid timestamp prefix: %w", err)
	}
	if strings.TrimSpace(id[15:]) == "" {
		return fmt.Errorf("missing description after timestamp")
	}
	return nil
}

func systemUpgradeDescription(sql, fallback string) string {
	for _, line := range strings.Split(sql, "\n") {
		line = strings.TrimSpace(line)
		if strings.HasPrefix(line, "-- description:") {
			return strings.TrimSpace(strings.TrimPrefix(line, "-- description:"))
		}
	}
	return fallback
}

func executeSystemUpgradeSQL(ctx context.Context, conn *stdsql.Conn, upgrade systemUpgrade) error {
	source, err := startupUpgradeSQL(upgrade)
	if err != nil {
		return err
	}
	batches, err := systemUpgradeSQLBatches(source)
	if err != nil {
		return fmt.Errorf("validate transaction boundaries in %s: %w", upgrade.ID, err)
	}
	for _, statements := range batches {
		if err := execSystemUpgradeBatch(ctx, conn, "run system upgrade "+upgrade.ID, statements); err != nil {
			return fmt.Errorf("execute statement in %s: %w", upgrade.ID, err)
		}
	}
	return nil
}

// Published migrations and their recorded checksums stay immutable. New
// installations apply the legacy projection DDL, then use resumable maintenance
// for its historical data instead of TRUNCATE/full aggregation during startup.
func startupUpgradeSQL(upgrade systemUpgrade) (string, error) {
	if upgrade.ID != "20260701012000_usage_hourly_rollups" {
		return upgrade.SQL, nil
	}
	ddl, _, found := strings.Cut(upgrade.SQL, "\nTRUNCATE TABLE public.usage_hourly_rollups;")
	if !found {
		return "", fmt.Errorf("legacy rollup migration layout changed; cannot separate its backfill safely")
	}
	slog.Info("usage_rollup_backfill_deferred", "migration", upgrade.ID, "command", "go run ./cmd/usage-rollup-backfill -config <core-config>")
	return ddl, nil
}

func splitSQLStatements(sql string) []string {
	var statements []string
	start := 0
	inSingleQuote := false
	inDoubleQuote := false
	inLineComment := false
	inBlockComment := false
	dollarTag := ""

	for i := 0; i < len(sql); i++ {
		ch := sql[i]
		next := byte(0)
		if i+1 < len(sql) {
			next = sql[i+1]
		}

		switch {
		case inLineComment:
			if ch == '\n' {
				inLineComment = false
			}
			continue
		case inBlockComment:
			if ch == '*' && next == '/' {
				inBlockComment = false
				i++
			}
			continue
		case dollarTag != "":
			if strings.HasPrefix(sql[i:], dollarTag) {
				i += len(dollarTag) - 1
				dollarTag = ""
			}
			continue
		case inSingleQuote:
			if ch == '\'' {
				if next == '\'' {
					i++
				} else {
					inSingleQuote = false
				}
			}
			continue
		case inDoubleQuote:
			if ch == '"' {
				if next == '"' {
					i++
				} else {
					inDoubleQuote = false
				}
			}
			continue
		}

		if ch == '-' && next == '-' {
			inLineComment = true
			i++
			continue
		}
		if ch == '/' && next == '*' {
			inBlockComment = true
			i++
			continue
		}
		if ch == '\'' {
			inSingleQuote = true
			continue
		}
		if ch == '"' {
			inDoubleQuote = true
			continue
		}
		if ch == '$' {
			if tag, ok := sqlDollarTag(sql[i:]); ok {
				dollarTag = tag
				i += len(tag) - 1
				continue
			}
		}
		if ch == ';' {
			stmt := strings.TrimSpace(sql[start:i])
			if stmt != "" {
				statements = append(statements, stmt)
			}
			start = i + 1
		}
	}

	tail := strings.TrimSpace(sql[start:])
	if tail != "" {
		statements = append(statements, tail)
	}
	return statements
}

func sqlDollarTag(sql string) (string, bool) {
	if sql == "" || sql[0] != '$' {
		return "", false
	}
	for i := 1; i < len(sql); i++ {
		ch := sql[i]
		if ch == '$' {
			return sql[:i+1], true
		}
		if (ch < 'a' || ch > 'z') && (ch < 'A' || ch > 'Z') && (ch < '0' || ch > '9') && ch != '_' {
			return "", false
		}
	}
	return "", false
}

func panicSystemUpgrade(action string, err error) {
	if err != nil {
		err = fmt.Errorf("%s: %w", action, err)
	} else {
		err = fmt.Errorf("%s", action)
	}
	slog.Error("system_upgrade_failed", sdk.LogFieldError, err)
	panic(err)
}
