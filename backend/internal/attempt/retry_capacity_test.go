package attempt

import (
	"context"
	"errors"
	"slices"
	"sync/atomic"
	"testing"
	"time"

	"github.com/DevilGenius/airgate-core/internal/pricing"
	rm "github.com/DevilGenius/airgate-core/internal/requestmonitoring"
	"github.com/DevilGenius/airgate-core/internal/routingbundle"
	"github.com/DevilGenius/airgate-core/internal/scheduler"
	"github.com/DevilGenius/airgate-sdk/execution"
	"github.com/DevilGenius/airgate-sdk/metering"
	"github.com/DevilGenius/airgate-sdk/protocol"
)

func singleLayerPlan(t *testing.T, layerAttempts int) routingbundle.Plan {
	t.Helper()
	price := routingbundle.Price{Currency: "USD", Scheme: "test", Version: 1, Rates: []pricing.Rate{{Dimension: "input", Amount: "1", Per: "1"}}}
	c := routingbundle.Catalog{
		ID:     1,
		Models: []routingbundle.Model{{Key: "client", Enabled: true, Pricing: price}},
		Requests: []routingbundle.RequestModel{{Key: "client", Layers: []routingbundle.RouteLayer{
			{MaxAttempts: layerAttempts, Routes: []routingbundle.Route{{
				Key: "first", Pool: "default", Model: "client", Platform: "test",
				ExecutionTemplate: "api_key", UpstreamModel: "first", Protocol: "test-protocol",
			}}},
		}}},
	}
	s, err := routingbundle.Compile(c, runnerValidation{})
	if err != nil {
		t.Fatal(err)
	}
	plan, err := s.Resolve(routingbundle.Request{Model: "client"})
	if err != nil {
		t.Fatal(err)
	}
	return plan
}

type queuedAdmission struct {
	failCount atomic.Int32
}

func (a *queuedAdmission) Acquire(ctx context.Context, _ execution.Request) (context.Context, Permit, error) {
	if a.failCount.Add(-1) >= 0 {
		return nil, nil, scheduler.ErrConcurrencyLimit
	}
	return ctx, &fakePermit{}, nil
}

func TestRunnerCapacityQueueWakesOnSlotRelease(t *testing.T) {
	q := scheduler.NewCapacityQueue(8, 16)
	plan := singleLayerPlan(t, 3)
	adm := &queuedAdmission{}
	adm.failCount.Store(1)
	provider := &fakeProvider{result: execution.Result{Status: execution.Completed, Evidence: execution.Executed, Usage: runnerUsage()}}
	j := &runnerJournal{}
	resolver := &runnerResolver{provider: provider, accounts: []execution.Account{{ID: "1"}}}
	r := &Runner{
		Controller:          &Controller{Admission: adm},
		Journal:             j,
		Resolver:            resolver,
		CapacityQueue:       q,
		CapacityWaitTimeout: 500 * time.Millisecond,
	}
	poolKey := scheduler.NewCapacityPoolKey(1, "test", scheduler.ModelFamily("test", "first"))
	go func() {
		time.Sleep(25 * time.Millisecond)
		q.Notify(poolKey)
	}()

	req := RunRequest{RequestID: "cap-wake", GroupID: 1, Deadline: time.Now().Add(time.Minute), MaxAttempts: 4, MaxRepairs: 1}
	var report rm.Report
	result, err := r.Run(t.Context(), plan, req, fakeSink{}, &report)
	if err != nil || result.Status != execution.Completed || provider.calls != 1 {
		t.Fatalf("expected capacity wakeup success: result=%+v err=%v calls=%d", result, err, provider.calls)
	}
	if report.NoUpstream {
		t.Fatalf("unexpected NoUpstream on capacity wakeup: %+v", report)
	}
}

func TestRunnerCapacityQueueTimeoutSuppressesNoUpstream(t *testing.T) {
	q := scheduler.NewCapacityQueue(8, 16)
	plan := singleLayerPlan(t, 3)
	adm := &queuedAdmission{}
	adm.failCount.Store(10)
	provider := &fakeProvider{result: execution.Result{Status: execution.Completed, Evidence: execution.Executed, Usage: runnerUsage()}}
	j := &runnerJournal{}
	resolver := &runnerResolver{provider: provider, accounts: []execution.Account{{ID: "1"}}}
	r := &Runner{
		Controller:          &Controller{Admission: adm},
		Journal:             j,
		Resolver:            resolver,
		CapacityQueue:       q,
		CapacityWaitTimeout: 30 * time.Millisecond,
	}
	req := RunRequest{RequestID: "cap-timeout", GroupID: 1, Deadline: time.Now().Add(time.Minute), MaxAttempts: 4, MaxRepairs: 1}
	var report rm.Report
	_, err := r.Run(t.Context(), plan, req, fakeSink{}, &report)
	if !errors.Is(err, ErrNoCandidate) {
		t.Fatalf("expected ErrNoCandidate after capacity timeout, got %v", err)
	}
	if report.NoUpstream {
		t.Fatalf("capacity saturation must not trigger false NoUpstream alert: %+v", report)
	}
}

