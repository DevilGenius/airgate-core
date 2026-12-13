package server

import (
	"context"
	"net/http/httptest"
	"testing"
	"time"

	appmonitor "github.com/DevilGenius/airgate-core/internal/app/monitor"
	"github.com/DevilGenius/airgate-core/internal/attempt"
	rm "github.com/DevilGenius/airgate-core/internal/requestmonitoring"
	"github.com/DevilGenius/airgate-core/internal/server/middleware"
	"github.com/DevilGenius/airgate-sdk/execution"
	"github.com/gin-gonic/gin"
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
	if denied.Type != rm.TypeRejected || denied.Detail["stage"] != "authentication" || *denied.HTTPStatus != 401 || denied.Endpoint != "/v1/responses" || denied.RequestID == "spoof" || denied.RequestID == "" || denied.RequestID != w.Header().Get("X-Request-ID") || denied.RequestID != middleware.RequestIDFromGinContext(c) {
		t.Fatalf("auth: %+v", denied)
	}
	_, finish := s.beginHostGeneration(ctx, "broker-client")
	finish(403)
	if e := next(); e.Source != rm.SourceHost || e.PluginID != "broker-client" || e.Type != rm.TypeRejected || e.Detail["attempt_count"] != 0 {
		t.Fatalf("host %+v", e)
	}
	o := s.observeNative(rm.SourceHTTP, "POST", "/v1/responses")
	o.stage = "execution"
	o.report.Started = true
	o.report.Attempts = []attempt.Observation{
		{Record: attempt.AttemptRecord{AttemptID: "a", AccountID: "1"}, FailureClass: execution.RateLimited, HTTPStatus: 429},
		{Record: attempt.AttemptRecord{AttemptID: "b", AccountID: "2"}, FailureClass: execution.ContextExceeded, HTTPStatus: 400},
		{Record: attempt.AttemptRecord{AttemptID: "c", AccountID: "3", ExecutionModel: "selected"}, Completed: true, Committed: true},
	}
	o.finish(ctx, 0)
	if e := next(); e.Type != rm.TypeSucceeded || e.Detail["attempt_count"] != 3 || e.Detail["completed_count"] != 1 || e.Detail["retry_count"] != 2 || e.ErrorCode != "" || e.UpstreamStatus != nil || *e.AccountID != 3 {
		t.Fatalf("retry projection %+v", e)
	}
	closed, closeClient := context.WithCancel(ctx)
	closeClient()
	o = s.observeNative(rm.SourceHTTP, "POST", "/v1/responses")
	o.stage = "execution"
	o.outputWritten = true
	o.finish(closed, 502)
	if e := next(); e.Type != rm.TypeCanceled || *e.HTTPStatus != 499 || e.Detail["output_written"] != true {
		t.Fatalf("client cancellation: %+v", e)
	}
	if s.monitor.RuntimeStats().QueuedTotal != 4 {
		t.Fatal("expected exactly one row per ingress")
	}
}
