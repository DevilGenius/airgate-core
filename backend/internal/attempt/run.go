package attempt

import (
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"time"

	"github.com/DevilGenius/airgate-core/internal/billing"
	"github.com/DevilGenius/airgate-core/internal/monitoring"
	"github.com/DevilGenius/airgate-core/internal/pricing"
	rm "github.com/DevilGenius/airgate-core/internal/requestmonitoring"
	"github.com/DevilGenius/airgate-core/internal/routingbundle"
	"github.com/DevilGenius/airgate-core/internal/scheduler"
	"github.com/DevilGenius/airgate-sdk/execution"
	"github.com/DevilGenius/airgate-sdk/protocol"
)

var ErrNoCandidate = errors.New("no execution candidate available")
var ErrDelivery = errors.New("final response delivery failed")

// Selection is Core-owned. The resolver checks credentials/authorization and
// resolves a concrete interface; no binding or pricing identity reaches plugins.
type Selection struct {
	BindingIndex               int
	AccountName                string
	Executor                   execution.Executor
	Request                    execution.Request
	AllowCommittedContinuation bool
}

type Resolver interface {
	Select(context.Context, []routingbundle.Binding, []string) (Selection, error)
	Observe(context.Context, execution.Request, execution.Result)
}

type AttemptRecord struct {
	RequestID      string
	AttemptID      string
	BundleID       int64
	RouteID        string
	Pool           string
	Layer          int
	Platform       string
	RequestedModel string
	EffectiveModel string
	Effort         string `json:"effort,omitempty"`
	ExecutionModel string
	AccountID      string
	Interface      protocol.Interface
}

// Begin persists the attempt before dispatch. Finish persists usage and either
// exact Core costs or an explicit reconciliation state, idempotently by AttemptID.
// A failed write stops execution: another attempt must not hide unrecorded cost.
type Journal interface {
	BeginRequest(context.Context, billing.RequestRecord) error
	FinishRequest(context.Context, billing.RequestRecord, []string, bool, error) error
	Begin(context.Context, AttemptRecord) error
	Checkpoint(context.Context, AttemptRecord, execution.Snapshot) error
	Finish(context.Context, AttemptRecord, execution.Result, *routingbundle.BaseCost, error) error
}

type Runner struct {
	Controller *Controller
	Resolver   Resolver
	Journal    Journal
}

type RunRequest struct {
	HostPlugin  string
	UserID      int64
	APIKeyID    int64
	SellRate    string
	RequestID   string
	GroupID     int64
	Deadline    time.Time
	MaxAttempts int
	MaxRepairs  int
}

