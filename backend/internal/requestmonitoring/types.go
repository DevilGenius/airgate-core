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

type EventInput struct {
	Type, Severity, Source                                   string
	Title, Message                                           string
	RequestID, Fingerprint                                   string
	APIKeyID                                                 *int
	APIKeyNameSnapshot                                       string
	UserID                                                   *int
	UserEmailSnapshot                                        string
	GroupID, AccountID                                       *int
	AccountNameSnapshot                                      string
	Platform, PluginID, Method, Endpoint, RequestPath, Model string
	HTTPStatus, UpstreamStatus                               *int
	ErrorCode                                                string
	DurationMS                                               int64
	HashMaterial                                             string
	ObservedAt                                               time.Time
	Detail                                                   map[string]interface{}
	Attempts                                                 []AttemptRef
	// Filter keys for non-terminal attempts; the last values have indexed columns.
	PriorAccounts []int
	PriorStatuses []int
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
