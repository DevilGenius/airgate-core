package monitor

import (
	"context"
	"encoding/json/v2"
	"strings"
	"testing"
	"time"

	rm "github.com/DevilGenius/airgate-core/internal/requestmonitoring"
	"github.com/DevilGenius/airgate-sdk/execution"
)

func terminalFixture() rm.EventInput {
	e := rm.EventInput{Type: rm.TypeSucceeded, Severity: rm.SeverityInfo, Source: rm.SourceHTTP, RequestID: "root", Stage: "execution", Protocol: "responses", Method: "POST", Endpoint: "/v1/responses", Model: "alias", APIKeyID: 11, UserID: 12, GroupID: 13, HTTPStatus: 200, WireStatus: 200, OutputWritten: true, ObservedAt: time.Now()}
	e.Report.Started = true
	e.Report.ExecutionModel = "wire"
	e.Report.Append(rm.Dispatch{AccountID: "3", AttemptRef: rm.AttemptRef{ID: "dispatch", Kind: "initial", Completed: true, Committed: true}})
	return e
}

func TestTerminalSuccessPolicy(t *testing.T) {
	s := NewService(&traceLifecycleRepo{}, WithQueueSize(2), WithRequestTrace(true))
	event := terminalFixture()
	event.Report.Blocked = 2
	s.RecordRequest(t.Context(), event)
	if s.RecordRequestTrace(t.Context(), event, rm.TraceInput{RequestBody: []byte(`{}`)}) || len(s.queue) != 0 || len(s.traceQueue) != 0 || s.RuntimeStats().DroppedTotal != 0 || s.RuntimeStats().QueuedTotal != 0 {
		t.Fatal("first-pass success consumed monitor capacity")
	}
	pending := event
	pending.PendingReconciliation = true
	s.RecordRequest(t.Context(), pending)
	if len(s.queue) != 1 || s.normalizeRequestInput((<-s.queue).Request).Detail["pending_reconciliation"] != true {
		t.Fatal("pending first-pass settlement lost")
	}
	for _, kind := range []string{"retry", "repair"} {
		e := event
		e.Report.Last.Completed = false
		e.Report.Append(rm.Dispatch{AttemptRef: rm.AttemptRef{ID: "final", Kind: kind, Completed: true}})
		if s.RecordRequestTrace(t.Context(), e, rm.TraceInput{RequestBody: []byte(`{}`)}) || len(s.traceQueue) != 0 || s.traceQueuedBytes.Load() != 0 || len(s.queue) != 1 {
			t.Fatalf("%s should produce only one ordinary event", kind)
		}
		row := s.normalizeRequestInput((<-s.queue).Request)
		if row.Type != rm.TypeSucceeded || row.Detail["attempt_count"] != 2 || row.Detail[kind+"_count"] != 1 || row.Detail["trace_dropped"] != nil {
			t.Fatalf("%s: %+v", kind, row)
		}
	}
}

func TestTerminalProducerAllocationBudget(t *testing.T) {
	ctx := t.Context()
	s := NewService(&traceLifecycleRepo{}, WithQueueSize(1), WithRequestTrace(true))
	event := terminalFixture()
	event.Type, event.HTTPStatus = rm.TypeFailed, 502
	const runs = 1000
	if got := testing.AllocsPerRun(runs, func() {
		s.RecordRequest(ctx, event)
		<-s.queue
	}); got != 0 {
		t.Fatalf("ordinary enqueue: %.1f allocs", got)
	}
	s.RecordRequest(ctx, event)
	if got := testing.AllocsPerRun(runs, func() { s.RecordRequest(ctx, event) }); got != 0 {
		t.Fatalf("full queue: %.1f allocs", got)
	}
	if s.droppedEvents.Load() != runs+1 || len(s.queue) != 1 {
		t.Fatal("expected one accepted row and counted overflow")
	}
	<-s.queue
	trace := rm.TraceInput{RequestBody: []byte(`{"input":"fixture"}`)}
	if got := testing.AllocsPerRun(runs, func() {
		if !s.RecordRequestTrace(ctx, event, trace) {
			panic("trace rejected")
		}
		item := <-s.traceQueue
		s.traceQueuedBytes.Add(-item.Bytes)
	}); got != 0 {
		t.Fatalf("trace enqueue: %.1f allocs", got)
	}
}

func TestRequestFailureDiagnosticsAreRedactedAndIndependentOfTrace(t *testing.T) {
	e := terminalFixture()
	e.GroupNameSnapshot = "prod-group"
	e.Report = rm.Report{Started: true}
	e.Type, e.HTTPStatus = rm.TypeFailed, 502
	body := []byte(`{"status":500,"request_id":"req_test","error":{"type":"server_error","code":"broken","param":"model","message":"Retry later: Bearer fixture_secret"},"access_token":"private_token"}`)
	d := rm.Dispatch{AccountID: "3", AccountName: "acct-3", AttemptRef: rm.AttemptRef{ID: "attempt_1", Kind: "initial"}}
	e.Report.AppendFailure(d, execution.Request{Account: execution.Account{Platform: "openai", Type: "oauth"}, Model: "wire"}, execution.Result{}.WithUpstreamError(body))
	s := NewService(nil, WithQueueSize(1))
	s.RecordRequest(t.Context(), e)
	row := s.normalizeRequestInput((<-s.queue).Request)
	problems, _ := row.Detail["errors"].([]rm.AttemptError)
	if len(problems) != 1 || problems[0].Code != "broken" || problems[0].Param != "model" || problems[0].RequestID != "req_test" || problems[0].AttemptID != "attempt_1" || row.UpstreamStatus == nil || *row.UpstreamStatus != 500 {
		t.Fatalf("missing error fields: %+v", row)
	}
	if row.Title != "Request failed" || row.AccountNameSnapshot != "acct-3" || row.Detail["group_name"] != "prod-group" || row.Detail["total_attempts"] != 1 || row.Detail["total_retries"] != 0 || row.Detail["outcome_kind"] != "" && row.Detail["outcome_kind"] != problems[0].Class {
		t.Fatalf("missing table adapter fields: %+v", row)
	}
	reason, _ := row.Detail["reason"].(string)
	if !strings.Contains(reason, "Retry later: Bearer [REDACTED]") {
		t.Fatalf("unexpected detail reason: %q", reason)
	}
	data, err := json.Marshal(row.Detail)
	if err != nil || strings.Contains(string(data), "fixture_secret") || strings.Contains(string(data), "private_token") || row.Message != "Retry later: Bearer [REDACTED]" {
		t.Fatalf("unexpected projection: %s %q %v", data, row.Message, err)
	}
	if !strings.Contains(e.Report.Errors[0].Message, "fixture_secret") {
		t.Fatal("worker mutated original error")
	}
}

