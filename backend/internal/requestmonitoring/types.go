// Package requestmonitoring defines terminal observations, never execution policy.
package requestmonitoring

import (
	"context"
	"net/http"
	"time"
)

const (
	TypeSucceeded   = "succeeded"
	TypeFailed      = "failed"
	TypeRejected    = "rejected"
	TypeCanceled    = "canceled"
	SeverityInfo    = "info"
	SeverityWarning = "warning"
	SourceHTTP      = "http"
	SourceHost      = "host"
)

// AttemptRef contains only observations not recoverable from the execution
// journal. The order is dispatch order, independent of database timestamps.
type AttemptRef struct {
	ID         string `json:"attempt_id"`
	Kind       string `json:"kind"`
	DurationMS int64  `json:"duration_ms"`
	Committed  bool   `json:"committed"`
	Completed  bool   `json:"completed"`
}

// Dispatch retains only the keys required for ordered timeline and filtering.
// Never retain AttemptRecord, request body, credential or plugin result here.
type Dispatch struct {
	AttemptRef
	AccountID   string
	AccountName string
	HTTPStatus  int
	DisabledAt  time.Time
	Status      string
}

// Report keeps the common single dispatch inline. Heap storage for history is
// needed only when another Execute actually starts. Only the last model and
// timing are projected; the authoritative history stays in the journal.
type Report struct {
	Started, Provisional, NeedsReconciliation, NoUpstream  bool
	Blocked                                                int
	Prior                                                  []Dispatch
	Errors                                                 []AttemptError `json:"-"`
	Last                                                   Dispatch
	Platform, EffectiveModel, ExecutionModel, FailureClass string
	FirstEventMS                                           int64
}

func (r *Report) Count() int {
	if r.Last.ID == "" {
		return 0
	}
	return len(r.Prior) + 1
}

// RetriedOrRepaired counts actual dispatches, not blocked account selections.
func (r *Report) RetriedOrRepaired() bool {
	return r.Count() > 1 || r.Last.Kind == "retry" || r.Last.Kind == "repair"
}

func (r *Report) Append(d Dispatch) {
	if r.Last.ID != "" {
		r.Prior = append(r.Prior, r.Last)
	}
	r.Last = d
}

// EventInput is transferred by value. Zero IDs and statuses mean absent.
// The producer relinquishes all writes to history and detail on submission.
type EventInput struct {
	StartedAt                                                time.Time
	Stage, Protocol, Operation                               string
	BundleID                                                 int64
	Stream, OutputWritten, PendingReconciliation             bool
	WireStatus                                               int
	Report                                                   Report
	Type, Severity, Source                                   string
	Title, Message                                           string
	RequestID, Fingerprint                                   string
	APIKeyID                                                 int
	APIKeyNameSnapshot                                       string
	UserID                                                   int
	UserEmailSnapshot                                        string
	GroupID, AccountID                                       int
	GroupNameSnapshot                                        string
	AccountNameSnapshot                                      string
	Platform, PluginID, Method, Endpoint, RequestPath, Model string
	HTTPStatus, UpstreamStatus                               int
	ErrorCode                                                string
	DurationMS                                               int64
	HashMaterial                                             string
	ObservedAt                                               time.Time
	Detail                                                   map[string]interface{}
	TraceDropped                                             string
}

type Recorder interface {
	RecordRequest(context.Context, EventInput)
	RequestTraceEnabled() bool
	RecordRequestTrace(context.Context, EventInput, TraceInput) bool
}

// TraceInput contains the immutable ingress body, never an upstream credential,
// provider error message, or continuation. Redaction runs on the trace worker.
type TraceInput struct {
	ObservedAt                                                   time.Time
	RequestID, Method, Path, Platform, PluginID, Model, Protocol string
	Stream                                                       bool
	RequestHeaders                                               http.Header
	RequestBody                                                  []byte
	RequestBodyOriginalSize                                      int64
	RequestBodyIncomplete                                        bool
	Attempts                                                     []AttemptRef
	Final                                                        TraceFinalError
}

type TraceFinalError struct {
	Stage                         string
	HTTPStatus                    int
	ErrorType, ErrorCode, Message string
}