// Run owns the retry budget and uses the pre-resolved route and prices for every attempt.
// The optional report belongs to this call, not the resolver or the provider.
func (r *Runner) Run(ctx context.Context, plan routingbundle.Plan, req RunRequest, sink OutputSink, report *rm.Report) (result execution.Result, runErr error) {
	if report != nil {
		*report = rm.Report{}
	}
	if r.Controller == nil || r.Resolver == nil || r.Journal == nil || sink == nil {
		return result, errors.New("execution runner dependencies missing")
	}
	if plan.BundleID <= 0 || len(plan.Candidates) == 0 {
		return result, routingbundle.ErrDenied
	}
	if req.RequestID == "" || req.Deadline.IsZero() || req.MaxAttempts < 1 || req.MaxAttempts > 32 || req.MaxRepairs < 0 || req.MaxRepairs >= req.MaxAttempts {
		return result, errors.New("invalid root execution budget")
	}
	req.MaxAttempts = min(req.MaxAttempts, plan.Policy.MaxAttempts)
	req.MaxRepairs = min(req.MaxRepairs, plan.Policy.MaxRepairs)
	deadline := time.Now().Add(time.Duration(plan.Policy.TimeoutSeconds) * time.Second)
	if deadline.Before(req.Deadline) {
		req.Deadline = deadline
	}
	ctx, policyCancel := context.WithDeadline(ctx, req.Deadline)
	defer policyCancel()
	root := billing.RequestRecord{HostPlugin: req.HostPlugin, RequestID: req.RequestID, BundleID: plan.BundleID, GroupID: req.GroupID, UserID: req.UserID, APIKeyID: req.APIKeyID, RequestedModel: plan.RequestedModel, RuntimeDigest: plan.RuntimeDigest, ChargePriceKey: plan.ChargePriceKey(), Policy: plan.Policy, SellRate: req.SellRate}
	if err := r.Journal.BeginRequest(ctx, root); err != nil {
		return result, err
	}
	if report != nil {
		report.Started = true
	}
	var delivered []string
	completed, provisional := false, false
	defer func() {
		persistCtx, stop := context.WithTimeout(context.WithoutCancel(ctx), 10*time.Second)
		defer stop()
		finishErr := r.Journal.FinishRequest(persistCtx, root, delivered, completed, runErr)
		if finishErr != nil {
			if completed && report != nil {
				report.NeedsReconciliation = true
			}
			runErr = errors.Join(runErr, finishErr)
			if !errors.Is(finishErr, ErrPendingSettlement) {
				return
			}
		}
		if completed {
			if report != nil {
				report.Provisional = provisional
			}
			if runErr != nil {
				runErr = errors.Join(ErrPendingSettlement, runErr)
			}
			if finalizer, ok := sink.(interface{ ReleaseSuccess() error }); ok {
				if err := finalizer.ReleaseSuccess(); err != nil {
					runErr = errors.Join(ErrDelivery, err, runErr)
				}
			}
		}
	}()
	var selected Selection
	var err error
	var lastErr error
	// Selection exhaustion and spending an attempt budget are distinct.
	selectionEmpty := false
	var excluded []string
	start, index, repairs, layerAttempts := 0, 0, 0, 0
	continuing, refresh := false, false
	for count := 0; count < req.MaxAttempts; {
		if err := ctx.Err(); err != nil {
			return result, err
		}
		if start >= len(plan.Candidates) {
			if !plan.NextLayer() {
				break
			}
			start = 0
		}
		if !continuing && !refresh {
			end := start + 1
			for end < len(plan.Candidates) && plan.Candidates[start].Layer == plan.Candidates[end].Layer {
				end++
			}
			// Repairs are pinned to an existing execution. Only fresh selections
			// draw from the layer budget; every physical send uses the root budget.
			if layerAttempts >= plan.Candidates[start].LayerAttempts {
				start, layerAttempts, excluded = end, 0, nil
				continue
			}
			selected, err = r.Resolver.Select(ctx, plan.Candidates[start:end], excluded)
			selectionEmpty = errors.Is(err, ErrNoCandidate)
			if selectionEmpty {
				start, layerAttempts, excluded = end, 0, nil
				continue
			}
			if err != nil {
				return result, err
			}
			if selected.BindingIndex < 0 || selected.BindingIndex >= end-start {
				return result, errors.New("invalid execution binding index")
			}
			index = start + selected.BindingIndex
			if err := validateSelection(plan.Candidates[index], selected, excluded); err != nil {
				return result, err
			}
			selected.Request.Continuation = nil
		}
		binding := plan.Candidates[index]
		attempt := selected.Request
		attempt.RefreshCredentials = refresh
		refresh = false
		if !plan.Policy.Allows(attempt.Operation) {
			return result, routingbundle.ErrDenied
		}
		attempt.RequestID = req.RequestID
		attempt.AttemptID = rand.Text()
		attempt.Deadline = req.Deadline
		attempt.Model = binding.UpstreamModel
		record := AttemptRecord{
			RequestID: req.RequestID, AttemptID: attempt.AttemptID, BundleID: plan.BundleID,
			RouteID: binding.RouteID, Pool: binding.Pool, Layer: binding.Layer, Platform: binding.Platform, Effort: binding.Effort,
			RequestedModel: plan.RequestedModel, EffectiveModel: binding.RegisteredModel,
			ExecutionModel: binding.UpstreamModel, AccountID: attempt.Account.ID, Interface: attempt.Interface,
		}
		if err := r.Journal.Begin(ctx, record); err != nil {
			return result, fmt.Errorf("persist attempt: %w", err)
		}
		count++
		if !continuing {
			layerAttempts++
		}
		// A continuation consumes one repair from the same root budget. It keeps
		// the selected account/interface/route; it is never passed to Select.
		var dispatched bool
		var started time.Time
		if report != nil {
			started = time.Now()
		}
		control := Control{dispatched: &dispatched, RemainingRepairs: req.MaxRepairs - repairs, AllowCommittedContinuation: selected.AllowCommittedContinuation}
		// Persist in wire order, before the corresponding bytes can reach
		// the caller. This records facts only; Finish remains the sole pricing
		// transition. Cancellation must not erase an already observed meter.
		control.checkpoint = func(snapshot execution.Snapshot) error {
			persist, stop := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
			defer stop()
			return r.Journal.Checkpoint(persist, record, snapshot)
		}
		result, err = r.Controller.Execute(ctx, selected.Executor, attempt, sink, control)
		if report != nil {
			if !dispatched {
				report.Blocked++
			} else {
				kind := "initial"
				if continuing {
					kind = "repair"
				} else if report.Count() != 0 {
					kind = "retry"
				}
				d := rm.Dispatch{AccountID: record.AccountID, AccountName: selected.AccountName, Status: string(result.Status), AttemptRef: rm.AttemptRef{
					ID: record.AttemptID, Kind: kind, DurationMS: time.Since(started).Milliseconds(), Committed: sink.Committed(),
					Completed: err == nil && result.Status == execution.Completed && result.Evidence == execution.Executed,
				}}
				report.Platform, report.EffectiveModel, report.ExecutionModel = record.Platform, record.EffectiveModel, record.ExecutionModel
				report.FirstEventMS, report.FailureClass = result.Timing.FirstEventMs, ""
				if result.Failure != nil {
					report.AppendFailure(d, attempt, result)
				} else {
					report.Append(d)
				}
			}
		}
		// Only validated terminal facts describe credential health. Admission,
		// local output/transport errors and cancelled calls are not verdicts.
		if err == nil && ctx.Err() == nil {
			if dispatched && report != nil && result.Failure != nil {
				var feedback monitoring.DispatchFeedback
				r.Resolver.Observe(monitoring.WithDispatch(ctx, &feedback), attempt, result)
				report.Last.DisabledAt = feedback.DisabledAt
			} else {
				r.Resolver.Observe(ctx, attempt, result)
			}
		}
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
		} else if measurementState(result, nil) == "pending_reconciliation" {
			priceErr = pricing.ErrIncompleteUsage
		}
		// Settlement bookkeeping must survive client cancellation, but remains
		// bounded. It does not authorize further upstream execution.
		persistCtx, stop := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
		persistErr := r.Journal.Finish(persistCtx, record, result, cost, errors.Join(err, priceErr))
		stop()
		if report != nil && (measurementState(result, cost) == "pending_reconciliation" ||
			(persistErr != nil && result.Status == execution.Completed)) {
			report.NeedsReconciliation = true
		}
		if persistErr == nil && priceErr == nil && !continuing && !sink.Committed() && result.Evidence == execution.NotSent &&
			(errors.Is(err, ErrNoCandidate) || errors.Is(err, ErrRPM) || errors.Is(err, scheduler.ErrConcurrencyLimit)) {
			excluded = append(excluded, attempt.Account.ID)
			lastErr = err
			continue
		}
		// Delivery and priceability are independent. Even a completed response
		// with no usage must be identifiable in the root usage log. Never replay it.
		if result.Status == execution.Completed && result.Evidence == execution.Executed && err == nil {
			provisional = provisional || (cost != nil && cost.Charge.Provisional)
			delivered = append(delivered, record.AttemptID)
			if finalizer, ok := sink.(interface{ Complete() error }); ok {
				if finalErr := finalizer.Complete(); finalErr != nil {
					return result, errors.Join(finalErr, priceErr, persistErr)
				}
			}
			completed = true
			return result, errors.Join(priceErr, persistErr)
		}
		// Replay eligibility depends on execution evidence, never on billing state.
		// An interrupted continuation must not restart the generation.
		replay := CanReplay(result, sink.Committed()) && (!continuing || result.Evidence != execution.PossiblyExecuted)
		unmeteredRepair := result.Status == execution.RepairRequired && result.Evidence == execution.Executed && errors.Is(priceErr, pricing.ErrIncompleteUsage)
		if persistErr != nil || err != nil || (priceErr != nil && !unmeteredRepair) {
			var upstreamErr error
			if result.Failure != nil {
				upstreamErr = fmt.Errorf("upstream %s: %s", result.Failure.Class, result.Failure.Message)
			}
			return result, errors.Join(upstreamErr, err, priceErr, persistErr)
		}
		if cost != nil || unmeteredRepair {
			delivered = append(delivered, record.AttemptID)
		}
		if result.Status == execution.RepairRequired {
			provisional = provisional || unmeteredRepair || (cost != nil && cost.Charge.Provisional)
			if repairs >= req.MaxRepairs || (sink.Committed() && !selected.AllowCommittedContinuation) {
				return result, errors.New("repair unavailable or budget exhausted")
			}
			selected.Request = attempt
			selected.Request.Continuation = result.Continuation
			continuing = true
			continue
		}
		if !replay {
			return result, fmt.Errorf("execution cannot safely replay: %s: %s", result.Failure.Class, result.Failure.Message)
		}
		continuing, provisional = false, false
		delivered = nil
		lastErr = fmt.Errorf("upstream %s: %s", result.Failure.Class, result.Failure.Message)
		// Pin one fresh OAuth attempt only after validation, settlement and
		// CanReplay. It consumes both budgets, a new permit and a journal ID.
		if result.Failure.Class == execution.RefreshRequired && attempt.Account.Type == "oauth" &&
			!attempt.RefreshCredentials && attempt.Continuation == nil && layerAttempts < binding.LayerAttempts {
			refresh = true
			continue
		}
		excluded = append(excluded, attempt.Account.ID)
	}
	if report != nil {
		report.NoUpstream = selectionEmpty && report.Blocked == 0 && !UnsupportedParameter(result)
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
	if err := req.Validate(); err != nil {
		return err
	}
	if binding.Protocol != "auto" && req.Protocol != binding.Protocol {
		return errors.New("resolver changed fixed route protocol")
	}
	return nil
}
