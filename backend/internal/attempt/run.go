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
	GroupID        int64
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

const (
	defaultCapacityWaitTimeout = time.Second
)

type Runner struct {
	HostChain           *HostChain
	Controller          *Controller
	Resolver            Resolver
	Journal             Journal
	CapacityQueue       *scheduler.CapacityQueue
	CapacityWaitTimeout time.Duration
	TransientRetryDelay time.Duration
}

func (r *Runner) capacityWaitTimeout() time.Duration {
	if r.CapacityWaitTimeout > 0 {
		return r.CapacityWaitTimeout
	}
	return defaultCapacityWaitTimeout
}

func bindingCapacityPoolKey(groupID int, b routingbundle.Binding) scheduler.CapacityPoolKey {
	return scheduler.NewCapacityPoolKey(groupID, b.Platform, scheduler.ModelFamily(b.Platform, b.UpstreamModel))
}

func mergeExcluded(hard, soft, capEx []string) []string {
	total := len(hard) + len(soft) + len(capEx)
	if total == 0 {
		return nil
	}
	if len(soft) == 0 && len(capEx) == 0 {
		return hard
	}
	if len(hard) == 0 && len(capEx) == 0 {
		return soft
	}
	if len(hard) == 0 && len(soft) == 0 {
		return capEx
	}
	out := make([]string, 0, total)
	out = append(out, hard...)
	out = append(out, soft...)
	out = append(out, capEx...)
	return out
}

// Only a confirmed pre-send transient can pin the next attempt to this account.
func retrySameAccount(result execution.Result) bool {
	f := result.Failure
	if result.Status != execution.Failed || result.Evidence != execution.NotSent || f == nil || f.Class != execution.Transient {
		return false
	}
	switch f.Phase {
	case execution.PhaseSession, execution.PhaseConnect, execution.PhaseHandshake:
		return true
	default:
		return false
	}
}

func waitWithContext(ctx context.Context, d time.Duration) error {
	if d <= 0 {
		return ctx.Err()
	}
	timer := time.NewTimer(d)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-timer.C:
		return nil
	}
}

