package attempt

import (
	"context"
	"encoding/json/v2"
	"errors"
	"strconv"
	"testing"
	"time"

	"github.com/DevilGenius/airgate-core/internal/billing"
	rm "github.com/DevilGenius/airgate-core/internal/requestmonitoring"
	"github.com/DevilGenius/airgate-core/internal/scheduler"
	"github.com/DevilGenius/airgate-sdk/execution"
)

type chainJournal struct {
	*runnerJournal
	moves int
}

func (j *chainJournal) MoveHostRequest(_ context.Context, from, to billing.RequestRecord) error {
	if from.RequestID != to.RequestID || from.GroupID == to.GroupID {
		return ErrJournalConflict
	}
	j.moves++
	return nil
}

func TestHostChainSharedBudget(t *testing.T) {
	for _, success := range []bool{true, false} {
		dispatched := 0
		deadline := time.Now().Add(time.Minute)
		provider := &runnerProvider{run: func(req execution.Request) execution.Result {
			dispatched++
			if req.Deadline.After(deadline) {
				t.Fatal("reset deadline")
			}
			if success && dispatched == 6 {
				return execution.Result{Status: execution.Completed, Evidence: execution.Executed, Usage: runnerUsage()}
			}
			return execution.Result{Status: execution.Failed, Evidence: execution.Rejected, Failure: &execution.Failure{Class: execution.RateLimited, HTTPStatus: 429}}
		}}
		r, j, resolver, plan, req := runnerFixture(t, provider)
		journal := &chainJournal{runnerJournal: j}
		r.Journal = journal
		req.HostPlugin, req.Deadline, req.SellRate = "chat", deadline, "1"
		chain := &HostChain{Remaining: 6, More: true}
		r.HostChain = chain
		var report rm.Report
		r.Resolver = &emptyChainResolver{resolver}
		if _, err := r.Run(t.Context(), plan, req, fakeSink{}, &report); !errors.Is(err, ErrNoCandidate) || !chain.Next || chain.Remaining != 6 || chain.current != nil {
			t.Fatal("empty group spent budget", err)
		}
		r.Resolver = resolver
		resolver.accounts = []execution.Account{{ID: "1", Type: "apikey"}, {ID: "2", Type: "apikey"}, {ID: "3", Type: "apikey"}}
		for i := 0; i < 2; i++ {
			req.GroupID = int64(i + 2)
			_, err := r.Run(t.Context(), plan, req, fakeSink{}, &report)
			if i == 0 && (!chain.Next || chain.Remaining != 3 || !chain.excluded(3, 1, "first") || chain.excluded(3, 1, "second")) {
				t.Fatalf("first group: %+v %v", chain, err)
			}
			if i == 1 && (chain.Next || chain.Remaining != 0 || (err == nil) != success) {
				t.Fatalf("final group: %+v %v", chain, err)
			}
		}
		if err := chain.Close(t.Context()); err != nil || report.Count() != 6 || dispatched != 6 || journal.moves != 1 || j.rootFinishes != 1 || j.completed != success {
			t.Fatal(err, report.Count(), dispatched, journal.moves, j.rootFinishes, j.completed)
		}
	}
}

func TestHostChainDoesNotSpendBudgetOnBlockedAdmission(t *testing.T) {
	r, j, _, plan, req := runnerFixture(t, &runnerProvider{run: func(execution.Request) execution.Result {
		return execution.Result{Status: execution.Completed, Evidence: execution.Executed, Usage: runnerUsage()}
	}})
	r.Controller.Admission = revokeFirstAdmission{fakeAdmission{&fakePermit{}}}
	req.HostPlugin = "chat"
	r.HostChain = &HostChain{Remaining: 1, More: true}
	var report rm.Report
	if _, err := r.Run(t.Context(), plan, req, fakeSink{}, &report); err != nil || report.Blocked != 1 || report.Count() != 1 || r.HostChain.Remaining != 0 || !j.completed {
		t.Fatal(err, report)
	}
}

func TestHostBlockedBudgetAndCrossGroupCapacity(t *testing.T) {
	for _, blocked := range []error{ErrRPM, scheduler.ErrConcurrencyLimit} {
		r, j, resolver, _, req := runnerFixture(t, &runnerProvider{run: func(execution.Request) execution.Result { t.Fatal("unexpected dispatch"); return execution.Result{} }})
		for i := 1; i <= 100; i++ {
			resolver.accounts = append(resolver.accounts, execution.Account{ID: strconv.Itoa(i), Type: "apikey"})
		}
		r.Controller.Admission = admissionFunc(func(context.Context, execution.Request) (context.Context, Permit, error) { return nil, nil, blocked })
		r.Journal = &chainJournal{runnerJournal: j}
		r.HostChain = &HostChain{Remaining: 6, More: true}
		req.HostPlugin = "chat"
		var report rm.Report
		for group := 1; group <= 2; group++ {
			req.GroupID = int64(group)
			_, err := r.Run(t.Context(), singleLayerPlan(t, 3), req, fakeSink{}, &report)
			if !errors.Is(err, ErrNoCandidate) || len(j.records) != group*maxBlockedPerGroup || r.HostChain.Next != (group == 1) || r.HostChain.excluded(group+1, 1, "first") {
				t.Fatal(blocked, err, len(j.records), r.HostChain)
			}
		}
		if report.Blocked != maxBlockedPerChain || report.Count() != 0 || len(j.costs) != maxBlockedPerChain || j.rootFinishes != 1 || r.HostChain.Remaining != 6 {
			t.Fatal(report, j.rootFinishes, r.HostChain)
		}
	}
}

