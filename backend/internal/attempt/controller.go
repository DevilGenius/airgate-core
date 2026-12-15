// Package attempt owns admission and accounting for individual upstream attempts.
package attempt

import (
	"context"
	"errors"
	"net/http"
	"sync"
	"time"

	"github.com/DevilGenius/airgate-sdk/execution"
	"github.com/DevilGenius/airgate-sdk/protocol"
)

// Permit is account/operation scoped, not root-request concurrency. Finish
// releases concurrency exactly once. RPM can only be refunded for NotSent.
type Permit interface {
	Finish(execution.Evidence)
}

type Admission interface {
	// The returned context is canceled if the distributed execution lease is lost.
	Acquire(context.Context, execution.Request) (context.Context, Permit, error)
}

type Controller struct {
	Admission Admission
}

// Control comes from Core's root request budget and cached adapter capabilities,
// never from a provider result or client-supplied request body.
type Control struct {
	checkpoint                 func(execution.Snapshot) error
	dispatched                 *bool
	RemainingRepairs           int
	AllowCommittedContinuation bool
}

type OutputSink interface {
	Emit(context.Context, protocol.Output) error
	Committed() bool
}

// Execute never retries. The caller must record this attempt's usage and decide
// on another attempt after this function releases the permit, including repair.
func (c *Controller) Execute(ctx context.Context, provider execution.Executor, req execution.Request, sink OutputSink, control Control) (result execution.Result, err error) {
	result = execution.Result{Status: execution.Failed, Evidence: execution.NotSent, Failure: &execution.Failure{Class: execution.InvalidRequest}}
	if c.Admission == nil || provider == nil || sink == nil {
		return result, errors.New("attempt dependencies missing")
	}
	if req.RequestID == "" || req.AttemptID == "" || req.AdapterVersion == "" || req.Account.ID == "" || req.Account.Platform == "" || req.Model == "" || req.Deadline.IsZero() {
		return result, errors.New("attempt requires resolved identity, protocol, operation, transport and deadline")
	}
	if err := req.Validate(); err != nil {
		return result, err
	}
	if err := req.Input.Validate(); err != nil {
		return result, err
	}
	mode, err := req.Input.Mode()
	if err != nil {
		return result, err
	}
	ctx, cancel := context.WithDeadline(ctx, req.Deadline)
	defer cancel()
	if err := ctx.Err(); err != nil {
		return result, err
	}
	if next := req.Continuation; next != nil {
		if control.RemainingRepairs <= 0 {
			return result, errors.New("repair budget exhausted")
		}
		if next.RequestID != req.RequestID || next.AdapterVersion != req.AdapterVersion || next.AccountID != req.Account.ID || next.Model != req.Model || next.Interface != req.Interface || next.Mode != mode || !next.ExpiresAt.After(time.Now()) {
			return result, errors.New("repair continuation identity mismatch or expired")
		}
	}
	if sink.Committed() && (req.Continuation == nil || !control.AllowCommittedContinuation) {
		return result, errors.New("attempt forbidden after response commitment")
	}
	leaseCtx, permit, err := c.Admission.Acquire(ctx, req)
	if err != nil {
		return result, err
	}
	if permit == nil {
		return result, errors.New("admission returned no permit")
	}
	// Transport failure or panic is not proof that an upstream was never sent.
	evidence := execution.PossiblyExecuted
	defer func() { permit.Finish(evidence) }()
	if leaseCtx == nil {
		evidence = execution.NotSent
		return result, errors.New("admission returned no lease context")
	}
	ctx = leaseCtx
	if err := ctx.Err(); err != nil {
		evidence = execution.NotSent
		return result, err
	}
	guard := &outputGuard{ctx: ctx, sink: sink, mode: mode, checkpoint: control.checkpoint}
	defer guard.close()
	if control.dispatched != nil {
		*control.dispatched = true
	}
	result, err = provider.Execute(ctx, req, guard)
	guard.close()
	if err == nil {
		err = context.Cause(ctx)
	}
	if err == nil {
		err = guard.failure
	}
	if conflict := guard.latest.ValidateResult(result); conflict != nil {
		return guard.latest.Interrupted(), errors.Join(err, conflict)
	}
	if err == nil && guard.emitted && (result.Evidence == execution.NotSent || result.Evidence == execution.Rejected) {
		err = errors.New("provider output contradicts execution evidence")
	}
	if err == nil {
		err = result.Validate()
	}
	if err != nil {
		// Only a completion checkpoint proves completion despite a delivery error.
		if guard.latest.Completed {
			return guard.latest.Interrupted(), err
		}
		return result.Snapshot(false).Interrupted(), err
	}
	evidence = result.Evidence
	return result, nil
}

