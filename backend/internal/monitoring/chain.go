package monitoring

import (
	"context"
	"time"
)

// DispatchFeedback is scoped to one synchronous scheduler observation. Only
// a successful state transition can report a disabled account to the chain.
type DispatchFeedback struct{ DisabledAt time.Time }
type dispatchKey struct{}

func WithDispatch(ctx context.Context, feedback *DispatchFeedback) context.Context {
	return context.WithValue(ctx, dispatchKey{}, feedback)
}
func Dispatch(ctx context.Context) *DispatchFeedback {
	if ctx == nil {
		return nil
	}
	f, _ := ctx.Value(dispatchKey{}).(*DispatchFeedback)
	return f
}

// ChainEvent is a historical fact, not an independently mutable alert. A
// missing ordinal denotes a request-wide fact, including pre-dispatch failures.
type ChainEvent struct {
	Kind      string    `json:"kind"`
	At        time.Time `json:"at"`
	Attempt   int       `json:"attempt,omitempty"`
	AccountID string    `json:"account_id,omitempty"`
}

const (
	AccountDisabled       = "account_disabled"
	NoUpstream            = "no_available_upstream"
	PendingReconciliation = "pending_reconciliation"
	TraceWritten          = "trace_written"
)
