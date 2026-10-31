// Package attempt owns resource admission for the new single-attempt contract.
package attempt

import (
	"context"
	"errors"
	"fmt"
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
	RemainingRepairs           int
	AllowCommittedContinuation bool
}

type OutputSink interface {
	execution.Sink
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
	if err := req.Interface.Validate(); err != nil {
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
	guard := &outputGuard{ctx: ctx, sink: sink, mode: mode}
	defer guard.close()
	result, err = provider.Execute(ctx, req, guard)
	guard.close()
	if err == nil {
		err = context.Cause(ctx)
	}
	if err == nil {
		err = guard.failure
	}
	if err == nil && guard.emitted && (result.Evidence == execution.NotSent || result.Evidence == execution.Rejected) {
		err = errors.New("provider output contradicts execution evidence")
	}
	if err != nil {
		result.Evidence = execution.PossiblyExecuted
		return result, err
	}
	if err = validateResult(result); err != nil {
		result.Evidence = execution.PossiblyExecuted
		return result, err
	}
	evidence = result.Evidence
	return result, nil
}

// One representation per attempt; late writes and ignored emission errors must
// not escape into the next attempt or accidentally refund RPM.
type outputGuard struct {
	mu      sync.Mutex
	ctx     context.Context
	sink    OutputSink
	mode    protocol.Mode
	closed  bool
	emitted bool
	failure error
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

func validateResult(result execution.Result) error {
	if result.Failure != nil {
		if result.Failure.RetryAfter < 0 {
			return errors.New("negative retry delay")
		}
		switch result.Failure.Class {
		case execution.InvalidRequest, execution.Authentication, execution.RateLimited, execution.Transient, execution.Unsupported, execution.ContextExceeded:
		default:
			return errors.New("unknown failure class")
		}
	}
	switch result.Evidence {
	case execution.NotSent, execution.Rejected, execution.PossiblyExecuted, execution.Executed:
	default:
		return errors.New("provider omitted execution evidence")
	}
	switch result.Status {
	case execution.Completed:
		if result.Evidence != execution.Executed || result.Failure != nil || result.Continuation != nil {
			return errors.New("invalid completed result")
		}
	case execution.Failed:
		if result.Failure == nil || result.Continuation != nil {
			return errors.New("invalid failed result")
		}
	case execution.RepairRequired:
		if result.Continuation == nil {
			return errors.New("repair requires continuation")
		}
	default:
		return fmt.Errorf("unknown attempt status %q", result.Status)
	}
	return nil
}

// CanReplay is deliberately conservative: response commitment and uncertain
// execution forbid ordinary retry, even for a transient provider failure.
func CanReplay(result execution.Result, committed bool) bool {
	if committed || result.Status != execution.Failed || result.Failure == nil {
		return false
	}
	if result.Evidence != execution.NotSent && result.Evidence != execution.Rejected {
		return false
	}
	switch result.Failure.Class {
	case execution.Authentication, execution.RateLimited, execution.Transient, execution.Unsupported, execution.ContextExceeded:
		return true
	default:
		return false
	}
}