// One representation per attempt; late writes and ignored emission errors must
// not escape into the next attempt or accidentally refund RPM.
type outputGuard struct {
	mu         sync.Mutex
	ctx        context.Context
	sink       OutputSink
	mode       protocol.Mode
	closed     bool
	emitted    bool
	checkpoint func(execution.Snapshot) error
	latest     execution.Snapshot
	failure    error
}

func (g *outputGuard) Checkpoint(_ context.Context, snapshot execution.Snapshot) error {
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.closed {
		return errors.New("attempt output closed")
	}
	if g.failure != nil {
		return g.failure
	}
	if g.failure = g.latest.ValidateNext(snapshot); g.failure != nil {
		return g.failure
	}
	g.latest = snapshot.Clone()
	if g.checkpoint != nil {
		g.failure = g.checkpoint(snapshot)
	}
	return g.failure
}

func (g *outputGuard) close() { g.mu.Lock(); g.closed = true; g.mu.Unlock() }
func (g *outputGuard) Emit(_ context.Context, output protocol.Output) error {
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.closed {
		return errors.New("attempt output closed")
	}
	if g.failure != nil {
		return g.failure
	}
	if err := g.ctx.Err(); err != nil {
		g.failure = err
		return err
	}
	mode, err := output.Mode()
	if err == nil && mode != g.mode {
		err = errors.New("attempt cannot change output representation")
	}
	if err == nil {
		err = output.Validate()
	}
	if err == nil {
		g.emitted = true
		err = g.sink.Emit(g.ctx, output)
	}
	g.failure = err
	return err
}

// Service failures can be retried before delivery without claiming the first
// upstream did no work. Plugins classify overload events (including in-band
// server_is_overloaded) as a model-family transient, even without HTTP status.
// A transport error, synthetic gateway status or diagnostic text is not enough.
func retryableServiceFailure(result execution.Result) bool {
	f := result.Failure
	if result.Status != execution.Failed || result.Evidence != execution.PossiblyExecuted ||
		result.Usage != nil || result.Timing.FirstTokenMs != 0 || f == nil || f.Class != execution.Transient {
		return false
	}
	switch f.HTTPStatus {
	case http.StatusInternalServerError, http.StatusBadGateway, http.StatusServiceUnavailable, http.StatusGatewayTimeout:
		return true
	default:
		return f.Scope == execution.ScopeModelFamily
	}
}

// CanReplay only considers validated terminal results. The runner also checks
// persistence, cancellation, continuation state and both routing budgets.
func CanReplay(result execution.Result, committed bool) bool {
	if committed || result.Status != execution.Failed || result.Failure == nil {
		return false
	}
	if result.Evidence != execution.NotSent && result.Evidence != execution.Rejected {
		return retryableServiceFailure(result)
	}
	switch result.Failure.Class {
	case execution.Authentication, execution.AccountDisabled, execution.RefreshRequired, execution.ModelAccessDenied, execution.RateLimited, execution.QuotaExhausted, execution.Transient, execution.Unsupported, execution.ContextExceeded:
		return true
	default:
		return false
	}
}
