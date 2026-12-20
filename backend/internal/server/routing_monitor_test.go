package server

import (
	"context"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/gin-gonic/gin"

	appmonitor "github.com/DevilGenius/airgate-core/internal/app/monitor"
	"github.com/DevilGenius/airgate-core/internal/monitoring"
	rm "github.com/DevilGenius/airgate-core/internal/requestmonitoring"
	"github.com/DevilGenius/airgate-core/internal/server/middleware"
)

type observationRepo struct {
	appmonitor.Repository
	rows chan appmonitor.QueuedRequestEvent
}

func (r *observationRepo) InsertRequestBatch(_ context.Context, batch []appmonitor.QueuedRequestEvent) error {
	for _, e := range batch {
		r.rows <- e
	}
	return nil
}
func TestOversizedMonitorLabelsDoNotRetainIngress(t *testing.T) {
	value := strings.Repeat("测", 4096)
	if got := boundedLabel(value, 128); got != strings.Repeat("测", 128) {
		t.Fatalf("bad label length: %d", len(got))
	}
}

type successObserver struct {
	traces     int
	events     []rm.EventInput
	recoveries []monitoring.RecoverySuccess
}

func (s *successObserver) RecordRecoverySuccess(_ context.Context, r monitoring.RecoverySuccess) {
	s.recoveries = append(s.recoveries, r)
}

func (s *successObserver) RecordRequest(_ context.Context, e rm.EventInput) {
	s.events = append(s.events, e)
}

func (*successObserver) RequestTraceEnabled() bool { return true }
func (s *successObserver) RecordRequestTrace(context.Context, rm.EventInput, rm.TraceInput) bool {
	s.traces++
	return true
}

func TestNativeCapacityFailureIsNotClientRejection(t *testing.T) {
	for _, unavailable := range []bool{true, false} {
		o := (&Server{}).observeNative(rm.SourceHTTP, "POST", "/v1/responses")
		o.recorder = &successObserver{}
		want := rm.TypeRejected
		if unavailable {
			o.event.Report.NoUpstream = true
			o.capacityFailure("no available account")
			want = rm.TypeFailed
		}
		o.finish(t.Context(), 429)
		if o.event.Type != want || o.event.HTTPStatus != 429 {
			t.Fatal(o.event.Type, o.event.HTTPStatus)
		}
	}
}

func TestNativePendingFirstPassSuccessIsVisible(t *testing.T) {
	var recorder successObserver
	o := (&Server{}).observeNative(rm.SourceHTTP, "POST", "/v1/responses")
	o.recorder = &recorder
	o.event.PendingReconciliation = true
	o.event.Report.Append(rm.Dispatch{AttemptRef: rm.AttemptRef{ID: "first", Kind: "initial", Completed: true}})
	o.finish(t.Context(), 0)
	if recorder.traces != 0 || len(recorder.events) != 1 || !recorder.events[0].PendingReconciliation || recorder.events[0].Severity != rm.SeverityWarning {
		t.Fatalf("pending success was lost: %+v", recorder)
	}
}

func TestNativeSuccessMonitoring(t *testing.T) {
	for _, tc := range []struct {
		source, kind          string
		status, blocked, want int
	}{
		{rm.SourceHTTP, "initial", 0, 0, 0},
		{rm.SourceHost, "initial", 200, 2, 0},
		{rm.SourceHTTP, "retry", 0, 0, 1},
		{rm.SourceHost, "repair", 201, 0, 1},
	} {
		t.Run(tc.source+"/"+tc.kind, func(t *testing.T) {
			var recorder successObserver
			o := (&Server{}).observeNative(tc.source, "POST", "/v1/responses")
			o.recorder = &recorder
			r := &o.event.Report
			r.Platform, r.ExecutionModel, r.Blocked = "openai", "wire", tc.blocked
			if tc.kind != "initial" {
				r.Append(rm.Dispatch{AttemptRef: rm.AttemptRef{ID: "first", Kind: "initial"}})
			}
			r.Append(rm.Dispatch{AttemptRef: rm.AttemptRef{ID: "last", Kind: tc.kind, Completed: true}})
			o.finish(t.Context(), tc.status)
			if len(recorder.recoveries) != 1 || recorder.recoveries[0].Platform != "openai" || recorder.recoveries[0].Model != "wire" {
				t.Fatalf("recovery: %+v", recorder.recoveries)
			}
			if recorder.traces != 0 || len(recorder.events) != tc.want {
				t.Fatalf("traces: %d events: %+v", recorder.traces, recorder.events)
			}
			if tc.want != 0 {
				e := recorder.events[0]
				if e.Type != rm.TypeSucceeded || e.HTTPStatus != max(200, tc.status) || e.Report.Count() != 2 || e.Report.Last.Kind != tc.kind {
					t.Fatalf("missing successful attempt history: %+v", e)
				}
			}
		})
	}
}

