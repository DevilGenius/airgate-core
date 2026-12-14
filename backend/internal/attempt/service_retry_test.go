package attempt

import (
	"errors"
	"slices"
	"testing"
	"time"

	"github.com/DevilGenius/airgate-core/internal/billing"
	"github.com/DevilGenius/airgate-core/internal/pricing"
	rm "github.com/DevilGenius/airgate-core/internal/requestmonitoring"
	"github.com/DevilGenius/airgate-sdk/execution"
	"github.com/DevilGenius/airgate-sdk/protocol"
)

func TestServiceFailureFollowsRouteBudgets(t *testing.T) {
	for _, status := range []int{0, 500, 502, 503, 504} {
		failure := execution.HTTPFailure(status, nil)
		if status == 0 {
			// In-band server_is_overloaded: no HTTP error status, no output.
			failure = execution.Result{Status: execution.Failed, Evidence: execution.PossiblyExecuted,
				Timing:  execution.Timing{FirstEventMs: 100},
				Failure: &execution.Failure{Class: execution.Transient, Scope: execution.ScopeModelFamily}}
		}
		for _, budget := range []int{2, 3} {
			provider := &runnerProvider{run: func(req execution.Request) execution.Result {
				if req.Model == "first" {
					return failure
				}
				return execution.Result{Status: execution.Completed, Evidence: execution.Executed, Usage: runnerUsage()}
			}}
			r, j, resolver, plan, req := runnerFixture(t, provider)
			plan.Policy.MaxAttempts = budget
			plan.Candidates[0].LayerAttempts = 2
			resolver.accounts = []execution.Account{{ID: "1"}, {ID: "2"}, {ID: "3"}}
			var report rm.Report
			_, err := r.Run(t.Context(), plan, req, fakeSink{}, &report)
			if len(j.records) != budget || report.Count() != budget || len(report.Errors) != 2 || report.Last.Kind != "retry" {
				t.Fatalf("status=%d budget=%d: records=%+v report=%+v err=%v", status, budget, j.records, report, err)
			}
			for i, diagnostic := range report.Errors {
				if diagnostic.Evidence != string(execution.PossiblyExecuted) || j.records[i].AccountID != resolver.accounts[i].ID || j.records[i].Layer != 0 {
					t.Fatalf("lost evidence or did not rotate accounts: %+v %+v", diagnostic, j.records)
				}
			}
			if budget == 2 {
				if !errors.Is(err, ErrNoCandidate) || j.completed || len(j.delivered) != 0 {
					t.Fatal("exhausted budget delivered or charged", err, j)
				}
				continue
			}
			if err != nil || !j.completed || j.records[2].Layer != 1 || !slices.Equal(j.delivered, []string{j.records[2].AttemptID}) {
				t.Fatal("did not deliver only the fallback", err, j)
			}
			// Exercise the durable projection too: a pending earlier attempt must
			// not suppress the sale or cause a second charge for the same request.
			var history RequestHistory
			for i, record := range j.records {
				identity, err := identityJSON(record)
				if err != nil {
					t.Fatal(err)
				}
				var cause error
				if i < 2 {
					cause = pricing.ErrIncompleteUsage
				}
				c, err := prepareCompletion(record, resolver.observed[i], j.costs[i], cause)
				if err != nil || i < 2 && c.State != "pending_reconciliation" {
					t.Fatal("incorrect attempt journal", i, c.State, err)
				}
				history.Attempts = append(history.Attempts, RecordedAttempt{ID: record.AttemptID, State: c.State, Identity: identity, Outcome: c.Outcome, Cost: c.Cost})
			}
			root := billing.RequestRecord{RequestID: req.RequestID, BundleID: plan.BundleID, RequestedModel: plan.RequestedModel,
				ChargePriceKey: plan.ChargePriceKey(), SellRate: "1", Policy: plan.Policy}
			post, err := projectRequest(root, UsageContext{}, history, j.delivered, true, "", false)
			if err != nil || post.State != "settled" || post.Settlement == nil || post.Settlement.Debit != "2.00000000" ||
				!slices.Equal(post.Settlement.Delivered, j.delivered) || post.Settlement.Actual["USD"] != "1/2" {
				t.Fatalf("incorrect fallback settlement: %+v %v", post, err)
			}
		}
	}
}

func TestServiceFailureReplayBoundaries(t *testing.T) {
	failure := execution.HTTPFailure(503, nil)
	if CanReplay(failure, true) {
		t.Fatal("replayed after commitment")
	}
	metered, generated, executed := failure, failure, failure
	metered.Usage = runnerUsage()
	generated.Timing.FirstTokenMs = 1
	executed.Evidence = execution.Executed
	for _, result := range []execution.Result{metered, generated, executed, execution.HTTPFailure(501, nil),
		{Status: execution.Failed, Evidence: execution.PossiblyExecuted, Failure: &execution.Failure{Class: execution.Transient, Message: "502"}},
	} {
		provider := &fakeProvider{result: result}
		r, _, _, plan, req := runnerFixture(t, provider)
		if _, err := r.Run(t.Context(), plan, req, fakeSink{}, nil); err == nil || provider.calls != 1 {
			t.Fatalf("unexpected replay: %+v calls=%d err=%v", result, provider.calls, err)
		}
	}
	provider := &fakeProvider{result: failure, err: errors.New("transport failed")}
	r, _, _, plan, req := runnerFixture(t, provider)
	if _, err := r.Run(t.Context(), plan, req, fakeSink{}, nil); !errors.Is(err, provider.err) || provider.calls != 1 {
		t.Fatal("executor error replayed", err, provider.calls)
	}
}

func TestServiceFailureDuringRepairNeverRestartsGeneration(t *testing.T) {
	provider := &runnerProvider{run: func(req execution.Request) execution.Result {
		if req.Continuation != nil {
			return execution.HTTPFailure(504, nil)
		}
		return execution.Result{Status: execution.RepairRequired, Evidence: execution.Executed, Usage: runnerUsage(),
			Continuation: &execution.Continuation{RequestID: req.RequestID, AccountID: req.Account.ID, AdapterVersion: req.AdapterVersion,
				Model: req.Model, Interface: req.Interface, Mode: protocol.Native, ExpiresAt: time.Now().Add(time.Minute)}}
	}}
	r, j, resolver, plan, req := runnerFixture(t, provider)
	if _, err := r.Run(t.Context(), plan, req, fakeSink{}, nil); err == nil || len(j.records) != 2 || resolver.calls != 1 {
		t.Fatal("failed continuation restarted generation", err, j.records)
	}
}
