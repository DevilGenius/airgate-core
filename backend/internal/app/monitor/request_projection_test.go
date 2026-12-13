package monitor

import (
	"context"
	"encoding/json/v2"
	"strings"
	"testing"
	"time"

	rm "github.com/DevilGenius/airgate-core/internal/requestmonitoring"
)

func terminalFixture() rm.EventInput {
	e := rm.EventInput{Type: rm.TypeSucceeded, Severity: rm.SeverityInfo, Source: rm.SourceHTTP, RequestID: "root", Stage: "execution", Protocol: "responses", Method: "POST", Endpoint: "/v1/responses", Model: "alias", APIKeyID: 11, UserID: 12, GroupID: 13, HTTPStatus: 200, WireStatus: 200, OutputWritten: true, ObservedAt: time.Now()}
	e.Report.Started = true
	e.Report.ExecutionModel = "wire"
	e.Report.Append(rm.Dispatch{AccountID: "3", AttemptRef: rm.AttemptRef{ID: "dispatch", Kind: "initial", Completed: true, Committed: true}})
	return e
}

func TestTerminalProducerAllocationBudget(t *testing.T) {
	ctx := t.Context()
	s := NewService(&traceLifecycleRepo{}, WithQueueSize(1), WithRequestTrace(true))
	event := terminalFixture()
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
	event.Type = rm.TypeFailed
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

func TestTerminalTailDrainAndBatchOwnership(t *testing.T) {
	repo := &monitorRepoStub{}
	s := NewService(repo, WithQueueSize(8), WithFlushBatchSize(2))
	ctx, cancel := context.WithCancel(t.Context())
	event := terminalFixture()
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
