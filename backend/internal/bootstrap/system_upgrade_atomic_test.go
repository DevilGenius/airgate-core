package bootstrap

import (
	"database/sql/driver"
	"errors"
	"strings"
	"testing"
)

func TestRoutingUpgradeIsOneEmbeddedAtomicMigration(t *testing.T) {
	count := 0
	for _, upgrade := range loadSystemUpgrades() {
		if upgrade.ID == "20261031000100_execution_attempts" {
			t.Fatal("obsolete split migration remains embedded")
		}
		if upgrade.ID != "20261031000000_routing_catalog" {
			continue
		}
		count++
		if strings.Contains(upgrade.SQL, "account_selector") || strings.Contains(upgrade.SQL, "routing_targets") || strings.Contains(upgrade.SQL, "routing_group_account_priorities") {
			t.Fatal("inline routes and member schedules must not use legacy tables")
		}
		if !atomicSystemUpgrade(upgrade.SQL) {
			t.Fatal("routing upgrade is not atomic")
		}
		if _, err := atomicUpgradeStatements(upgrade.SQL); err != nil {
			t.Fatal(err)
		}
		if strings.Count(upgrade.SQL, "CREATE TABLE public.routing_") != 8 {
			t.Fatal("expected four configuration/control tables, two temporary journals, task receipts and adjustment audit")
		}
		for _, required := range []string{"CREATE TABLE public.routing_task_receipts", "CREATE TRIGGER routing_check_execution_receipt", "REFERENCES public.routing_execution_requests(request_id) ON DELETE CASCADE", "CREATE INDEX routing_execution_expiry_idx", "final_settlement jsonb NOT NULL"} {
			if !strings.Contains(upgrade.SQL, required) {
				t.Fatalf("missing journal lifecycle requirement: %s", required)
			}
		}
		if !strings.Contains(upgrade.SQL, "CREATE TABLE public.routing_adjustments") || !strings.Contains(upgrade.SQL, "CREATE TRIGGER routing_adjustment_immutable") {
			t.Fatal("missing append-only adjustment ledger")
		}
		if !strings.Contains(upgrade.SQL, "CREATE TABLE public.routing_execution_attempts") || !strings.Contains(upgrade.SQL, "CREATE FUNCTION public.routing_publish_bundle") {
			t.Fatal("merged migration incomplete")
		}
		for _, forbidden := range []string{"CREATE SCHEMA", "routing.", "ALL TABLES IN SCHEMA", "ALL SEQUENCES IN SCHEMA", "ALL FUNCTIONS IN SCHEMA", "routing_active", "routing_configs", "routing_group_routes", "config_key", "routing_channels", "channel_key", "endpoint text", "endpoint_config"} {
			if strings.Contains(upgrade.SQL, forbidden) {
				t.Fatalf("unexpected schema or broad privilege operation: %s", forbidden)
			}
		}
		for _, required := range []string{"CREATE TABLE public.routing_group_bindings", "CREATE FUNCTION public.routing_bind_group", "only published bundles can be bound", "binding revision conflict", "event_kind", "draft publication must commit atomically", "request_models jsonb", "capability_contracts jsonb", "ALTER TABLE public.account_groups", "ADD COLUMN pool_key", "ADD COLUMN priority integer NOT NULL DEFAULT 1000 CHECK (priority BETWEEN -99999 AND 99999)", "CREATE INDEX account_groups_routing_idx ON public.account_groups(group_id, pool_key, priority DESC, account_id)", "DROP COLUMN IF EXISTS scheduling_weight", "DROP COLUMN IF EXISTS priority"} {
			if !strings.Contains(upgrade.SQL, required) {
				t.Fatalf("missing routing catalog requirement: %s", required)
			}
		}
	}
	if count != 1 {
		t.Fatal("routing migration missing or duplicated")
	}
}

func TestAtomicUpgradeRecordsBeforeCommitAndRollsBackOnRecordFailure(t *testing.T) {
	for _, failRecord := range []bool{false, true} {
		state := &systemUpgradeMockState{applied: map[string]*string{}}
		failure := errors.New("record unavailable")
		state.onExec = func(query string, _ []driver.NamedValue) error {
			if failRecord && strings.Contains(query, "INSERT INTO public.system_upgrade") {
				return failure
			}
			return nil
		}
		db := openSystemUpgradeMockDB(t, state)
		conn, err := db.Conn(t.Context())
		if err != nil {
			t.Fatal(err)
		}
		err = executeAtomicSystemUpgrade(t.Context(), conn, systemUpgrade{ID: "fixture", SQL: "BEGIN; CREATE SCHEMA fixture; COMMIT;", Checksum: "digest"})
		_ = conn.Close()
		_ = db.Close()
		if failRecord {
			if !errors.Is(err, failure) || !state.execContains("ROLLBACK") || state.execContains("COMMIT") {
				t.Fatalf("failed record committed: %v %v", err, state.execs)
			}
		} else {
			if err != nil || len(state.execs) != 4 || !strings.Contains(state.execs[2], "INSERT INTO public.system_upgrade") || state.execs[3] != "COMMIT" {
				t.Fatalf("wrong commit ordering: %v %v", err, state.execs)
			}
		}
	}
}

func TestAtomicUpgradeRejectsMultipleTransactionBoundaries(t *testing.T) {
	for _, source := range []string{"CREATE SCHEMA fixture;", "BEGIN; SELECT 1;", "BEGIN; SELECT 1; COMMIT; SELECT 2;", "BEGIN; SELECT 1; COMMIT; BEGIN; SELECT 2; COMMIT;"} {
		if _, err := atomicUpgradeStatements(source); err == nil {
			t.Fatal("accepted non-atomic source", source)
		}
	}
}