func TestMonitorPreservesProviderReasons(t *testing.T) {
	const effort = `gpt-6.2-astra does not support reasoning effort "none"; use low, medium, high, xhigh or max`
	s := NewService(nil, WithQueueSize(1))
	for _, tc := range []struct{ body, want string }{
		{`{"type":"error","error":{"type":"usage_limit_reached","message":"The usage limit has been reached"}}`, "The usage limit has been reached"},
		{`{"type":"response.failed","response":{"error":{"type":"invalid_request_error","message":"gpt-6.2-astra does not support reasoning effort \"none\"; use low, medium, high, xhigh or max"}}}`, effort},
		{`{"error":"invalid_request_error","message":"The usage limit has been reached"}`, "The usage limit has been reached"},
		{`{"error":{"code":"invalid_effort"},"message":"Not supported"}`, "Not supported"},
	} {
		e := rm.EventInput{Type: rm.TypeFailed}
		e.Report.AppendFailure(rm.Dispatch{AttemptRef: rm.AttemptRef{ID: "a"}}, execution.Request{}, execution.HTTPFailure(400, nil).WithUpstreamError([]byte(tc.body)))
		if got := s.normalizeRequestInput(e).Message; got != tc.want {
			t.Fatalf("monitor reason = %q, want %q", got, tc.want)
		}
	}
}

func TestTerminalTailDrainAndBatchOwnership(t *testing.T) {
	repo := &monitorRepoStub{}
	s := NewService(repo, WithQueueSize(8), WithFlushBatchSize(2))
	ctx, cancel := context.WithCancel(t.Context())
	event := terminalFixture()
	event.Type, event.HTTPStatus = rm.TypeFailed, 502
	for i := 1; i <= 7; i++ {
		event.UserID = i
		s.RecordRequest(ctx, event)
	}
	cancel()
	s.runAggregatorLoop(ctx)
	if len(s.queue) != 0 || s.flushedEvents.Load() != 7 || len(repo.insertedRequests) != 4 {
		t.Fatalf("tail drain: %+v", s.RuntimeStats())
	}
	for i, batch := range repo.insertedRequests {
		for j, row := range batch {
			if row.UserID == nil || *row.UserID != 2*i+j+1 || !row.CreatedAt.Equal(event.ObservedAt) || row.Detail["attempt_count"] != 1 {
				t.Fatalf("batch overwritten: %+v", row)
			}
		}
	}
}

func TestTerminalTraceUsesSameSanitizedProjection(t *testing.T) {
	repo := &traceLifecycleRepo{}
	s := NewService(repo, WithRequestTrace(true))
	event := terminalFixture()
	event.Type, event.HTTPStatus = rm.TypeFailed, 502
	event.Report.ExecutionModel = "Bearer fixture_secret"
	event.Detail = map[string]any{"password": "fixture_secret"}
	trace := rm.TraceInput{RequestID: event.RequestID, RequestBody: []byte(`{"password":"fixture_secret"}`)}
	if !s.RecordRequestTrace(t.Context(), event, trace) {
		t.Fatal("trace not accepted")
	}
	item := <-s.traceQueue
	e := s.normalizeRequestInput(item.Event)
	if e.Detail["password"] != "[REDACTED]" || strings.Contains(e.Detail["execution_model"].(string), "fixture_secret") {
		t.Fatal("unsanitized event")
	}
	s.persistRequestTrace(t.Context(), item)
	decoded, err := decodeStoredRequestTrace(repo.stored)
	if err != nil {
		t.Fatal(err)
	}
	var p requestTracePayload
	if err = json.Unmarshal(decoded.Payload, &p); err != nil || strings.Contains(string(decoded.Payload), "fixture_secret") || p.Final.ErrorCode != "execution_502" || len(p.Attempts) != 1 || p.Attempts[0].ID != "dispatch" {
		t.Fatalf("trace projection failed: %v", err)
	}
}

func BenchmarkMonitorTerminalProducer(b *testing.B) {
	s := NewService(nil, WithQueueSize(1))
	e := terminalFixture()
	e.Type, e.HTTPStatus = rm.TypeFailed, 502
	b.ReportAllocs()
	for b.Loop() {
		e.ObservedAt = time.Now()
		s.RecordRequest(b.Context(), e)
		<-s.queue
	}
	if s.droppedEvents.Load() != 0 || s.queuedEvents.Load() != int64(b.N) {
		b.Fatal("lost observation")
	}
}
