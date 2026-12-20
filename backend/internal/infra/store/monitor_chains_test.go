package store_test

import (
	"context"
	"database/sql"
	"testing"
	"time"

	"entgo.io/ent/dialect"
	entsql "entgo.io/ent/dialect/sql"

	"github.com/DevilGenius/airgate-core/ent"
	monitor "github.com/DevilGenius/airgate-core/internal/app/monitor"
	"github.com/DevilGenius/airgate-core/internal/bootstrap"
	"github.com/DevilGenius/airgate-core/internal/infra/store"
	"github.com/DevilGenius/airgate-core/internal/monitoring"
	rm "github.com/DevilGenius/airgate-core/internal/requestmonitoring"
	"github.com/DevilGenius/airgate-core/internal/testdb"
	"github.com/DevilGenius/airgate-core/internal/testdb/postgres"
)

func TestChainOrderingAndEventFilters(t *testing.T) {
	client := testdb.OpenMemoryEnt(t, "monitor_chain_filters")
	defer func() { _ = client.Close() }()
	checkChains(t, client)
}

func TestPostgresMonitorReplacement(t *testing.T) {
	// Only a new empty disposable database is accepted. Simulate a populated
	// legacy installation and let the real startup runner record its checksum.
	db, client := postgres.Open(t, "AIRGATE_MONITOR_EPHEMERAL_DSN", "airgate_monitor_test", func(db *sql.DB) {
		for _, name := range []string{"monitor_events", "monitor_request_events", "monitor_request_trace"} {
			if _, err := db.Exec("CREATE TABLE " + name + " (id bigint); INSERT INTO " + name + " VALUES(1)"); err != nil {
				t.Fatal(err)
			}
		}
	})
	ctx := t.Context()
	var removed bool
	if err := db.QueryRow(`SELECT to_regclass('public.monitor_events') IS NULL AND to_regclass('public.monitor_request_events') IS NULL AND to_regclass('public.monitor_request_trace') IS NULL`).Scan(&removed); err != nil || !removed {
		t.Fatal(removed, err)
	}
	checkChains(t, client)
	if err := client.Schema.Create(ctx); err != nil {
		t.Fatal(err)
	}
	if err := bootstrap.RunSystemUpgrades(ctx, entsql.OpenDB(dialect.Postgres, db)); err != nil {
		t.Fatal(err)
	}
	if err := bootstrap.RunUsageMaintenance(ctx, db); err != nil {
		t.Fatal(err)
	}
	if n := client.MonitorRequestEvent.Query().CountX(ctx); n != 3 {
		t.Fatalf("second startup changed %d chains", n)
	}
}