func TestNativeObservationAcrossIngressRetryAndCancellation(t *testing.T) {
	repo := &observationRepo{rows: make(chan appmonitor.QueuedRequestEvent, 10)}
	s := Server{monitor: appmonitor.NewService(repo, appmonitor.WithFlushBatchSize(1))}
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	go s.monitor.StartAggregatorLoop(ctx)
	next := func() appmonitor.RequestEvent {
		t.Helper()
		select {
		case e := <-repo.rows:
			return e.RequestEvent
		case <-time.After(2 * time.Second):
			t.Fatal("no terminal observation")
			return appmonitor.RequestEvent{}
		}
	}
	w := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(w)
	c.Request = httptest.NewRequest("POST", "/v1/responses?token=private", nil)
	c.Request.Header.Set("X-Request-ID", "spoof")
	s.serveNative(c, middleware.APIKeyAuth(nil))
	denied := next()
	if denied.Type != rm.TypeRejected || denied.Detail["stage"] != "authentication" || *denied.HTTPStatus != 401 || denied.ErrorCode != "missing_api_key" || denied.Message != "缺少 API Key" || denied.Detail["reason"] != "缺少 API Key" || denied.Endpoint != "/v1/responses" || denied.RequestID == "spoof" || denied.RequestID == "" || denied.RequestID != w.Header().Get("X-Request-ID") || denied.RequestID != middleware.RequestIDFromGinContext(c) {
		t.Fatalf("auth: %+v", denied)
	}
	_, finish := s.beginHostGeneration(ctx, "broker-client")
	finish(403)
	if e := next(); e.Source != rm.SourceHost || e.PluginID != "broker-client" || e.Type != rm.TypeRejected || e.Detail["attempt_count"] != 0 {
		t.Fatalf("host %+v", e)
	}
	o := s.observeNative(rm.SourceHTTP, "POST", "/v1/responses")
	o.event.Stage = "execution"
	o.event.Report.Started = true
	o.event.Report.ExecutionModel = "selected"
	o.event.Report.Append(rm.Dispatch{AccountID: "1", HTTPStatus: 429, AttemptRef: rm.AttemptRef{ID: "a", Kind: "initial"}})
	o.event.Report.Append(rm.Dispatch{AccountID: "2", HTTPStatus: 400, AttemptRef: rm.AttemptRef{ID: "b", Kind: "retry"}})
	o.event.Report.Append(rm.Dispatch{AccountID: "3", AttemptRef: rm.AttemptRef{ID: "c", Kind: "retry", Completed: true, Committed: true}})
	o.finish(ctx, 0)
	if e := next(); e.Type != rm.TypeSucceeded || e.Detail["attempt_count"] != 3 || e.Detail["completed_count"] != 1 || e.Detail["retry_count"] != 2 || e.ErrorCode != "" || e.UpstreamStatus != nil || *e.AccountID != 3 {
		t.Fatalf("retry projection %+v", e)
	}
	closed, closeClient := context.WithCancel(ctx)
	closeClient()
	o = s.observeNative(rm.SourceHTTP, "POST", "/v1/responses")
	o.event.Stage = "execution"
	o.event.OutputWritten = true
	o.finish(closed, 502)
	if e := next(); e.Type != rm.TypeCanceled || *e.HTTPStatus != 499 || e.Message != "Client disconnected before the request completed" || e.Detail["output_written"] != true {
		t.Fatalf("client cancellation: %+v", e)
	}
	if s.monitor.RuntimeStats().QueuedTotal != 4 {
		t.Fatal("expected exactly one row per ingress")
	}
}
