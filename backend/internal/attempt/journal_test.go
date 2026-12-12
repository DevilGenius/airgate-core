package attempt

import (
	"errors"
	"math/big"
	"strings"
	"testing"

	"github.com/DevilGenius/airgate-core/internal/pricing"
	"github.com/DevilGenius/airgate-core/internal/routingbundle"
	"github.com/DevilGenius/airgate-sdk/execution"
)

func journalFixture() (AttemptRecord, execution.Result, *routingbundle.BaseCost) {
	r := AttemptRecord{RequestID: "root", AttemptID: "one", BundleID: 1, TargetKey: "target", RequestedModel: "original", EffectiveModel: "original", ExecutionModel: "fallback", AccountID: "1", Interface: testRequest().Interface}
	result := execution.Result{Status: execution.Completed, Evidence: execution.Executed, Usage: runnerUsage()}
	cost := &routingbundle.BaseCost{BundleID: 1, TargetKey: "target", EffectiveModel: "original", Actual: pricing.Cost{PriceKey: "actual", Currency: "USD", Amount: big.NewRat(1, 3)}, Charge: pricing.Cost{PriceKey: "charge", Currency: "USD", Amount: big.NewRat(2, 7)}}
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

func TestAttemptJournalUnknownConsumptionIsNotFree(t *testing.T) {
	r, _, _ := journalFixture()
	for _, evidence := range []execution.Evidence{execution.NotSent, execution.Rejected, execution.Executed, execution.PossiblyExecuted} {
		c, err := prepareCompletion(r, execution.Result{Status: execution.Failed, Evidence: evidence}, nil, errors.New("failed"))
		if err != nil {
			t.Fatal(err)
		}
		want := "pending_reconciliation"
		if evidence == execution.NotSent || evidence == execution.Rejected {
			want = "not_executed"
		}
		if c.State != want || c.Cost != nil {
			t.Fatal(evidence, c)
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
