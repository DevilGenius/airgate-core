package server

import (
	"context"
	"crypto/rand"
	"errors"
	"log/slog"
	"net/http"
	"strconv"
	"time"

	"github.com/DevilGenius/airgate-core/internal/attempt"
	"github.com/DevilGenius/airgate-core/internal/auth"
	rm "github.com/DevilGenius/airgate-core/internal/requestmonitoring"
	"github.com/DevilGenius/airgate-core/internal/server/middleware"
	sdk "github.com/DevilGenius/airgate-sdk/sdkgo"
	"github.com/gin-gonic/gin"
)

// One owner per ingress, including failures before a journal exists. A task's
// journal key is stable across dispatches; only the dispatch which started it
// may link its attempts and settlement.
type nativeObservation struct {
	event         rm.EventInput
	started       time.Time
	stage         string
	report        attempt.Report
	stream        bool
	protocol      string
	body          []byte
	outputWritten bool
	recorder      rm.Recorder
}

func (s *Server) observeNative(source, method, path string) *nativeObservation {
	o := &nativeObservation{started: time.Now(), stage: "authentication", event: rm.EventInput{RequestID: rand.Text(), Source: source, Method: method, Endpoint: path, Detail: make(map[string]any)}}
	if s.monitor != nil {
		o.recorder = s.monitor
	}
	return o
}

func positiveID(n int) *int {
	if n <= 0 {
		return nil
	}
	return &n
}

func (o *nativeObservation) principal(info *auth.APIKeyInfo) {
	o.event.APIKeyID, o.event.UserID, o.event.GroupID = positiveID(info.KeyID), positiveID(info.UserID), positiveID(info.GroupID)
	o.event.APIKeyNameSnapshot, o.event.UserEmailSnapshot = info.KeyName, info.UserEmail
}

func (o *nativeObservation) finish(ctx context.Context, status int) {
	if o.recorder == nil {
		return
	}
	defer func() {
		if recover() != nil {
			slog.Error("native_monitor_record_failed", "request_id", o.event.RequestID)
		}
	}()
	e := o.event
	e.ObservedAt = time.Now()
	e.DurationMS = e.ObservedAt.Sub(o.started).Milliseconds()
	e.Detail["stage"], e.Detail["protocol"], e.Detail["stream"] = o.stage, o.protocol, o.stream
	e.Detail["journal_started"], e.Detail["blocked_count"] = o.report.Started, o.report.Blocked
	e.Detail["output_written"] = o.outputWritten
	if n := len(o.report.Attempts); n > 0 {
		e.Attempts = make([]rm.AttemptRef, 0, n)
		if n > 1 {
			e.PriorAccounts = make([]int, 0, n-1)
			e.PriorStatuses = make([]int, 0, n-1)
		}
	}
	for i, a := range o.report.Attempts {
		kind := "initial"
		if a.Repair {
			kind = "repair"
		} else if i > 0 {
			kind = "retry"
		}
		e.Attempts = append(e.Attempts, rm.AttemptRef{ID: a.Record.AttemptID, Kind: kind, DurationMS: a.DurationMS, Committed: a.Committed, Completed: a.Completed})
		id, _ := strconv.Atoi(a.Record.AccountID)
		if i+1 < len(o.report.Attempts) {
			if id > 0 {
				e.PriorAccounts = append(e.PriorAccounts, id)
			}
			if a.HTTPStatus > 0 {
				e.PriorStatuses = append(e.PriorStatuses, a.HTTPStatus)
			}
			continue
		}
		e.AccountID, e.Platform, e.UpstreamStatus = positiveID(id), a.Record.Platform, positiveID(a.HTTPStatus)
		e.Detail["first_event_ms"] = a.Timing.FirstEventMs
		e.Detail["effective_model"], e.Detail["execution_model"] = a.Record.EffectiveModel, a.Record.ExecutionModel
		e.ErrorCode = string(a.FailureClass)
	}
	switch {
	case status == 0 || status >= 200 && status < 300:
		if status == 0 {
			status = 200
		}
		e.Type, e.Severity, e.ErrorCode = rm.TypeSucceeded, rm.SeverityInfo, ""
	case status == 499 || errors.Is(ctx.Err(), context.Canceled):
		status, e.Type, e.Severity, e.ErrorCode = 499, rm.TypeCanceled, rm.SeverityInfo, "client_canceled"
	case len(e.Attempts) == 0 && status < 500:
		e.Type, e.Severity = rm.TypeRejected, rm.SeverityWarning
	default:
		e.Type, e.Severity = rm.TypeFailed, rm.SeverityWarning
	}
	if e.ErrorCode == "" && status >= 400 {
		e.ErrorCode = o.stage + "_" + strconv.Itoa(status)
	}
	e.HTTPStatus = &status
	// A canceled client must not suppress its terminal observation. No I/O is
	// performed here; the trace and normal paths enqueue exactly one terminal row.
	ctx = context.WithoutCancel(ctx)
	if e.Type != rm.TypeSucceeded && o.recorder.RequestTraceEnabled() {
		o.recorder.RecordRequestTrace(ctx, e, rm.TraceInput{
			ObservedAt: e.ObservedAt, RequestID: e.RequestID, Method: e.Method, Path: e.Endpoint,
			Model: e.Model, Protocol: o.protocol, Platform: e.Platform, PluginID: e.PluginID, Stream: o.stream,
			RequestBody: o.body, RequestHeaders: http.Header{"Content-Type": {"application/json"}},
			Final: rm.TraceFinalError{Stage: o.stage, HTTPStatus: status, ErrorType: e.Type, ErrorCode: e.ErrorCode},
		})
		return
	}
	o.recorder.RecordRequest(ctx, e)
}

func (s *Server) serveNative(c *gin.Context, authenticate gin.HandlerFunc) {
	path := c.Request.URL.Path
	// Do not store arbitrary paths supplied by unauthenticated clients.
	if _, ok := standardGenerationPaths[path]; !ok {
		path = ""
	}
	o := s.observeNative(rm.SourceHTTP, c.Request.Method, path)
	// Never use a client-supplied correlation ID as a journal/idempotency key.
	c.Header(sdk.HeaderRequestID, o.event.RequestID)
	c.Set(middleware.CtxKeyRequestID, o.event.RequestID)
	c.Request = c.Request.WithContext(sdk.WithRequestID(c.Request.Context(), o.event.RequestID))
	status := http.StatusInternalServerError
	defer func() {
		if c.Request.Method == http.MethodGet && c.Request.URL.Path == "/v1/models" {
			return
		}
		c.Set(middleware.CtxKeyAccessModel, o.event.Model)
		c.Set(middleware.CtxKeyAccessAttempts, len(o.report.Attempts))
		if n := len(o.report.Attempts); n > 0 {
			last := o.report.Attempts[n-1].Record
			account, _ := strconv.Atoi(last.AccountID)
			c.Set(middleware.CtxKeyAccessAccountID, account)
			c.Set(middleware.CtxKeyAccessPlatform, last.Platform)
		}
		o.event.Detail["wire_status"] = c.Writer.Status()
		o.finish(c.Request.Context(), status)
	}()
	authenticate(c)
	if c.IsAborted() {
		status = c.Writer.Status()
		return
	}
	status = s.handleNativeGeneration(c, o)
}
