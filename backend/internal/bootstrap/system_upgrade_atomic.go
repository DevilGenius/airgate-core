package bootstrap

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"fmt"
	"strings"
	"time"
)

// Opt-in for unpublished migrations. Historical SQL/checksums are unchanged.
// Required for non-idempotent DDL: recording completion after COMMIT leaves a
// crash window where a restart tries to create an already committed schema.
func atomicSystemUpgrade(source string) bool {
	for _, line := range strings.Split(source, "\n") {
		line = strings.TrimSpace(line)
		if line == "-- atomic: true" {
			return true
		}
		if line != "" && !strings.HasPrefix(line, "--") {
			break
		}
	}
	return false
}

func atomicUpgradeStatements(source string) ([]string, error) {
	batches, err := systemUpgradeSQLBatches(source)
	if err != nil {
		return nil, err
	}
	if len(batches) != 1 || len(batches[0]) < 3 {
		return nil, fmt.Errorf("atomic upgrade requires exactly one explicit transaction")
	}
	return batches[0], nil
}

func executeAtomicSystemUpgrade(ctx context.Context, conn *sql.Conn, upgrade systemUpgrade) error {
	statements, err := atomicUpgradeStatements(upgrade.SQL)
	if err != nil {
		return err
	}
	return retrySystemUpgradeLock(ctx, "atomic system upgrade "+upgrade.ID, func(attemptCtx context.Context) (err error) {
		start := time.Now()
		defer func() {
			if err == nil {
				return
			}
			cleanup, cancel := context.WithTimeout(context.Background(), 2*time.Second)
			defer cancel()
			if _, rollbackErr := conn.ExecContext(cleanup, "ROLLBACK"); rollbackErr != nil {
				_ = conn.Raw(func(any) error { return driver.ErrBadConn })
				err = fmt.Errorf("atomic migration rollback failed: %v (original: %v)", rollbackErr, err)
			}
		}()
		for _, statement := range statements[:len(statements)-1] {
			if err = execSystemUpgradeOnce(attemptCtx, conn, statement); err != nil {
				return err
			}
		}
		const recordSQL = `INSERT INTO public.system_upgrade (id, description, checksum, duration_ms) VALUES ($1,$2,$3,$4)`
		if err = execSystemUpgradeOnce(attemptCtx, conn, recordSQL, upgrade.ID, upgrade.Description, upgrade.Checksum, time.Since(start).Milliseconds()); err != nil {
			return err
		}
		return execSystemUpgradeOnce(attemptCtx, conn, statements[len(statements)-1])
	})
}