func TestRunnerPrefersAccountSwitchBeforeSoftRetry(t *testing.T) {
	plan := singleLayerPlan(t, 3)
	var tried []string
	provider := &runnerProvider{run: func(req execution.Request) execution.Result {
		tried = append(tried, req.Account.ID)
		if req.Account.ID == "1" {
			return execution.Result{
				Status:   execution.Failed,
				Evidence: execution.NotSent,
				Failure:  &execution.Failure{Class: execution.Transient, Message: "503"},
			}
		}
		return execution.Result{Status: execution.Completed, Evidence: execution.Executed, Usage: runnerUsage()}
	}}
	j := &runnerJournal{}
	resolver := &runnerResolver{provider: provider, accounts: []execution.Account{{ID: "1"}, {ID: "2"}}}
	r := &Runner{
		Controller:          &Controller{Admission: fakeAdmission{&fakePermit{}}},
		Journal:             j,
		Resolver:            resolver,
		TransientRetryDelay: 10 * time.Millisecond,
	}
	req := RunRequest{RequestID: "switch-first", GroupID: 1, Deadline: time.Now().Add(time.Minute), MaxAttempts: 3, MaxRepairs: 1}
	result, err := r.Run(t.Context(), plan, req, fakeSink{}, nil)
	if err != nil || result.Status != execution.Completed {
		t.Fatalf("expected failover success: result=%+v err=%v", result, err)
	}
	if len(tried) != 2 || tried[0] != "1" || tried[1] != "2" {
		t.Fatalf("expected account switch [1 2], got %v", tried)
	}
}

func TestRunnerSoftExcludeFallbackRetriesSingleAccountOnTransient(t *testing.T) {
	plan := singleLayerPlan(t, 3)
	var calls int
	provider := &runnerProvider{run: func(req execution.Request) execution.Result {
		calls++
		if calls == 1 {
			return execution.Result{
				Status:   execution.Failed,
				Evidence: execution.NotSent,
				Failure:  &execution.Failure{Class: execution.Transient, Message: "temporary 502"},
			}
		}
		return execution.Result{Status: execution.Completed, Evidence: execution.Executed, Usage: runnerUsage()}
	}}
	j := &runnerJournal{}
	resolver := &runnerResolver{provider: provider, accounts: []execution.Account{{ID: "1"}}}
	r := &Runner{
		Controller:          &Controller{Admission: fakeAdmission{&fakePermit{}}},
		Journal:             j,
		Resolver:            resolver,
		TransientRetryDelay: 10 * time.Millisecond,
	}
	req := RunRequest{RequestID: "soft-retry", GroupID: 1, Deadline: time.Now().Add(time.Minute), MaxAttempts: 3, MaxRepairs: 1}
	result, err := r.Run(t.Context(), plan, req, fakeSink{}, nil)
	if err != nil || result.Status != execution.Completed || calls != 2 {
		t.Fatalf("expected single-account soft retry success on attempt 2: result=%+v err=%v calls=%d", result, err, calls)
	}
}

func TestRunnerHardExcludeNeverRetriesSameAccount(t *testing.T) {
	plan := singleLayerPlan(t, 3)
	var calls int
	provider := &runnerProvider{run: func(req execution.Request) execution.Result {
		calls++
		return execution.Result{
			Status:   execution.Failed,
			Evidence: execution.Rejected,
			Failure:  &execution.Failure{Class: execution.RateLimited, Message: "429"},
		}
	}}
	j := &runnerJournal{}
	resolver := &runnerResolver{provider: provider, accounts: []execution.Account{{ID: "1"}}}
	r := &Runner{
		Controller:          &Controller{Admission: fakeAdmission{&fakePermit{}}},
		Journal:             j,
		Resolver:            resolver,
		TransientRetryDelay: 10 * time.Millisecond,
	}
	req := RunRequest{RequestID: "hard-no-retry", GroupID: 1, Deadline: time.Now().Add(time.Minute), MaxAttempts: 3, MaxRepairs: 1}
	_, err := r.Run(t.Context(), plan, req, fakeSink{}, nil)
	if !errors.Is(err, ErrNoCandidate) || calls != 1 {
		t.Fatalf("hard-excluded account should not be retried: calls=%d err=%v", calls, err)
	}
}