type RunRequest struct {
	HostPlugin  string
	OriginName  string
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
	// Automatic groups share a single monitor timeline and dispatch sequence.
	if report != nil && (r.HostChain == nil || r.HostChain.current == nil) {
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
	chain := r.HostChain
	var blockedAtStart int
	if chain != nil {
		chain.Next = false
		blockedAtStart = chain.blocked
		if blockedAtStart >= maxBlockedPerChain {
			return result, ErrNoCandidate
		}
		if chain.Remaining < 1 || req.HostPlugin == "" || req.APIKeyID != 0 {
			return result, ErrJournalConflict
		}
		req.MaxAttempts = min(req.MaxAttempts, chain.Remaining)
		req.MaxRepairs = min(req.MaxRepairs, req.MaxAttempts-1)
	}
	req.MaxAttempts = min(req.MaxAttempts, plan.Policy.MaxAttempts)
	req.MaxRepairs = min(req.MaxRepairs, plan.Policy.MaxRepairs)
	deadline := time.Now().Add(time.Duration(plan.Policy.TimeoutSeconds) * time.Second)
	if deadline.Before(req.Deadline) {
		req.Deadline = deadline
	}
	ctx, policyCancel := context.WithDeadline(ctx, req.Deadline)
	defer policyCancel()
	root := billing.RequestRecord{HostPlugin: req.HostPlugin, OriginName: req.OriginName, RequestID: req.RequestID, BundleID: plan.BundleID, GroupID: req.GroupID, UserID: req.UserID, APIKeyID: req.APIKeyID, RequestedModel: plan.RequestedModel, RuntimeDigest: plan.RuntimeDigest, ChargePriceKey: plan.ChargePriceKey(), Policy: plan.Policy, SellRate: req.SellRate}
	startedRoot := false
	if chain == nil {
		if err := r.Journal.BeginRequest(ctx, root); err != nil {
			return result, err
		}
		startedRoot = true
		if report != nil {
			report.Started = true
		}
	}
	var delivered []string
	completed, provisional := false, false
	defer func() {
		if !startedRoot || (chain != nil && chain.Next) {
			return
		}
		if chain != nil {
			chain.current = nil
		}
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
	sawCapacityBlock := false
	var hardExcluded []string
	var softExcluded []string
	var capacityExcluded []string
	var capacityDeadline time.Time
	start, index, repairs, layerAttempts := 0, 0, 0, 0
	var generations []uint64
	var blocked map[scheduler.CapacityPoolKey]uint64
	markBlocked := func(i int) {
		sawCapacityBlock = true
		if r.CapacityQueue == nil {
			return
		}
		if blocked == nil {
			blocked = make(map[scheduler.CapacityPoolKey]uint64)
		}
		key := bindingCapacityPoolKey(int(req.GroupID), plan.Candidates[i])
		blocked[key] = generations[i-start]
	}
	transientFallbackUsed := false
	resetLayerState := func() {
		layerAttempts = 0
		hardExcluded = nil
		softExcluded = nil
		capacityExcluded = nil
		generations = generations[:0]
		blocked = nil
		transientFallbackUsed = false
	}
	continuing, refresh, retryPinned := false, false, false
	for count := 0; count < req.MaxAttempts; {
		if err := ctx.Err(); err != nil {
			return result, err
		}
		if chain != nil && (chain.blocked >= maxBlockedPerChain || chain.blocked-blockedAtStart >= maxBlockedPerGroup) {
			break
		}
		if start >= len(plan.Candidates) {
			if !plan.NextLayer() {
				break
			}
			start = 0
			resetLayerState()
		}
		if !continuing && !refresh && !retryPinned {
			end := start + 1
			for end < len(plan.Candidates) && plan.Candidates[start].Layer == plan.Candidates[end].Layer {
				end++
			}
			// Repairs are pinned to an existing execution. Only fresh selections
			// draw from the layer budget; every physical send uses the root budget.
			if layerAttempts >= plan.Candidates[start].LayerAttempts {
				start = end
				resetLayerState()
				continue
			}
			// Keep the release edges across admission failures and subsequent
			// selections until we re-probe the excluded accounts.
			if r.CapacityQueue != nil && len(generations) == 0 {
				for _, b := range plan.Candidates[start:end] {
					generations = append(generations, r.CapacityQueue.Generation(bindingCapacityPoolKey(int(req.GroupID), b)))
				}
			}
			excluded := mergeExcluded(hardExcluded, softExcluded, capacityExcluded)
			selected, err = r.Resolver.Select(ctx, plan.Candidates[start:end], excluded)
			selectionEmpty = errors.Is(err, ErrNoCandidate)
			if selectionEmpty {
				var full *scheduler.CapacityBlockedError
				if errors.As(err, &full) {
					for i := range full.Bindings {
						if i < 0 || i >= end-start {
							return result, errors.New("invalid saturated binding index")
						}
						markBlocked(start + i)
					}
				}
				if len(blocked) > 0 {
					if capacityDeadline.IsZero() {
						capacityDeadline = time.Now().Add(r.capacityWaitTimeout())
					}
					remaining := time.Until(capacityDeadline)
					if untilReq := time.Until(req.Deadline); untilReq < remaining {
						remaining = untilReq
					}
					if remaining > 0 {
						waitErr := r.CapacityQueue.WaitAny(ctx, blocked, remaining)
						if waitErr == nil {
							capacityExcluded = nil
							blocked = nil
							generations = generations[:0]
							continue
						}
						if ctx.Err() != nil {
							return result, ctx.Err()
						}
					}
				}
				if end < len(plan.Candidates) {
					start = end
					resetLayerState()
					continue
				}
				// A failed lazy scan can empty Candidates. Retain this layer
				// and its pricing bindings for a final transient retry.
				if next := plan; next.NextLayer() {
					plan = next
					start = 0
					resetLayerState()
					continue
				}
				// Final layer: after switching through all healthy accounts, allow
				// one bounded backoff retry of soft-excluded Transient accounts.
				if r.TransientRetryDelay > 0 && len(softExcluded) > 0 && !transientFallbackUsed && layerAttempts < plan.Candidates[start].LayerAttempts {
					delay := r.TransientRetryDelay
					if untilReq := time.Until(req.Deadline); untilReq < delay {
						delay = untilReq
					}
					if err := waitWithContext(ctx, delay); err != nil {
						return result, err
					}
					transientFallbackUsed = true
					softExcluded = nil
					continue
				}
				break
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
		refresh, retryPinned = false, false
		if !plan.Policy.Allows(attempt.Operation) {
			return result, routingbundle.ErrDenied
		}
		attempt.RequestID = req.RequestID
		attempt.AttemptID = rand.Text()
		attempt.Deadline = req.Deadline
		attempt.Model = binding.UpstreamModel
		if !startedRoot {
			if err := chain.begin(ctx, r.Journal, root); err != nil {
				return result, err
			}
			startedRoot = true
			if report != nil {
				report.Started = true
			}
		}
		record := AttemptRecord{
			GroupID:   req.GroupID,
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
		if chain != nil {
			chain.observe(record, result, dispatched)
			if !dispatched && !continuing {
				count--
				layerAttempts--
			}
		}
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
		// A pre-send failure is recorded above and journaled below. Do not
		// cool down the credential before its next admission check.
		pinAccount := retrySameAccount(result)
		if err == nil && ctx.Err() == nil && !pinAccount {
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
			if errors.Is(err, scheduler.ErrConcurrencyLimit) {
				markBlocked(index)
				capacityExcluded = append(capacityExcluded, attempt.Account.ID)
			} else {
				hardExcluded = append(hardExcluded, attempt.Account.ID)
			}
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
		lastErr = fmt.Errorf("upstream %s: %s", result.Failure.Class, result.Failure.Message)
		if pinAccount {
			// Re-enter admission with the same binding and a fresh attempt ID.
			// A continuation stays pinned and consumes its repair budget.
			if count >= req.MaxAttempts || (!continuing && layerAttempts >= binding.LayerAttempts) || (continuing && repairs >= req.MaxRepairs) {
				break
			}
			if err := waitWithContext(ctx, r.TransientRetryDelay); err != nil {
				return result, err
			}
			retryPinned = true
			continue
		}
		continuing, provisional = false, false
		delivered = nil
		// Pin one fresh OAuth attempt only after validation, settlement and
		// CanReplay. It consumes both budgets, a new permit and a journal ID.
		if result.Failure.Class == execution.RefreshRequired && attempt.Account.Type == "oauth" &&
			!attempt.RefreshCredentials && attempt.Continuation == nil && layerAttempts < binding.LayerAttempts {
			refresh = true
			continue
		}
		if result.Failure.Class == execution.Transient {
			softExcluded = append(softExcluded, attempt.Account.ID)
		} else {
			hardExcluded = append(hardExcluded, attempt.Account.ID)
		}
	}
	if report != nil {
		report.NoUpstream = selectionEmpty && report.Blocked == 0 && !sawCapacityBlock && !UnsupportedParameter(result)
	}
	if chain != nil && chain.More && chain.blocked < maxBlockedPerChain && chain.Remaining > 0 && !chain.unsafe && !sink.Committed() && !continuing && ctx.Err() == nil {
		chain.Next = true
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
