package attempt

import (
	"encoding/json/v2"
	"errors"
	"math/big"
	"strings"
	"testing"
	"time"

	"github.com/DevilGenius/airgate-core/internal/pricing"
	"github.com/DevilGenius/airgate-core/internal/routingbundle"
	"github.com/DevilGenius/airgate-sdk/execution"
)

func journalFixture() (AttemptRecord, execution.Result, *routingbundle.BaseCost) {
	r := AttemptRecord{GroupID: 1, RequestID: "root", AttemptID: "one", BundleID: 1, RouteID: "target", RequestedModel: "original", EffectiveModel: "original", ExecutionModel: "fallback", AccountID: "1", Interface: testRequest().Interface}
	result := execution.Result{Status: execution.Completed, Evidence: execution.Executed, Usage: runnerUsage()}
	cost := &routingbundle.BaseCost{BundleID: 1, RouteID: "target", EffectiveModel: "original", Actual: pricing.Cost{PriceKey: "actual", Currency: "USD", Amount: big.NewRat(1, 3)}, Charge: pricing.Cost{PriceKey: "charge", Currency: "USD", Amount: big.NewRat(2, 7)}}
	return r, result, cost
}

func TestAttemptJournalPreservesExactCostsAndExcludesContinuation(t *testing.T) {
	r, result, cost := journalFixture()
	result.Continuation = &execution.Continuation{Payload: []byte("sensitive-state")}
	c, err := prepareCompletion(r, result, cost, nil)
	if err != nil || c.State != "priced" {
		t.Fatal(c, err)
	}
	if !strings.Contains(string(c.Cost), `"denominator":"3"`) || !strings.Contains(string(c.Cost), `"denominator":"7"`) {
		t.Fatal("precision lost", string(c.Cost))
	}
	if strings.Contains(string(c.Outcome), "Continuation") || strings.Contains(string(c.Outcome), "sensitive-state") {
		t.Fatal("opaque state persisted")
	}
	copy, err := prepareCompletion(r, result, cost, nil)
	if err != nil || copy.Digest != c.Digest {
		t.Fatal("completion digest unstable")
	}
}

func TestStoredAttemptFailureRoundTrip(t *testing.T) {
	const stored = `{"status":"failed","evidence":"rejected_before_execution","failure":{"Class":"rate_limited","Scope":"account","http_status":429,"RetryAfter":17000000001,"Message":"limited"}}`
	var outcome recordedOutcome
	if err := json.Unmarshal([]byte(stored), &outcome); err != nil {
		t.Fatal(err)
	}
	want := execution.Failure{Class: execution.RateLimited, Scope: execution.ScopeAccount, HTTPStatus: 429, RetryAfter: 17*time.Second + time.Nanosecond, Message: "limited"}
	if outcome.Failure == nil || *outcome.Failure != want {
		t.Fatalf("lost stored rejection: %+v", outcome.Failure)
	}
	r, _, _ := journalFixture()
	c, err := prepareCompletion(r, execution.Result{Status: outcome.Status, Evidence: outcome.Evidence, Failure: outcome.Failure}, nil, nil)
	if err != nil || !strings.Contains(string(c.Outcome), `"RetryAfter":17000000001`) {
		t.Fatalf("retry duration not persisted in nanoseconds: %s (%v)", c.Outcome, err)
	}
}

func TestUpstreamDiagnosticDoesNotAffectJournalOrReplay(t *testing.T) {
	record, _, _ := journalFixture()
	for _, status := range []int{400, 429, 500} {
		base := execution.HTTPFailure(status, nil)
		withBody := base.WithUpstreamError([]byte(`{"error":{"message":"private diagnostic"}}`))
		before, err := prepareCompletion(record, base, nil, nil)
		if err != nil {
			t.Fatal(err)
		}
		after, err := prepareCompletion(record, withBody, nil, nil)
		if err != nil || before.Digest != after.Digest || CanReplay(base, false) != CanReplay(withBody, false) || CanReplay(withBody, true) {
			t.Fatalf("status=%d: diagnostic changed the durable outcome or replay eligibility: %v", status, err)
		}
	}
}

func TestAttemptJournalRequiresEvidenceOfMissingBillingData(t *testing.T) {
	r, _, _ := journalFixture()
	for _, evidence := range []execution.Evidence{execution.NotSent, execution.Rejected, execution.Executed, execution.PossiblyExecuted} {
		c, err := prepareCompletion(r, execution.Result{Status: execution.Failed, Evidence: evidence}, nil, errors.New("failed"))
		if err != nil {
			t.Fatal(err)
		}
		want := "pending_reconciliation"
		if evidence != execution.Executed {
			want = "not_executed"
		}
		if c.State != want || c.Cost != nil {
			t.Fatal(evidence, c)
		}
	}
	for _, tc := range []struct {
		result execution.Result
		want   string
	}{
		{execution.Result{Status: execution.Failed, Evidence: execution.PossiblyExecuted, Timing: execution.Timing{FirstEventMs: 2521}}, "not_executed"},
		{execution.Result{Status: execution.Failed, Evidence: execution.PossiblyExecuted, Timing: execution.Timing{FirstTokenMs: 2521}}, "pending_reconciliation"},
		{execution.Result{Status: execution.Failed, Evidence: execution.PossiblyExecuted, Usage: runnerUsage()}, "pending_reconciliation"},
		{execution.Result{Status: execution.Completed, Evidence: execution.Executed}, "pending_reconciliation"},
	} {
		c, err := prepareCompletion(r, tc.result, nil, nil)
		if err != nil || c.State != tc.want {
			t.Fatalf("%+v: state=%s err=%v", tc.result, c.State, err)
		}
	}
}

func TestAttemptJournalRejectsCrossIdentityCost(t *testing.T) {
	r, result, cost := journalFixture()
	cost.EffectiveModel = "fallback"
	if _, err := prepareCompletion(r, result, cost, nil); err == nil {
		t.Fatal("fallback changed billed identity")
	}
	cost.EffectiveModel = r.EffectiveModel
	result.Usage.Complete = false
	if _, err := prepareCompletion(r, result, cost, nil); err == nil {
		t.Fatal("incomplete measurement accepted as final")
	}
	cost.Charge.Provisional = true
	cost.Actual.Provisional = true
	c, err := prepareCompletion(r, result, cost, nil)
	if err != nil || c.State != "pending_reconciliation" || !strings.Contains(string(c.Cost), `"provisional":true`) {
		t.Fatal(c, err)
	}
}