func checkChains(t *testing.T, client *ent.Client) {
	ctx := t.Context()
	repo := store.NewMonitorStore(client)
	checkIncidents(t, repo)
	svc := monitor.NewService(repo, monitor.WithFlushBatchSize(2), monitor.WithRequestTrace(true))
	run, cancel := context.WithCancel(ctx)
	done := make(chan struct{})
	go func() { defer close(done); svc.StartAggregatorLoop(run) }()
	traceDone := make(chan struct{})
	go func() { defer close(traceDone); svc.StartRequestTraceLoop(run) }()
	now := time.Now().UTC().Truncate(time.Second).Add(-time.Minute)
	e := rm.EventInput{RequestID: "slow", Type: rm.TypeSucceeded, GroupID: 1, Source: rm.SourceHTTP, Stage: "execution", Model: "alpha", HTTPStatus: 200, StartedAt: now.Add(-time.Minute), ObservedAt: now.Add(700 * time.Millisecond), DurationMS: 60700}
	e.Report.Append(rm.Dispatch{AttemptRef: rm.AttemptRef{ID: "a", Kind: "initial"}, AccountID: "7", AccountName: "Blue", HTTPStatus: 401, DisabledAt: now.Add(-time.Second)})
	e.Report.Append(rm.Dispatch{AttemptRef: rm.AttemptRef{ID: "b", Kind: "retry", Completed: true}, AccountID: "8"})
	svc.RecordRequest(ctx, e)
	svc.RecordRequest(ctx, rm.EventInput{RequestID: "plain", Type: rm.TypeFailed, StartedAt: now, ObservedAt: e.ObservedAt, Stage: "execution", HTTPStatus: 400})
	if !svc.RecordRequestTrace(ctx, rm.EventInput{RequestID: "trace", Type: rm.TypeFailed, Stage: "selection", GroupID: 2, Model: "beta", StartedAt: now.Add(50 * time.Millisecond), ObservedAt: now.Add(100 * time.Millisecond), HTTPStatus: 503, Report: rm.Report{NoUpstream: true}}, rm.TraceInput{RequestID: "trace", RequestBody: []byte(`{"input":"fixture"}`)}) {
		cancel()
		t.Fatal("trace not accepted")
	}
	// Start shutdown only once both independent workers committed their writes.
	for deadline := time.Now().Add(5 * time.Second); svc.RuntimeStats().FlushedTotal < 3 && time.Now().Before(deadline); {
		time.Sleep(5 * time.Millisecond)
	}
	cancel()
	<-done
	<-traceDone
	if n := client.MonitorRequestEvent.Query().CountX(ctx); n != 3 {
		t.Fatalf("got %d chains", n)
	}
	list := func(f monitor.RequestListFilter) monitor.RequestListResult {
		f.Compact = true
		p, err := repo.ListRequests(ctx, f)
		if err != nil {
			t.Fatal(err)
		}
		return p
	}
	for _, tc := range []struct {
		sort string
		ids  []string
	}{{"finished_at", []string{"plain", "slow", "trace"}}, {"started_at", []string{"trace", "plain", "slow"}}} {
		f := monitor.RequestListFilter{Sort: tc.sort, Limit: 1}
		for i, id := range tc.ids {
			p := list(f)
			if len(p.List) != 1 || p.List[0].RequestID != id || p.HasMore != (i != 2) {
				t.Fatalf("%s page %d: %+v", tc.sort, i, p)
			}
			f.Cursor = p.NextCursor
		}
	}
	for kind, id := range map[string]string{monitoring.TraceWritten: "trace", monitoring.NoUpstream: "trace", monitoring.AccountDisabled: "slow", "none": "plain"} {
		p := list(monitor.RequestListFilter{EventKind: kind})
		if len(p.List) != 1 || p.List[0].RequestID != id {
			t.Fatalf("%s filter: %+v", kind, p)
		}
	}
	p := list(monitor.RequestListFilter{Retried: true, Search: "blue"})
	if len(p.List) != 1 || len(p.List[0].Events) != 1 || p.List[0].Events[0].Attempt != 1 || p.List[0].Events[0].AccountID != "7" {
		t.Fatal(p)
	}
	if got := list(monitor.RequestListFilter{Execution: "retried"}); len(got.List) != 1 || got.List[0].RequestID != "slow" {
		t.Fatalf("execution=retried: %+v", got)
	}
	if got := list(monitor.RequestListFilter{Execution: "no_upstream"}); len(got.List) != 2 {
		t.Fatalf("execution=no_upstream: %+v", got)
	}
	if got := list(monitor.RequestListFilter{Execution: "not_retried"}); len(got.List) != 0 {
		t.Fatalf("execution=not_retried: %+v", got)
	}
	if summary, err := repo.RequestSummary(ctx); err != nil || summary.Requests != 3 || summary.Attempts != 2 || summary.Events != 3 || summary.Retries != 1 {
		t.Fatalf("chain totals: %+v %v", summary, err)
	}
	if n, err := svc.ClearRequestTraces(ctx); n != 1 || err != nil {
		t.Fatal(n, err)
	}
	trace := list(monitor.RequestListFilter{EventKind: monitoring.TraceWritten}).List[0]
	if trace.TraceHash == "" || len(trace.Events) != 2 || !trace.UpdatedAt.After(trace.CreatedAt) {
		t.Fatalf("lost trace occurrence: %+v", trace)
	}
	if _, err := repo.GetRequestTrace(ctx, trace.TraceHash); err == nil {
		t.Fatal("payload was not cleared")
	}
}

func checkIncidents(t *testing.T, repo *store.MonitorStore) {
	ctx := t.Context()
	now := time.Now().UTC().Truncate(time.Microsecond)
	first := monitor.QueuedEvent{Event: monitor.Event{Hash: "f", Type: monitoring.TypeSystemError, Source: monitoring.SourceMonitorWorker, Severity: monitoring.SeverityError, RecoveryMode: monitoring.RecoveryModeManual, Title: "Trace write failed", ErrorCode: "persist_failed", Message: "db timeout", CreatedAt: now, UpdatedAt: now, ExpiresAt: now.Add(time.Hour)}}
	second := first
	second.UpdatedAt = now.Add(time.Second)
	second.CreatedAt = second.UpdatedAt
	if err := repo.InsertBatch(ctx, []monitor.QueuedEvent{first, second}); err != nil {
		t.Fatal(err)
	}
	if searched, err := repo.List(ctx, monitor.ListFilter{Search: "persist_failed"}); err != nil || len(searched.List) != 1 {
		t.Fatalf("incident search: %+v %v", searched, err)
	}
	if searched, err := repo.List(ctx, monitor.ListFilter{Search: "missing-term"}); err != nil || len(searched.List) != 0 {
		t.Fatalf("incident search miss: %+v %v", searched, err)
	}
	page, err := repo.List(ctx, monitor.ListFilter{Source: monitoring.SourceMonitorWorker})
	if err != nil || len(page.List) != 1 {
		t.Fatal(page, err)
	}
	row := page.List[0]
	if row.Occurrences != 2 || !row.CreatedAt.Equal(now) || !row.UpdatedAt.Equal(second.UpdatedAt) {
		t.Fatalf("bad incident aggregation: %+v", row)
	}
	if err := repo.Resolve(ctx, row.ID); err != nil {
		t.Fatal(err)
	}
	if err := repo.InsertBatch(ctx, []monitor.QueuedEvent{second}); err != nil {
		t.Fatal(err)
	}
	summary, err := repo.Summary(ctx)
	if err != nil || summary.ServiceActive != 1 || summary.ChecksActive != 0 {
		t.Fatalf("bad counters: %+v %v", summary, err)
	}
}
