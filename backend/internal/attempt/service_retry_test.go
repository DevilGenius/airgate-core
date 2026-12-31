package attempt

import (
	"errors"
	"slices"
	"testing"
	"time"

	"github.com/DevilGenius/airgate-core/internal/billing"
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
			if report.NeedsReconciliation || report.Provisional || errors.Is(err, ErrPendingSettlement) {
				t.Fatalf("unmetered service failure flagged for reconciliation: %+v", report)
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
			// Earlier failures must neither suppress the sale nor charge twice.
			var history RequestHistory
			for i, record := range j.records {
				identity, err := identityJSON(record)
				if err != nil {
					t.Fatal(err)
				}
				c, err := prepareCompletion(record, resolver.observed[i], j.costs[i], nil)
				if err != nil || i < 2 && c.State != "not_executed" {
					t.Fatal("incorrect attempt journal", i, c.State, err)
				}
				history.Attempts = append(history.Attempts, RecordedAttempt{ID: record.AttemptID, State: c.State, Identity: identity, Outcome: c.Outcome, Cost: c.Cost})
			}
			root := billing.RequestRecord{GroupID: req.GroupID, RequestID: req.RequestID, BundleID: plan.BundleID, RequestedModel: plan.RequestedModel,
				ChargePriceKey: plan.ChargePriceKey(), SellRate: "1", Policy: plan.Policy}
			post, err := projectRequest(root, UsageContext{}, history, j.delivered, true, "", false)
			if err != nil || post.State != "settled" || post.Settlement == nil || post.Settlement.Debit != "2.00000000" ||
				!slices.Equal(post.Settlement.Delivered, j.delivered) || post.Settlement.Actual["USD"] != "1/2" {
				t.Fatalf("incorrect fallback settlement: %+v %v", post, err)
			}
		}
	}
}

func TestPreSendTransientPinsAccountAndSpendsBudget(t *testing.T) {
	for _, tc := range []struct {
		name              string
		root, layer, want int
		success           bool
		phase             execution.FailurePhase
	}{
		{"success", 3, 3, 3, true, execution.PhaseHandshake},
		{"layer exhausted", 3, 2, 2, false, execution.PhaseSession},
		{"root exhausted", 2, 3, 2, false, execution.PhaseConnect},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var calls int
			r, j, resolver, plan, req := runnerFixture(t, &runnerProvider{run: func(a execution.Request) execution.Result {
				calls++
				if a.Account.ID != "1" || a.RefreshCredentials || a.Model != "first" {
					t.Fatalf("unexpected switch or refresh: account=%s model=%s refresh=%v", a.Account.ID, a.Model, a.RefreshCredentials)
				}
				if tc.success && calls == tc.want {
					return execution.Result{Status: execution.Completed, Evidence: execution.Executed, Usage: runnerUsage()}
				}
				return execution.Result{Status: execution.Failed, Evidence: execution.NotSent, Failure: &execution.Failure{Class: execution.Transient, Phase: tc.phase, Message: "provider-specific diagnostic"}}
			}})
			resolver.accounts = []execution.Account{{ID: "1", Type: "oauth"}, {ID: "2", Type: "oauth"}}
			plan.Candidates[0].LayerAttempts = tc.layer
			plan.Policy.MaxAttempts = tc.root
			r.TransientRetryDelay = time.Millisecond
			var report rm.Report
			_, err := r.Run(t.Context(), plan, req, fakeSink{}, &report)
			if (tc.success && err != nil) || (!tc.success && !errors.Is(err, ErrNoCandidate)) || j.completed != tc.success {
				t.Fatalf("completed=%v err=%v", j.completed, err)
			}
			if calls != tc.want || resolver.calls != 1 || len(j.records) != tc.want || report.Count() != tc.want || report.Last.Kind != "retry" {
				t.Fatalf("calls=%d selections=%d journal=%d report=%+v", calls, resolver.calls, len(j.records), report)
			}
			for i, record := range j.records {
				if record.AttemptID == "" || (i > 0 && record.AttemptID == j.records[i-1].AttemptID) {
					t.Fatal("missing or reused attempt ID")
				}
			}
			if len(resolver.observed) != len(j.delivered) || len(report.Errors)+len(j.delivered) != tc.want || report.Errors[0].Phase != string(tc.phase) {
				t.Fatal("incorrect pre-send health, billing or phase")
			}
		})
	}
}

func TestRetrySameAccountRequiresPhaseAndEvidence(t *testing.T) {
	r := execution.HTTPFailure(503, nil)
	r.Failure.Phase = execution.PhaseHandshake
	if retrySameAccount(r) {
		t.Fatal("possibly executed request pinned")
	}
	r.Evidence = execution.NotSent
	r.Failure.Message = "OAuth handshake failed"
	for _, phase := range []execution.FailurePhase{"", execution.PhaseSend, execution.PhaseResponse, execution.PhaseStream} {
		r.Failure.Phase = phase
		if retrySameAccount(r) {
			t.Fatalf("message or HTTP status overrode phase %q", phase)
		}
	}
	r.Failure.Phase = execution.PhaseHandshake
	r.Failure.Class = execution.RateLimited
	r.Failure.HTTPStatus = 429
	if retrySameAccount(r) {
		t.Fatal("rate limit treated as handshake")
	}
}

func TestOverloadThenHandshakeFailureHasNoMissingCharge(t *testing.T) {
	provider := &runnerProvider{run: func(req execution.Request) execution.Result {
		if req.Model == "first" {
			return execution.Result{Status: execution.Failed, Evidence: execution.PossiblyExecuted,
				Timing:  execution.Timing{WSDialMs: 1676, FirstEventMs: 2521},
				Failure: &execution.Failure{Class: execution.Transient, Scope: execution.ScopeModelFamily, Message: "server_is_overloaded"}}
		}
		return execution.Result{Status: execution.Failed, Evidence: execution.NotSent, Failure: &execution.Failure{Class: execution.Transient, Phase: execution.PhaseHandshake, Message: "connection negotiation failed"}}
	}}
	r, j, _, plan, req := runnerFixture(t, provider)
	var report rm.Report
	_, err := r.Run(t.Context(), plan, req, fakeSink{}, &report)
	if !errors.Is(err, ErrNoCandidate) || report.Count() != 3 || report.NeedsReconciliation || j.completed || len(j.delivered) != 0 {
		t.Fatalf("expected overload and two failed handshakes without a sale: %+v %v", report, err)
	}
	if len(report.Errors) != 3 || report.Errors[0].Evidence != "possibly_executed" || report.Errors[1].Evidence != "not_sent" || report.Errors[2].Evidence != "not_sent" {
		t.Fatalf("lost dispatch evidence: %+v", report.Errors)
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
