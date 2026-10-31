package attempt

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/DevilGenius/airgate-core/internal/routingbundle"
	"github.com/DevilGenius/airgate-sdk/execution"
	"github.com/DevilGenius/airgate-sdk/metering"
	"github.com/DevilGenius/airgate-sdk/pricing"
	"github.com/DevilGenius/airgate-sdk/protocol"
)

type runnerValidation struct{}

func (runnerValidation) ResolveExecution(routingbundle.Target, routingbundle.Channel, routingbundle.Model, protocol.ID) (routingbundle.ExecutionProfile, error) {
	return routingbundle.ExecutionProfile{Signature: "fixture-contract"}, nil
}

func (runnerValidation) MeterScheme(string, int) (metering.Scheme, error) {
	return metering.Scheme{ID: "test", Version: 1, Dimensions: []string{"input"}}, nil
}
func (v runnerValidation) ValidateBinding(routingbundle.Target, routingbundle.Channel, routingbundle.Model, protocol.ID) (metering.Scheme, error) {
	return v.MeterScheme("", 0)
}

type runnerResolver struct {
	provider execution.Executor
	calls    int
}

func (r *runnerResolver) Select(_ context.Context, b routingbundle.Binding, excluded []string) (Selection, error) {
	r.calls++
	if len(excluded) != 0 {
		return Selection{}, ErrNoCandidate
	}
	req := testRequest()
	req.Account.Platform = b.Platform
	req.Protocol = b.Protocol
	return Selection{Executor: r.provider, Request: req}, nil
}

type runnerJournal struct {
	records []AttemptRecord
	costs   []*routingbundle.BaseCost
	err     error
}

func (j *runnerJournal) Begin(_ context.Context, r AttemptRecord) error {
	j.records = append(j.records, r)
	return j.err
}
func (j *runnerJournal) Finish(_ context.Context, _ AttemptRecord, _ execution.Result, cost *routingbundle.BaseCost, _ error) error {
	j.costs = append(j.costs, cost)
	return j.err
}

type runnerProvider struct {
	run func(execution.Request) execution.Result
}

func (*runnerProvider) Describe(context.Context) (execution.Description, error) {
	return execution.Description{}, nil
}
func (p *runnerProvider) Execute(_ context.Context, r execution.Request, _ execution.Sink) (execution.Result, error) {
	return p.run(r), nil
}

func runnerFixture(t *testing.T, provider execution.Executor) (*Runner, *runnerJournal, *runnerResolver, RunRequest) {
	t.Helper()
	c := routingbundle.Catalog{ID: 1,
		Prices:   []pricing.Spec{{Key: "p", Currency: "USD", Scheme: "test", Version: 1, Rates: []pricing.Rate{{Dimension: "input", Amount: "1", Per: "1"}}}},
		Models:   []routingbundle.Model{{Key: "client", Enabled: true, Requestable: true, ChargePrice: "p"}, {Key: "backup", Enabled: true, ChargePrice: "p"}},
		Channels: []routingbundle.Channel{{Key: "channel", Platform: "test", Enabled: true}},
		Targets: []routingbundle.Target{
			{Key: "first", Model: "client", Channel: "channel", UpstreamModel: "first", Protocol: "test-protocol", ActualPrice: "p", Enabled: true},
			{Key: "second", Model: "backup", Channel: "channel", UpstreamModel: "second", Protocol: "test-protocol", ActualPrice: "p", Enabled: true},
		},
		Groups: []routingbundle.Group{{ID: 1, AuthorizedTargets: []string{"first", "second"}, DSL: []byte(`{"version":2,"unmatched":"reject","rules":[{"id":"r","when":{"models":["client"]},"targets":[{"ref":"first","priority":2},{"ref":"second","priority":1}]}]}`)}},
	}
	s, err := routingbundle.Compile(c, runnerValidation{})
	if err != nil {
		t.Fatal(err)
	}
	runtime := &routingbundle.Runtime{}
	if err := runtime.Activate(1, s); err != nil {
		t.Fatal(err)
	}
	j := &runnerJournal{}
	resolver := &runnerResolver{provider: provider}
	r := &Runner{Runtime: runtime, Controller: &Controller{Admission: fakeAdmission{&fakePermit{}}}, Journal: j, Resolver: resolver}
	return r, j, resolver, RunRequest{RequestID: "root", GroupID: 1, Route: routingbundle.Request{Model: "client"}, Deadline: time.Now().Add(time.Minute), MaxAttempts: 3, MaxRepairs: 1}
}

func runnerUsage() *metering.Measurement {
	return &metering.Measurement{Scheme: "test", Version: 1, Complete: true, Items: []metering.Item{{Dimensions: map[string]string{"input": "2"}}}}
}

func TestRunnerFallbackKeepsChargeIdentity(t *testing.T) {
	p := &runnerProvider{run: func(r execution.Request) execution.Result {
		if r.Model == "first" {
			return execution.Result{Status: execution.Failed, Evidence: execution.Rejected, Failure: &execution.Failure{Class: execution.ContextExceeded}}
		}
		return execution.Result{Status: execution.Completed, Evidence: execution.Executed, Usage: runnerUsage()}
	}}
	r, j, _, req := runnerFixture(t, p)
	if _, err := r.Run(context.Background(), req, fakeSink{}); err != nil {
		t.Fatal(err)
	}
	if len(j.records) != 2 || j.records[1].ExecutionModel != "second" || j.records[1].EffectiveModel != "client" || j.costs[1].Charge.Amount.RatString() != "2" {
		t.Fatalf("fallback changed charge identity: %+v", j.records)
	}
	if j.records[0].AttemptID == j.records[1].AttemptID {
		t.Fatal("attempt identity reused")
	}
}

func TestRunnerRepairRetainsSelectionAndReleasesPermit(t *testing.T) {
	calls := 0
	p := &runnerProvider{run: func(r execution.Request) execution.Result {
		calls++
		if calls == 1 {
			return execution.Result{Status: execution.RepairRequired, Evidence: execution.Executed, Usage: runnerUsage(), Continuation: &execution.Continuation{RequestID: r.RequestID, AccountID: r.Account.ID, Model: r.Model, AdapterVersion: r.AdapterVersion, Interface: r.Interface, Mode: protocol.Native, ExpiresAt: time.Now().Add(time.Minute)}}
		}
		return execution.Result{Status: execution.Completed, Evidence: execution.Executed, Usage: runnerUsage()}
	}}
	r, j, resolver, req := runnerFixture(t, p)
	if _, err := r.Run(context.Background(), req, fakeSink{}); err != nil {
		t.Fatal(err)
	}
	if resolver.calls != 1 || len(j.records) != 2 || j.records[0].TargetKey != j.records[1].TargetKey {
		t.Fatal("repair changed captured binding")
	}
	if r.Controller.Admission.(fakeAdmission).permit.calls != 2 {
		t.Fatal("repair did not release individual permits")
	}
}

func TestRunnerJournalFailurePreventsSending(t *testing.T) {
	calls := 0
	p := &runnerProvider{run: func(execution.Request) execution.Result { calls++; return execution.Result{} }}
	r, j, _, req := runnerFixture(t, p)
	j.err = errors.New("disk unavailable")
	if _, err := r.Run(context.Background(), req, fakeSink{}); err == nil || calls != 0 {
		t.Fatal("sent without durable attempt record")
	}
}
