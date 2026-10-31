package attempt

import (
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"time"

	"github.com/DevilGenius/airgate-core/internal/routingbundle"
	"github.com/DevilGenius/airgate-sdk/execution"
	"github.com/DevilGenius/airgate-sdk/protocol"
)

var ErrNoCandidate = errors.New("no execution candidate available")

// Selection is Core-owned. The resolver checks credentials/authorization and
// resolves a concrete interface; no binding or pricing identity reaches plugins.
type Selection struct {
	Executor                   execution.Executor
	Request                    execution.Request
	AllowCommittedContinuation bool
}

type Resolver interface {
	Select(context.Context, routingbundle.Binding, []string) (Selection, error)
}

type AttemptRecord struct {
	RequestID      string
	AttemptID      string
	BundleID       int64
	TargetKey      string
	ChannelKey     string
	RequestedModel string
	MappedModel    string
	EffectiveModel string
	ExecutionModel string
	AccountID      string
	Interface      protocol.Interface
}

// Begin persists the attempt before dispatch. Finish persists usage and either
// exact Core costs or an explicit reconciliation state, idempotently by AttemptID.
// A failed write stops execution: another attempt must not hide unrecorded cost.
type Journal interface {
	Begin(context.Context, AttemptRecord) error
	Finish(context.Context, AttemptRecord, execution.Result, *routingbundle.BaseCost, error) error
}

type Runner struct {
	Runtime    SnapshotSource
	Controller *Controller
	Resolver   Resolver
	Journal    Journal
}

// Production injects the ingress barrier, not the bare runtime, so new
// requests cannot capture an old root between SQL activation and local swap.
type SnapshotSource interface {
	Capture(int64) (*routingbundle.Snapshot, error)
}

type RunRequest struct {
	RequestID      string
	GroupID        int64
	ExpectedBundle int64
	Route          routingbundle.Request
	Deadline       time.Time
	MaxAttempts    int
	MaxRepairs     int
}

// Run owns the retry budget and captures the configuration exactly once. The
// resolver supplies request payloads, allowing a later protocol bridge without
// coupling the execution controller to adapter implementations.
func (r *Runner) Run(ctx context.Context, req RunRequest, sink OutputSink) (execution.Result, error) {
	var result execution.Result
	if r.Runtime == nil || r.Controller == nil || r.Resolver == nil || r.Journal == nil || sink == nil {
		return result, errors.New("execution runner dependencies missing")
	}
	if req.RequestID == "" || req.Deadline.IsZero() || req.MaxAttempts < 1 || req.MaxAttempts > 32 || req.MaxRepairs < 0 || req.MaxRepairs >= req.MaxAttempts {
		return result, errors.New("invalid root execution budget")
	}
	ctx, cancel := context.WithDeadline(ctx, req.Deadline)
	defer cancel()
	snapshot, err := r.Runtime.Capture(req.ExpectedBundle)
	if err != nil {
		return result, err
	}
	plan, err := snapshot.Resolve(req.GroupID, req.Route)
	if err != nil {
		return result, err
	}
	var selected Selection
	var lastErr error
	var excluded []string
	index, repairs := 0, 0
	continuing := false
	for count := 0; count < req.MaxAttempts; {
		if err := ctx.Err(); err != nil {
			return result, err
		}
		if index >= len(plan.Candidates) {
			break
		}
		binding := plan.Candidates[index]
		if !continuing {
			selected, err = r.Resolver.Select(ctx, binding, append([]string(nil), excluded...))
			if errors.Is(err, ErrNoCandidate) {
				index++
				excluded = nil
				continue
			}
			if err != nil {
				return result, err
			}
			if err := validateSelection(binding, selected, excluded); err != nil {
				return result, err
			}
			selected.Request.Continuation = nil
		}
		attempt := selected.Request
		attempt.RequestID = req.RequestID
		attempt.AttemptID = rand.Text()
		attempt.Deadline = req.Deadline
		attempt.Model = binding.UpstreamModel
		record := AttemptRecord{
			RequestID: req.RequestID, AttemptID: attempt.AttemptID, BundleID: plan.BundleID,
			TargetKey: binding.TargetKey, ChannelKey: binding.ChannelKey,
			RequestedModel: plan.RequestedModel, MappedModel: plan.MappedModel, EffectiveModel: plan.EffectiveModel,
			ExecutionModel: binding.UpstreamModel, AccountID: attempt.Account.ID, Interface: attempt.Interface,
		}
		if err := r.Journal.Begin(ctx, record); err != nil {
			return result, fmt.Errorf("persist attempt: %w", err)
		}
		count++
		// A continuation consumes one repair from the same root budget. It keeps
		// the selected account/interface/Target; it is never passed to Select.
		control := Control{RemainingRepairs: req.MaxRepairs - repairs, AllowCommittedContinuation: selected.AllowCommittedContinuation}
		result, err = r.Controller.Execute(ctx, selected.Executor, attempt, sink, control)
		if continuing {
			repairs++
		}
		var cost *routingbundle.BaseCost
		var priceErr error
		if result.Usage != nil {
			value, e := plan.Calculate(index, *result.Usage)
			priceErr = e
			if e == nil {
				cost = &value
			}
		} else if result.Evidence != execution.NotSent && result.Evidence != execution.Rejected {
			priceErr = errors.New("missing usage requires reconciliation")
		}
		// Settlement bookkeeping must survive client cancellation, but remains
		// bounded. It does not authorize further upstream execution.
		persistCtx, stop := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
		persistErr := r.Journal.Finish(persistCtx, record, result, cost, errors.Join(err, priceErr))
		stop()
		if persistErr != nil || err != nil || priceErr != nil {
			return result, errors.Join(err, priceErr, persistErr)
		}
		if result.Status == execution.Completed {
			return result, nil
		}
		if result.Status == execution.RepairRequired {
			if repairs >= req.MaxRepairs || (sink.Committed() && !selected.AllowCommittedContinuation) {
				return result, errors.New("repair unavailable or budget exhausted")
			}
			selected.Request = attempt
			selected.Request.Continuation = result.Continuation
			continuing = true
			continue
		}
		if !CanReplay(result, sink.Committed()) {
			return result, errors.New("execution cannot safely replay")
		}
		continuing = false
		excluded = append(excluded, attempt.Account.ID)
		lastErr = fmt.Errorf("upstream %s: %s", result.Failure.Class, result.Failure.Message)
		if result.Failure.RetryAfter > 0 {
			timer := time.NewTimer(result.Failure.RetryAfter)
			select {
			case <-ctx.Done():
				timer.Stop()
				return result, ctx.Err()
			case <-timer.C:
			}
		}
	}
	return result, errors.Join(ErrNoCandidate, lastErr)
}

func validateSelection(binding routingbundle.Binding, selected Selection, excluded []string) error {
	req := selected.Request
	if selected.Executor == nil || req.Account.ID == "" || req.Account.Platform != binding.Platform || req.Continuation != nil {
		return errors.New("invalid resolved execution selection")
	}
	for _, id := range excluded {
		if req.Account.ID == id {
			return errors.New("resolver selected an excluded account")
		}
	}
	if err := req.Interface.Validate(); err != nil {
		return err
	}
	if binding.Protocol != "auto" && req.Protocol != binding.Protocol {
		return errors.New("resolver changed fixed target protocol")
	}
	return nil
}
