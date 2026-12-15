package attempt

import (
	"context"
	"errors"
	"slices"
	"testing"
	"time"

	"github.com/DevilGenius/airgate-core/internal/billing"
	"github.com/DevilGenius/airgate-core/internal/pricing"
	rm "github.com/DevilGenius/airgate-core/internal/requestmonitoring"
	"github.com/DevilGenius/airgate-core/internal/routingbundle"
	"github.com/DevilGenius/airgate-sdk/execution"
	"github.com/DevilGenius/airgate-sdk/metering"
	"github.com/DevilGenius/airgate-sdk/protocol"
)

type runnerValidation struct{}

func (v runnerValidation) ResolveBinding(routingbundle.Route, routingbundle.Model) (routingbundle.ExecutionProfile, metering.Scheme, error) {
	schema, err := v.MeterScheme("", 0)
	return routingbundle.ExecutionProfile{Signature: "fixture-contract", AccountType: "apikey"}, schema, err
}

func (runnerValidation) MeterScheme(string, int) (metering.Scheme, error) {
	return metering.Scheme{ID: "test", Version: 1, Dimensions: []string{"input"}}, nil
}

type runnerResolver struct {
	provider execution.Executor
	accounts []execution.Account
	calls    int
	observed []execution.Result
}

func (r *runnerResolver) Observe(_ context.Context, _ execution.Request, result execution.Result) {
	r.observed = append(r.observed, result)
}

func (r *runnerResolver) Select(_ context.Context, bindings []routingbundle.Binding, excluded []string) (Selection, error) {
	b := bindings[0]
	r.calls++
	req := testRequest()
	accounts := r.accounts
	if len(accounts) == 0 {
		accounts = []execution.Account{req.Account}
	}
	index := slices.IndexFunc(accounts, func(a execution.Account) bool { return !slices.Contains(excluded, a.ID) })
	if index < 0 {
		return Selection{}, ErrNoCandidate
	}
	req.Account = accounts[index]
	req.Account.Platform = b.Platform
	req.Protocol = b.Protocol
	return Selection{Executor: r.provider, Request: req}, nil
}

type runnerJournal struct {
	delivered     []string
	completed     bool
	rootFinishes  int
	records       []AttemptRecord
	checkpoints   []execution.Snapshot
	checkpointErr error
	costs         []*routingbundle.BaseCost
	err           error
}

func (j *runnerJournal) BeginRequest(context.Context, billing.RequestRecord) error { return j.err }
func (j *runnerJournal) FinishRequest(_ context.Context, _ billing.RequestRecord, delivered []string, completed bool, _ error) error {
	j.delivered = append([]string(nil), delivered...)
	j.completed = completed
	j.rootFinishes++
	return j.err
}

