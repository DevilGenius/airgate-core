package store

import (
	"context"
	"encoding/json/v2"
	"strings"
	"testing"
	"time"

	entsql "entgo.io/ent/dialect/sql"

	appmonitor "github.com/DevilGenius/airgate-core/internal/app/monitor"
	"github.com/DevilGenius/airgate-core/internal/pkg/httperrors"
	rm "github.com/DevilGenius/airgate-core/internal/requestmonitoring"
)

func TestRequestProjectionUsesJournalWithoutOwningIt(t *testing.T) {
	db := enttestOpen(t)
	defer func() { _ = db.Close() }()
	ctx := t.Context()
	exec := func(q string) {
		t.Helper()
		var result entsql.Result
		if err := db.Driver().Exec(ctx, q, []any{}, &result); err != nil {
			t.Fatal(err)
		}
	}
	exec(`CREATE TABLE routing_execution_requests (request_id TEXT PRIMARY KEY,state TEXT)`)
	exec(`CREATE TABLE routing_execution_attempts (request_id TEXT,attempt_id TEXT PRIMARY KEY,state TEXT,identity JSON,outcome JSON)`)
	exec(`INSERT INTO routing_execution_requests VALUES ('r','pending_reconciliation')`)
	// Deliberately insert in reverse order. Messages and arbitrary attributes are not an admin projection.
	exec(`INSERT INTO routing_execution_attempts VALUES
 ('r','c','priced','{"RouteID":"backup","Layer":2,"Platform":"openai","AccountID":"3","EffectiveModel":"selected","ExecutionModel":"wire","Interface":{"protocol":"responses"}}','{"status":"completed","evidence":"executed","timing":{"first_token_ms":7},"usage":{"scheme":"tokens","items":[{"dimensions":{"output":"42"},"attributes":{"private":"secret"}}]}}'),
 ('r','b','not_executed','{}','{"status":"failed","evidence":"rejected_before_execution","failure":{"Class":"context_exceeded","Message":"secret"}}'),
 ('r','a','not_executed','{}','{"status":"failed","failure":{"Class":"rate_limited","http_status":429}}'),
 ('r','blocked','not_executed','{}','{}')`)
	store := NewMonitorStore(db)
	service := appmonitor.NewService(store, appmonitor.WithFlushBatchSize(1))
	worker, stop := context.WithCancel(ctx)
	done := make(chan struct{})
	go func() { defer close(done); service.StartAggregatorLoop(worker) }()
	defer func() { stop(); <-done }()
	var report rm.Report
	report.Started, report.Blocked = true, 1
	report.Append(rm.Dispatch{AccountID: "1", HTTPStatus: 429, AttemptRef: rm.AttemptRef{ID: "a", Kind: "initial"}})
	report.Append(rm.Dispatch{AccountID: "2", HTTPStatus: 400, AttemptRef: rm.AttemptRef{ID: "b", Kind: "retry"}})
	report.Append(rm.Dispatch{AccountID: "3", AccountName: "acct-3", AttemptRef: rm.AttemptRef{ID: "c", Kind: "retry", Completed: true}})
	report.Errors = []rm.AttemptError{{Attempt: 1, AccountID: "1", Class: "rate_limited", Problem: httperrors.Problem{Status: 429, Message: "Retry later"}}, {Attempt: 2, AccountID: "2", Class: "context_exceeded", Problem: httperrors.Problem{Status: 400, Message: "Too many tokens"}}}
	service.RecordRequest(ctx, rm.EventInput{RequestID: "r", Fingerprint: "fp-1", GroupNameSnapshot: "group-main", Type: rm.TypeSucceeded, Stage: "execution", Report: report})
	service.RecordRequest(ctx, rm.EventInput{RequestID: "denied", Type: rm.TypeRejected, Stage: "rpm"})
	var summary appmonitor.RequestSummary
	for deadline := time.Now().Add(3 * time.Second); time.Now().Before(deadline); {
		var err error
		summary, err = service.RequestSummary(ctx)
		if err != nil {
			t.Fatal(err)
		}
		if summary.Requests == 2 {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	if summary != (appmonitor.RequestSummary{Requests: 2, Succeeded: 1, Rejected: 1, Attempts: 3, Completed: 1, Retries: 2, Blocked: 1}) {
		t.Fatalf("projection counted a retry or admission as a request: %+v", summary)
	}
	page := func(id string) appmonitor.RequestEvent {
		t.Helper()
		p, err := service.ListRequests(ctx, appmonitor.RequestListFilter{RequestID: id})
		if err != nil || len(p.List) != 1 {
			t.Fatalf("list %s: %+v %v", id, p, err)
		}
		return p.List[0]
	}
	if e := page("denied"); len(e.Attempts) != 0 || e.Detail["stage"] != "rpm" || e.Settlement != "" {
		t.Fatalf("preflight: %+v", e)
	}
	first, limit := 1, 429
	matched, err := service.ListRequests(ctx, appmonitor.RequestListFilter{AccountID: &first, UpstreamStatus: &limit, Source: "http host"})
	if err != nil || len(matched.List) != 1 || matched.List[0].RequestID != "r" {
		t.Fatalf("prior attempt filters: %+v %v", matched, err)
	}
	compact, err := service.ListRequests(ctx, appmonitor.RequestListFilter{Compact: true, Limit: 50})
	if err != nil || len(compact.List) != 2 {
		t.Fatalf("compact list: %+v %v", compact, err)
	}
	for _, item := range compact.List {
		if item.RequestID != "r" {
			continue
		}
		if item.ID <= 0 || item.Detail["attempt_count"] != float64(3) || item.Detail["total_attempts"] != float64(3) || item.Detail["total_retries"] != float64(2) || item.Detail["attempt_refs"] != nil || len(item.Attempts) != 0 || item.Settlement != "" {
			t.Fatalf("compact projection: %+v", item)
		}
		problems, _ := item.Detail["errors"].([]any)
		if len(problems) != 2 || item.Title != "Request succeeded" || item.Fingerprint != "fp-1" || item.AccountNameSnapshot != "acct-3" || item.Detail["group_name"] != "group-main" || item.Detail["outcome_kind"] != "context_exceeded" || item.Detail["reason"] != "HTTP 400: Too many tokens" || item.Message != "Too many tokens" || item.UpstreamStatus != nil || item.ErrorCode != "" {
			t.Fatalf("compact retry diagnostics: %+v", item)
		}
		full, err := service.ListRequests(ctx, appmonitor.RequestListFilter{ID: item.ID, Limit: 1})
		if err != nil || len(full.List) != 1 || full.HasMore || len(full.List[0].Attempts) != 3 {
			t.Fatalf("timeline lookup: %+v %v", full, err)
		}
	}
	e := page("r")
	a := e.Attempts
	if e.Settlement != "pending_reconciliation" || len(a) != 3 || a[0].HTTPStatus != 429 || a[1].FailureClass != "context_exceeded" || a[2].RouteID != "backup" || a[2].Timing.FirstTokenMs != 7 || a[2].Protocol != "responses" || len(a[2].Usage) != 1 || a[2].Usage[0]["output"] != "42" {
		t.Fatalf("timeline: %+v", e)
	}
	raw, _ := json.Marshal(a)
	if strings.Contains(string(raw), "secret") {
		t.Fatal("journal private fields leaked")
	}
	exec(`UPDATE routing_execution_requests SET state='settled'`)
	if page("r").Settlement != "settled" {
		t.Fatal("settlement was frozen at enqueue time")
	}
	if n, err := service.ClearRequestEvents(ctx, nil); err != nil || n != 2 {
		t.Fatalf("clear=%d %v", n, err)
	}
	// Verify compact fallback for rows written before total_attempts/total_retries were projected.
	now := time.Now().UTC()
	if _, err := db.MonitorRequestEvent.Create().
		SetType(rm.TypeFailed).SetSeverity("warning").SetSource(rm.SourceHTTP).
		SetHash("legacy-hash").SetTitle("Request failed").SetMessage("legacy failure").
		SetRequestID("legacy-req").SetCreatedAt(now).SetExpiresAt(now.Add(time.Hour)).
		SetDetail(map[string]any{"attempt_count": 2, "retry_count": 1, "stage": "execution"}).
		Save(ctx); err != nil {
		t.Fatal(err)
	}
	legacyCompact, err := service.ListRequests(ctx, appmonitor.RequestListFilter{Compact: true, RequestID: "legacy-req", Limit: 10})
	if err != nil || len(legacyCompact.List) != 1 {
		t.Fatalf("legacy compact list: %+v %v", legacyCompact, err)
	}
	if got := legacyCompact.List[0]; got.Detail["total_attempts"] != float64(2) || got.Detail["total_retries"] != float64(1) || got.Title != "Request failed" || got.Message != "legacy failure" {
		t.Fatalf("legacy compact fallback: %+v", got)
	}
	var rows entsql.Rows
	if err := db.Driver().Query(ctx, `SELECT COUNT(*) FROM routing_execution_requests r JOIN routing_execution_attempts a ON a.request_id=r.request_id WHERE r.state='settled'`, []any{}, &rows); err != nil {
		t.Fatal(err)
	}
	defer func() { _ = rows.Close() }()
	var n int
	if !rows.Next() || rows.Scan(&n) != nil || n != 4 {
		t.Fatal("monitor cleanup modified execution ledger")
	}
}