type effortValidation struct{ runnerValidation }

func (v effortValidation) ResolveBinding(route routingbundle.Route, model routingbundle.Model) (routingbundle.ExecutionProfile, metering.Scheme, error) {
	p, schema, err := v.runnerValidation.ResolveBinding(route, model)
	if route.Key == "backup" {
		p.Endpoints = []execution.Endpoint{{Interface: protocol.Interface{Protocol: "messages", Operation: "generate", Transport: "http"}}}
	}
	return p, schema, err
}

func TestRunnerTransientRetryAfterSkippedLazyLayer(t *testing.T) {
	price := routingbundle.Price{Currency: "USD", Scheme: "test", Version: 1, Rates: []pricing.Rate{{Dimension: "input", Amount: "1", Per: "1"}}}
	route := routingbundle.Route{Key: "first", Pool: "default", Model: "client", Platform: "test", ExecutionTemplate: "api_key", UpstreamModel: "first", Protocol: "test-protocol"}
	backup := route
	backup.Key, backup.UpstreamModel = "backup", "other"
	snapshot, err := routingbundle.Compile(routingbundle.Catalog{ID: 1,
		Models: []routingbundle.Model{{Key: "client", Enabled: true, Pricing: price}},
		Requests: []routingbundle.RequestModel{{Key: "client", Layers: []routingbundle.RouteLayer{
			{MaxAttempts: 3, Routes: []routingbundle.Route{route}},
			{MaxAttempts: 1, Routes: []routingbundle.Route{backup}},
		}}},
	}, effortValidation{})
	if err != nil {
		t.Fatal(err)
	}
	plan, err := snapshot.ResolveFirst(routingbundle.Request{Model: "client", Effort: "high"})
	if err != nil {
		t.Fatal(err)
	}
	calls := 0
	r, j, _, _, req := runnerFixture(t, &runnerProvider{run: func(request execution.Request) execution.Result {
		calls++
		if calls == 1 {
			return execution.Result{Status: execution.Failed, Evidence: execution.NotSent, Failure: &execution.Failure{Class: execution.Transient, Message: "temporary"}}
		}
		return execution.Result{Status: execution.Completed, Evidence: execution.Executed, Usage: runnerUsage()}
	}})
	r.TransientRetryDelay = time.Millisecond
	_, err = r.Run(t.Context(), plan, req, fakeSink{}, nil)
	if err != nil || calls != 2 || j.records[1].RouteID != "first" || j.costs[1] == nil {
		t.Fatalf("expected priced retry on original layer: calls=%d records=%v err=%v", calls, j.records, err)
	}
}

type admissionFunc func(context.Context, execution.Request) (context.Context, Permit, error)

func (f admissionFunc) Acquire(ctx context.Context, req execution.Request) (context.Context, Permit, error) {
	return f(ctx, req)
}

func TestRunnerReleaseDuringAdmissionRetainsNonCapacityExclusions(t *testing.T) {
	plan := singleLayerPlan(t, 5)
	r, _, resolver, _, req := runnerFixture(t, &fakeProvider{result: execution.Result{Status: execution.Completed, Evidence: execution.Executed, Usage: runnerUsage()}})
	req.MaxAttempts = 5
	plan.Policy.MaxAttempts = req.MaxAttempts
	resolver.accounts = []execution.Account{{ID: "1"}, {ID: "2"}, {ID: "3"}}
	r.CapacityQueue = scheduler.NewCapacityQueue(4, 4)
	r.CapacityWaitTimeout = 50 * time.Millisecond
	var tried []string
	r.Controller.Admission = admissionFunc(func(ctx context.Context, a execution.Request) (context.Context, Permit, error) {
		tried = append(tried, a.Account.ID)
		switch a.Account.ID {
		case "1":
			return nil, nil, ErrRPM
		case "2":
			return nil, nil, ErrNoCandidate
		case "3":
			if len(tried) == 3 {
				// Another request releases its slot before the next selection.
				r.CapacityQueue.Notify(bindingCapacityPoolKey(int(req.GroupID), plan.Candidates[0]))
				return nil, nil, scheduler.ErrConcurrencyLimit
			}
		}
		return ctx, &fakePermit{}, nil
	})
	_, err := r.Run(t.Context(), plan, req, fakeSink{}, nil)
	if err != nil || !slices.Equal(tried, []string{"1", "2", "3", "3"}) || r.CapacityQueue.Stats().EnqueuedTotal != 0 {
		t.Fatalf("release missed or wrong account retried: tried=%v err=%v", tried, err)
	}
}
