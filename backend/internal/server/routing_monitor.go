package server

import (
	"context"
	"crypto/rand"
	"errors"
	"log/slog"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/gin-gonic/gin"

	"github.com/DevilGenius/airgate-core/internal/auth"
	"github.com/DevilGenius/airgate-core/internal/monitoring"
	rm "github.com/DevilGenius/airgate-core/internal/requestmonitoring"
	"github.com/DevilGenius/airgate-core/internal/server/middleware"
	sdk "github.com/DevilGenius/airgate-sdk/sdkgo"
)

// One owner per ingress. The worker receives only a value snapshot, never the
// observation itself, a Gin context, or a reference to the incoming request.
type nativeObservation struct {
	event    rm.EventInput
	started  time.Time
	body     []byte
	recorder rm.Recorder
}

func (s *Server) observeNative(source, method, path string) nativeObservation {
	o := nativeObservation{started: time.Now(), event: rm.EventInput{RequestID: rand.Text(), Source: source, Method: method, Endpoint: path, Stage: "authentication"}}
	if s.monitor != nil {
		o.recorder = s.monitor
	}
	return o
}

func (o *nativeObservation) principal(info *auth.APIKeyInfo) {
	o.event.APIKeyID, o.event.UserID, o.event.GroupID = info.KeyID, info.UserID, info.GroupID
	o.event.APIKeyNameSnapshot, o.event.UserEmailSnapshot, o.event.GroupNameSnapshot = info.KeyName, info.UserEmail, info.GroupName
}

// A denied model can be as large as the ingress body. Never retain that
// backing string on the normal queue while waiting for asynchronous truncation.
func boundedLabel(s string, limit int) string {
	if len(s) <= limit*4 {
		return s
	}
	for i := range s {
		if limit == 0 {
			return strings.Clone(s[:i])
		}
		limit--
	}
	return s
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
	e := &o.event
	// Keep retried, repaired or unsettled successes without retaining a raw trace.
	switch {
	case status == 0 || status >= 200 && status < 300:
		if recovery, ok := o.recorder.(monitoring.RecoveryRecorder); ok && e.Report.Last.Completed {
			recovery.RecordRecoverySuccess(ctx, monitoring.RecoverySuccess{
				Type: monitoring.TypeSchedulerError, SubjectType: monitoring.SubjectScheduler,
				GroupID: e.GroupID, Platform: e.Report.Platform, PluginID: e.PluginID, Model: e.Report.ExecutionModel,
			})
		}
		if !e.PendingReconciliation && !e.Report.RetriedOrRepaired() {
			return
		}
		if status == 0 {
			status = http.StatusOK
		}
		e.Type, e.Severity = rm.TypeSucceeded, rm.SeverityInfo
		if e.PendingReconciliation {
			e.Severity = rm.SeverityWarning
		}
	case status == 499 || errors.Is(ctx.Err(), context.Canceled):
		status, e.Type, e.Severity, e.ErrorCode = 499, rm.TypeCanceled, rm.SeverityInfo, "client_canceled"
		if e.Message == "" {
			e.Message = "Client disconnected before the request completed"
		}
	case e.Report.Count() == 0 && status < 500:
		e.Type, e.Severity = rm.TypeRejected, rm.SeverityWarning
	default:
		e.Type, e.Severity, e.ErrorCode = rm.TypeFailed, rm.SeverityWarning, e.Report.FailureClass
	}
	e.ObservedAt = time.Now()
	e.DurationMS = e.ObservedAt.Sub(o.started).Milliseconds()
	e.Model = boundedLabel(e.Model, 128)
	e.Method = boundedLabel(e.Method, 64)
	e.Platform = e.Report.Platform
	e.HTTPStatus = status
	// No map construction, sanitization, hashing, logging or I/O in the normal
	// path. The service accepts terminal observations even after cancellation.
	if e.Type != rm.TypeSucceeded && o.recorder.RequestTraceEnabled() {
		o.recorder.RecordRequestTrace(context.Background(), *e, rm.TraceInput{
			ObservedAt: e.ObservedAt, RequestID: e.RequestID, Method: e.Method, Path: e.Endpoint,
			Model: e.Model, Protocol: e.Protocol, Platform: e.Platform, PluginID: e.PluginID, Stream: e.Stream,
			RequestBody: o.body, Final: rm.TraceFinalError{Stage: e.Stage, HTTPStatus: status, ErrorType: e.Type, ErrorCode: e.ErrorCode},
		})
		return
	}
	o.recorder.RecordRequest(ctx, *e)
}

func (s *Server) serveNative(c *gin.Context, authenticate gin.HandlerFunc) {
	path := c.Request.URL.Path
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
		report := &o.event.Report
		c.Set(middleware.CtxKeyAccessAttempts, report.Count())
		if report.Count() > 0 {
			account, _ := strconv.Atoi(report.Last.AccountID)
			c.Set(middleware.CtxKeyAccessAccountID, account)
			c.Set(middleware.CtxKeyAccessPlatform, report.Platform)
		}
		o.event.WireStatus = c.Writer.Status()
		o.finish(c.Request.Context(), status)
	}()
	authenticate(c)
	if c.IsAborted() {
		status = c.Writer.Status()
		if code := c.GetString(middleware.CtxKeyAuthErrorCode); code != "" {
			o.event.ErrorCode = code
		}
		if msg := c.GetString(middleware.CtxKeyAuthErrorMessage); msg != "" {
			o.event.Message = boundedLabel(msg, 500)
		}
		return
	}
	status = s.handleNativeGeneration(c, &o)
}