func TestHostSharedCredentialAfterCapacityRace(t *testing.T) {
	r, j, resolver, _, req := runnerFixture(t, &runnerProvider{run: func(execution.Request) execution.Result {
		return execution.Result{Status: execution.Completed, Evidence: execution.Executed, Usage: runnerUsage()}
	}})
	resolver.accounts = []execution.Account{{ID: "14", Type: "apikey"}}
	r.Journal = &chainJournal{runnerJournal: j}
	r.HostChain = &HostChain{Remaining: 1, More: true}
	req.HostPlugin = "chat"
	admission := &queuedAdmission{}
	admission.failCount.Store(2)
	r.Controller.Admission = admission
	plan := singleLayerPlan(t, 1)
	if _, err := r.Run(t.Context(), plan, req, fakeSink{}, nil); !errors.Is(err, ErrNoCandidate) || !r.HostChain.Next || r.HostChain.excluded(2, 14, "first") {
		t.Fatal(err, r.HostChain)
	}
	req.GroupID = 2
	r.HostChain.More = false
	q := scheduler.NewCapacityQueue(8, 16)
	r.CapacityQueue = q
	r.Controller.Admission = admissionFunc(func(ctx context.Context, request execution.Request) (context.Context, Permit, error) {
		lease, p, err := admission.Acquire(ctx, request)
		if err != nil {
			q.Notify(bindingCapacityPoolKey(2, plan.Candidates[0]))
		}
		return lease, p, err
	})
	if _, err := r.Run(t.Context(), plan, req, fakeSink{}, nil); err != nil || !j.completed || r.HostChain.Remaining != 0 || len(j.records) != 3 {
		t.Fatal(err, j, r.HostChain)
	}
}

func TestHostJournalRequiresAttemptGroup(t *testing.T) {
	r, _, _ := journalFixture()
	r.GroupID = 0
	if _, err := identityJSON(r); err == nil {
		t.Fatal("accepted missing attempt group")
	}
	identity, err := json.Marshal(r)
	if err != nil {
		t.Fatal(err)
	}
	root := billing.RequestRecord{RequestID: r.RequestID, GroupID: 1, BundleID: r.BundleID, RequestedModel: r.RequestedModel, HostPlugin: "chat"}
	history := RequestHistory{Attempts: []RecordedAttempt{{ID: r.AttemptID, Identity: identity, State: "not_executed"}}}
	if _, err := projectRequest(root, UsageContext{}, history, nil, false, "", false); !errors.Is(err, ErrJournalConflict) {
		t.Fatal(err)
	}
}

func TestHostChainNoReplayAndCleanup(t *testing.T) {
	for _, evidence := range []execution.Evidence{execution.PossiblyExecuted, execution.Executed, execution.NotSent} {
		chain := &HostChain{Remaining: 6, More: true}
		result := execution.Result{Status: execution.Failed, Evidence: evidence, Failure: &execution.Failure{Class: execution.Transient}}
		if evidence == execution.NotSent {
			result.Usage = runnerUsage()
		}
		chain.observe(AttemptRecord{GroupID: 1}, result, true)
		if !chain.unsafe || !errors.Is(chain.begin(t.Context(), nil, billing.RequestRecord{HostPlugin: "chat"}), ErrJournalConflict) {
			t.Fatal("unsafe replay", evidence)
		}
	}
	r, j, _, plan, req := runnerFixture(t, &runnerProvider{run: func(execution.Request) execution.Result {
		return execution.Result{Status: execution.Failed, Evidence: execution.NotSent, Failure: &execution.Failure{Class: execution.Authentication}}
	}})
	req.HostPlugin = "chat"
	r.HostChain = &HostChain{Remaining: 6, More: true}
	if _, err := r.Run(t.Context(), plan, req, fakeSink{}, nil); !errors.Is(err, ErrNoCandidate) || !r.HostChain.Next || j.rootFinishes != 0 {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if err := r.HostChain.Close(ctx); err != nil || j.rootFinishes != 1 || j.completed {
		t.Fatal("lost exhausted prefix", err)
	}
}