func (j *runnerJournal) Begin(_ context.Context, r AttemptRecord) error {
	j.records = append(j.records, r)
	return j.err
}
func (j *runnerJournal) Checkpoint(ctx context.Context, _ AttemptRecord, s execution.Snapshot) error {
	if ctx.Err() != nil {
		return ctx.Err()
	}
	j.checkpoints = append(j.checkpoints, s)
	return j.checkpointErr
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

func runnerFixture(t *testing.T, provider execution.Executor) (*Runner, *runnerJournal, *runnerResolver, routingbundle.Plan, RunRequest) {
	t.Helper()
	price := routingbundle.Price{Currency: "USD", Scheme: "test", Version: 1, Rates: []pricing.Rate{{Dimension: "input", Amount: "1", Per: "1"}}}
	backup := price
	backup.Rates = []pricing.Rate{{Dimension: "input", Amount: "0.25", Per: "1"}}
	c := routingbundle.Catalog{ID: 1,
		Models: []routingbundle.Model{{Key: "client", Enabled: true, Pricing: price}, {Key: "backup", Enabled: true, Pricing: backup}},
		Requests: []routingbundle.RequestModel{{Key: "client", Layers: []routingbundle.RouteLayer{
			{MaxAttempts: 3, Routes: []routingbundle.Route{{Key: "first", Pool: "default", Model: "client", Platform: "test", ExecutionTemplate: "api_key", UpstreamModel: "first", Protocol: "test-protocol"}}},
			{MaxAttempts: 2, Routes: []routingbundle.Route{{Key: "second", Pool: "default", Model: "backup", Platform: "test", ExecutionTemplate: "api_key", UpstreamModel: "second", Protocol: "test-protocol"}}},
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
	j := &runnerJournal{}
	resolver := &runnerResolver{provider: provider}
	r := &Runner{Controller: &Controller{Admission: fakeAdmission{&fakePermit{}}}, Journal: j, Resolver: resolver}
	return r, j, resolver, plan, RunRequest{RequestID: "root", GroupID: 1, Deadline: time.Now().Add(time.Minute), MaxAttempts: 3, MaxRepairs: 1}
}

func runnerUsage() *metering.Measurement {
	return &metering.Measurement{Scheme: "test", Version: 1, Complete: true, Items: []metering.Item{{Dimensions: map[string]string{"input": "2"}}}}
}

type emptyChainResolver struct{ *runnerResolver }

func (*emptyChainResolver) Select(context.Context, []routingbundle.Binding, []string) (Selection, error) {
	return Selection{}, ErrNoCandidate
}

func TestRunnerDistinguishesNoUpstreamFromBudgetExhaustion(t *testing.T) {
	for _, empty := range []bool{true, false} {
		provider := &runnerProvider{run: func(execution.Request) execution.Result {
			return execution.Result{Status: execution.Failed, Evidence: execution.Rejected, Failure: &execution.Failure{Class: execution.RateLimited, HTTPStatus: 429}}
		}}
		r, _, resolver, plan, req := runnerFixture(t, provider)
		if empty {
			r.Resolver = &emptyChainResolver{resolver}
		}
		req.MaxAttempts, req.MaxRepairs = 1, 0
		var report rm.Report
		_, err := r.Run(t.Context(), plan, req, fakeSink{}, &report)
		if !errors.Is(err, ErrNoCandidate) || report.NoUpstream != empty || (report.Count() == 0) != empty {
			t.Fatalf("empty=%t, report=%+v, err=%v", empty, report, err)
		}
	}
}

func TestEndpointParameterFallbackPreservesFinalRejection(t *testing.T) {
	for _, compatibleBackup := range []bool{false, true} {
		provider := &runnerProvider{run: func(req execution.Request) execution.Result {
			if req.Model == "second" && compatibleBackup {
				return execution.Result{Status: execution.Completed, Evidence: execution.Executed, Usage: runnerUsage()}
			}
			return execution.Result{Status: execution.Failed, Evidence: execution.NotSent, Failure: &execution.Failure{
				Class: execution.Unsupported, Scope: execution.ScopeEndpointParameter, Message: "unsupported max_output_tokens",
			}}
		}}
		r, journal, _, plan, req := runnerFixture(t, provider)
		result, err := r.Run(context.Background(), plan, req, fakeSink{}, nil)
		if len(journal.records) != 2 || journal.costs[0] != nil {
			t.Fatal("unexpected attempt count or cost for an unsent request")
		}
		if compatibleBackup {
			if err != nil || !journal.completed || len(journal.delivered) != 1 || journal.delivered[0] != journal.records[1].AttemptID {
				t.Fatal("compatible fallback not delivered", err)
			}
		} else if !errors.Is(err, ErrNoCandidate) || !UnsupportedParameter(result) || len(journal.delivered) != 0 {
			t.Fatal("lost endpoint rejection or charged an unsent request", result, err)
		}
	}
}

func TestRunnerFeedbackPrecedesSettlementAndDoesNotDelayFallback(t *testing.T) {
	provider := &runnerProvider{run: func(req execution.Request) execution.Result {
		if req.Model == "first" {
			return execution.Result{Status: execution.Failed, Evidence: execution.Rejected, Failure: &execution.Failure{Class: execution.RateLimited, RetryAfter: time.Hour}}
		}
		return execution.Result{Status: execution.Completed, Evidence: execution.Executed, Usage: runnerUsage()}
	}}
	r, _, resolver, plan, req := runnerFixture(t, provider)
	req.Deadline = time.Now().Add(2 * time.Second)
	if _, err := r.Run(t.Context(), plan, req, fakeSink{}, nil); err != nil || len(resolver.observed) != 2 || resolver.observed[0].Failure.Class != execution.RateLimited || resolver.observed[1].Status != execution.Completed {
		t.Fatal(err, resolver.observed)
	}
	for _, cancelled := range []bool{false, true} {
		ctx, cancel := context.WithCancel(t.Context())
		provider.run = func(execution.Request) execution.Result {
			if cancelled {
				cancel()
			}
			return execution.HTTPFailure(503, nil)
		}
		r, j, resolver, plan, req := runnerFixture(t, provider)
		_, err := r.Run(ctx, plan, req, fakeSink{}, nil)
		cancel()
		want, attempts := 2, 2 // one credential in each of the two layers
		if cancelled {
			want, attempts = 0, 1
		}
		if err == nil || len(j.records) != attempts || len(resolver.observed) != want {
			t.Fatalf("cancelled=%v err=%v attempts=%d observations=%v", cancelled, err, len(j.records), resolver.observed)
		}
	}
}

func TestRunnerRefreshIsOneFreshBudgetedAttempt(t *testing.T) {
	for _, budget := range []int{1, 2, 3} {
		var calls []execution.Request
		provider := &runnerProvider{run: func(req execution.Request) execution.Result {
			calls = append(calls, req)
			if req.Account.ID == "2" {
				return execution.Result{Status: execution.Completed, Evidence: execution.Executed, Usage: runnerUsage()}
			}
			failure := execution.HTTPFailure(401, nil)
			failure.Failure.Class, failure.Failure.Scope = execution.RefreshRequired, execution.ScopeAccount
			return failure
		}}
		r, journal, resolver, plan, req := runnerFixture(t, provider)
		req.MaxAttempts, req.MaxRepairs = budget, 0
		resolver.accounts = []execution.Account{{ID: "1", Type: "oauth"}, {ID: "2", Type: "oauth"}}
		_, err := r.Run(t.Context(), plan, req, fakeSink{}, nil)
		if (err == nil) != (budget == 3) || len(calls) != budget || len(journal.records) != budget {
			t.Fatalf("budget=%d calls=%d err=%v", budget, len(calls), err)
		}
		for i, call := range calls {
			if call.RefreshCredentials != (i == 1) || (call.Account.ID == "1") != (i < 2) || i > 0 && call.AttemptID == calls[i-1].AttemptID {
				t.Fatalf("unexpected attempt %d: %+v", i, call)
			}
		}
	}
}

func TestRunnerRotatesCredentialsWithinLayerWithoutChangingPlan(t *testing.T) {
	provider := &runnerProvider{run: func(req execution.Request) execution.Result {
		if req.Account.ID != "3" {
			return execution.HTTPFailure(429, nil)
		}
		return execution.Result{Status: execution.Completed, Evidence: execution.Executed, Usage: runnerUsage()}
	}}
	r, journal, resolver, plan, req := runnerFixture(t, provider)
	var report rm.Report
	for _, id := range []string{"1", "2", "3"} {
		resolver.accounts = append(resolver.accounts, execution.Account{ID: id, Type: "oauth", Credentials: map[string]string{"plan_type": "team"}})
	}
	if _, err := r.Run(t.Context(), plan, req, fakeSink{}, &report); err != nil || !journal.completed || len(journal.records) != 3 {
		t.Fatal(err, journal.records)
	}
	if !report.Started || report.Count() != 3 || report.FailureClass != "" || report.Blocked != 0 {
		t.Fatalf("report: %+v", report)
	}
	for i, record := range journal.records {
		a := report.Last
		if i < len(report.Prior) {
			a = report.Prior[i]
		}
		if a.ID != record.AttemptID || a.Completed != (i == 2) || a.Kind == "repair" || (i < 2 && a.HTTPStatus != 429) {
			t.Fatalf("dispatch %d: %+v", i, a)
		}
		if record.AccountID != resolver.accounts[i].ID || record.ExecutionModel != "first" {
			t.Fatalf("attempt %d unexpectedly reused a credential or changed layers: %+v", i+1, record)
		}
	}
}

func TestRunnerFallbackKeepsChargeIdentity(t *testing.T) {
	p := &runnerProvider{run: func(r execution.Request) execution.Result {
		if r.Model == "first" {
			return execution.Result{Status: execution.Failed, Evidence: execution.Rejected, Failure: &execution.Failure{Class: execution.ContextExceeded}}.WithUpstreamError([]byte(`{"status":400,"error":{"type":"invalid_request_error","message":"input too long"}}`))
		}
		return execution.Result{Status: execution.Completed, Evidence: execution.Executed, Usage: runnerUsage()}
	}}
	r, j, _, plan, req := runnerFixture(t, p)
	var report rm.Report
	if _, err := r.Run(context.Background(), plan, req, fakeSink{}, &report); err != nil {
		t.Fatal(err)
	}
	if report.FailureClass != "" || len(report.Errors) != 1 || report.Errors[0].Attempt != 1 || report.Errors[0].Model != "first" || report.Errors[0].Message != "input too long" || report.Prior[0].HTTPStatus != 400 || report.Last.HTTPStatus != 0 {
		t.Fatalf("retry lost or misattributed failure: %+v", report)
	}
	if len(j.records) != 2 || j.records[1].ExecutionModel != "second" || j.records[1].EffectiveModel != "backup" || j.costs[1].Charge.Amount.RatString() != "2" || j.costs[1].Charge.PriceKey != "model:client" || j.costs[1].Actual.PriceKey != "model:backup" || j.costs[1].Actual.Amount.RatString() != "1/2" {
		t.Fatalf("fallback changed charge identity: %+v", j.records)
	}
	if j.records[0].AttemptID == j.records[1].AttemptID {
		t.Fatal("attempt identity reused")
	}
	if !j.completed || j.rootFinishes != 1 || len(j.delivered) != 1 || j.delivered[0] != j.records[1].AttemptID {
		t.Fatal("root settlement included replaced attempt")
	}
}

func TestRunnerRepairRetainsSelectionAndReleasesPermit(t *testing.T) {
	for _, usage := range []*metering.Measurement{runnerUsage(), nil} {
		testRunnerRepair(t, usage)
	}
}

func testRunnerRepair(t *testing.T, usage *metering.Measurement) {
	t.Helper()
	calls := 0
	p := &runnerProvider{run: func(r execution.Request) execution.Result {
		calls++
		if calls == 1 {
			return execution.Result{Status: execution.RepairRequired, Evidence: execution.Executed, Usage: usage, Continuation: &execution.Continuation{RequestID: r.RequestID, AccountID: r.Account.ID, Model: r.Model, AdapterVersion: r.AdapterVersion, Interface: r.Interface, Mode: protocol.Native, ExpiresAt: time.Now().Add(time.Minute)}}
		}
		return execution.Result{Status: execution.Completed, Evidence: execution.Executed, Usage: runnerUsage()}
	}}
	r, j, resolver, plan, req := runnerFixture(t, p)
	var report rm.Report
	if _, err := r.Run(context.Background(), plan, req, fakeSink{}, &report); err != nil {
		t.Fatal(err)
	}
	if report.Count() != 2 || report.Last.Kind != "repair" || report.Prior[0].Kind != "initial" {
		t.Fatalf("unexpected repair telemetry: %+v", report)
	}
	if resolver.calls != 1 || len(j.records) != 2 || j.records[0].RouteID != j.records[1].RouteID {
		t.Fatal("repair changed captured binding")
	}
	if r.Controller.Admission.(fakeAdmission).permit.calls != 2 {
		t.Fatal("repair did not release individual permits")
	}
	if !j.completed || j.rootFinishes != 1 || len(j.delivered) != 2 {
		t.Fatal("necessary repair missing from settlement")
	}
}

type gatedSink struct {
	fakeSink
	journal    *runnerJournal
	released   bool
	releaseErr error
}

func (s *gatedSink) ReleaseSuccess() error {
	s.released = s.journal.rootFinishes == 1 && s.journal.completed
	return s.releaseErr
}

type failingFinishJournal struct{ *runnerJournal }

func (j failingFinishJournal) FinishRequest(context.Context, billing.RequestRecord, []string, bool, error) error {
	return errors.New("commit failed")
}

type checkpointProvider struct{ fakeProvider }

func (p *checkpointProvider) Execute(ctx context.Context, _ execution.Request, sink execution.Sink) (execution.Result, error) {
	p.calls++
	r := execution.Result{Status: execution.Completed, Evidence: execution.Executed, Usage: runnerUsage()}
	if err := sink.Checkpoint(ctx, r.Snapshot(true)); err != nil {
		return r, err
	}
	err := sink.Emit(ctx, protocol.Output{Native: &protocol.RawChunk{Data: []byte("final")}})
	// Simulate a provider that loses the terminal and reuses its buffers.
	r.Usage.Items[0].Dimensions["input"] = "99"
	return execution.Result{}, err
}

type checkpointOutput struct {
	fakeSink
	journal *runnerJournal
	written bool
}

func (s *checkpointOutput) Emit(context.Context, protocol.Output) error {
	if len(s.journal.checkpoints) != 1 || !s.journal.checkpoints[0].Completed {
		return errors.New("output preceded checkpoint")
	}
	s.written = true
	return errors.New("write failed")
}

func TestRunnerCheckpointsBeforeDeliveryAndPreservesConfirmedFacts(t *testing.T) {
	for _, fail := range []bool{false, true} {
		provider := new(checkpointProvider)
		r, j, resolver, plan, req := runnerFixture(t, provider)
		if fail {
			j.checkpointErr = errors.New("journal unavailable")
		}
		sink := &checkpointOutput{journal: j}
		result, err := r.Run(t.Context(), plan, req, sink, nil)
		if err == nil || fail && !errors.Is(err, j.checkpointErr) || sink.written == fail || len(j.checkpoints) != 1 {
			t.Fatalf("fail=%t written=%t err=%v", fail, sink.written, err)
		}
		if invalid := result.Validate(); invalid != nil {
			t.Fatalf("invalid checkpoint result: %+v: %v", result, invalid)
		}
		if result.Evidence != execution.Executed || result.Usage == nil || len(j.costs) != 1 || j.costs[0] == nil || j.costs[0].Actual.Amount.RatString() != "2" {
			t.Fatalf("lost or double-counted usage: %+v costs=%v", result, j.costs)
		}
		if provider.calls != 1 || j.completed || len(j.delivered) != 0 || len(resolver.observed) != 0 {
			t.Fatal("false delivery, replay or credential feedback")
		}
	}
}

func TestRunnerPricesRecoveredUsageWithoutDeliveryOrReplay(t *testing.T) {
	writeErr := errors.New("downstream write failed")
	provider := &fakeProvider{result: execution.Result{Status: execution.Completed, Evidence: execution.Executed, Usage: runnerUsage()}, err: writeErr}
	r, journal, resolver, plan, req := runnerFixture(t, provider)
	result, err := r.Run(t.Context(), plan, req, fakeSink{}, nil)
	if !errors.Is(err, writeErr) || result.Usage == nil || len(journal.costs) != 1 || journal.costs[0] == nil || journal.costs[0].Actual.Amount.RatString() != "2" {
		t.Fatalf("lost metered attempt: result=%+v costs=%v err=%v", result, journal.costs, err)
	}
	if invalid := result.Validate(); invalid != nil {
		t.Fatalf("invalid delivery failure: %+v: %v", result, invalid)
	}
	if journal.completed || len(journal.delivered) != 0 || provider.calls != 1 || len(resolver.observed) != 0 {
		t.Fatal("delivery failure incorrectly authorized delivery, replay or health feedback")
	}
}

func TestRunnerReleasesSuccessOnlyAfterUsageCommit(t *testing.T) {
	for _, fail := range []bool{false, true} {
		provider := &runnerProvider{run: func(execution.Request) execution.Result {
			return execution.Result{Status: execution.Completed, Evidence: execution.Executed, Usage: runnerUsage()}
		}}
		r, j, _, plan, req := runnerFixture(t, provider)
		sink := &gatedSink{journal: j}
		if fail {
			r.Journal = failingFinishJournal{j}
		}
		var report rm.Report
		_, err := r.Run(t.Context(), plan, req, sink, &report)
		if (err != nil) != fail || sink.released == fail || report.NeedsReconciliation != fail {
			t.Fatal(err, sink.released, report.NeedsReconciliation)
		}
	}
}

func TestRunnerRecordsSuccessfulDeliveryEvenWhenUnpriceable(t *testing.T) {
	incomplete := runnerUsage()
	incomplete.Complete = false
	incomplete.Items = nil
	for _, u := range []*metering.Measurement{nil, incomplete} {
		calls := 0
		provider := &runnerProvider{run: func(execution.Request) execution.Result {
			calls++
			return execution.Result{Status: execution.Completed, Evidence: execution.Executed, Usage: u}
		}}
		r, j, _, plan, req := runnerFixture(t, provider)
		sink := &gatedSink{journal: j}
		var report rm.Report
		result, err := r.Run(t.Context(), plan, req, sink, &report)
		if !report.NeedsReconciliation || !errors.Is(err, ErrPendingSettlement) || !sink.released || result.Status != execution.Completed || calls != 1 || !j.completed || len(j.delivered) != 1 || j.delivered[0] != j.records[0].AttemptID || j.costs[0] != nil || j.records[0].Platform != "test" {
			t.Fatalf("lost delivery or replayed: %+v %v", j, err)
		}
	}
}

func TestRunnerReportsDeliveryFailureEvenWithPendingSettlement(t *testing.T) {
	provider := &runnerProvider{run: func(execution.Request) execution.Result {
		return execution.Result{Status: execution.Completed, Evidence: execution.Executed}
	}}
	r, j, _, plan, req := runnerFixture(t, provider)
	sink := &gatedSink{journal: j, releaseErr: errors.New("client disconnected")}
	_, err := r.Run(t.Context(), plan, req, sink, nil)
	if !errors.Is(err, ErrDelivery) || !errors.Is(err, sink.releaseErr) || !errors.Is(err, ErrPendingSettlement) || !sink.released || len(j.records) != 1 {
		t.Fatal("delivery failure was hidden or replayed", err, j)
	}
}

func TestRunnerPricesKnownQuantitiesWithoutReplay(t *testing.T) {
	u := runnerUsage()
	u.Complete = false
	calls := 0
	provider := &runnerProvider{run: func(execution.Request) execution.Result {
		calls++
		return execution.Result{Status: execution.Completed, Evidence: execution.Executed, Usage: u}
	}}
	r, j, _, plan, req := runnerFixture(t, provider)
	sink := &gatedSink{journal: j}
	var report rm.Report
	_, err := r.Run(t.Context(), plan, req, sink, &report)
	if err != nil || !report.Provisional || !sink.released || calls != 1 || len(j.costs) != 1 || j.costs[0] == nil || !j.costs[0].Charge.Provisional || j.costs[0].Charge.Amount.RatString() != "2" {
		t.Fatal(j, err)
	}
}

func TestRunnerJournalFailurePreventsSending(t *testing.T) {
	calls := 0
	p := &runnerProvider{run: func(execution.Request) execution.Result { calls++; return execution.Result{} }}
	r, j, _, plan, req := runnerFixture(t, p)
	j.err = errors.New("disk unavailable")
	if _, err := r.Run(context.Background(), plan, req, fakeSink{}, nil); err == nil || calls != 0 {
		t.Fatal("sent without durable attempt record")
	}
}

type revokeFirstAdmission struct{ fakeAdmission }

func (a revokeFirstAdmission) Acquire(ctx context.Context, request execution.Request) (context.Context, Permit, error) {
	if request.Model == "first" {
		return nil, nil, ErrNoCandidate
	}
	return a.fakeAdmission.Acquire(ctx, request)
}

func TestRunnerFallsBackWhenCredentialWasRevokedBeforeSend(t *testing.T) {
	provider := &runnerProvider{run: func(req execution.Request) execution.Result {
		if req.Model != "second" {
			t.Fatalf("sent to revoked path: %s", req.Model)
		}
		return execution.Result{Status: execution.Completed, Evidence: execution.Executed, Usage: runnerUsage()}
	}}
	runner, journal, _, plan, req := runnerFixture(t, provider)
	var report rm.Report
	runner.Controller.Admission = revokeFirstAdmission{fakeAdmission{&fakePermit{}}}
	if _, err := runner.Run(t.Context(), plan, req, fakeSink{}, &report); err != nil {
		t.Fatal(err)
	}
	if report.Blocked != 1 || report.Count() != 1 || report.EffectiveModel != "backup" {
		t.Fatalf("admission counted as Execute: %+v", report)
	}
	if len(journal.records) != 2 || journal.records[1].EffectiveModel != "backup" || len(journal.delivered) != 1 {
		t.Fatalf("unexpected fallback journal: %+v", journal.records)
	}
}
