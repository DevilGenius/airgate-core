package server

import (
	"context"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	appmonitor "github.com/DevilGenius/airgate-core/internal/app/monitor"
	rm "github.com/DevilGenius/airgate-core/internal/requestmonitoring"
	"github.com/DevilGenius/airgate-core/internal/server/middleware"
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
func TestOversizedMonitorLabelsDoNotRetainIngress(t *testing.T) {
	value := strings.Repeat("测", 4096)
	if got := boundedLabel(value, 128); got != strings.Repeat("测", 128) {
		t.Fatalf("bad label length: %d", len(got))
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
