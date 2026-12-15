package attempt

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/DevilGenius/airgate-sdk/execution"
	"github.com/DevilGenius/airgate-sdk/protocol"
)

type fakePermit struct {
	calls    int
	evidence execution.Evidence
}

func (p *fakePermit) Finish(e execution.Evidence) { p.calls++; p.evidence = e }

type fakeAdmission struct{ permit *fakePermit }

func (a fakeAdmission) Acquire(ctx context.Context, _ execution.Request) (context.Context, Permit, error) {
	return ctx, a.permit, nil
}

type fakeProvider struct {
	checkpoint *execution.Snapshot
	result     execution.Result
	err        error
	calls      int
	output     *protocol.Output
	retained   execution.Sink
}

func (p *fakeProvider) Describe(context.Context) (execution.Description, error) {
	return execution.Description{}, nil
}
func (p *fakeProvider) Execute(ctx context.Context, _ execution.Request, sink execution.Sink) (execution.Result, error) {
	p.calls++
	p.retained = sink
	if p.checkpoint != nil {
		if err := sink.Checkpoint(ctx, *p.checkpoint); err != nil {
			return p.result, err
		}
	}
	if p.output != nil {
		_ = sink.Emit(ctx, *p.output)
	}
	return p.result, p.err
}

type committedSink struct{ fakeSink }

func (committedSink) Committed() bool { return true }

func TestCommittedContinuationRequiresCorePermission(t *testing.T) {
	req := testRequest()
	provider := &fakeProvider{result: execution.Result{Status: execution.Completed, Evidence: execution.Executed}}
	permit := &fakePermit{}
	c := Controller{Admission: fakeAdmission{permit}}
	if _, err := c.Execute(context.Background(), provider, req, committedSink{}, Control{RemainingRepairs: 1, AllowCommittedContinuation: true}); err == nil {
		t.Fatal("ordinary attempt after commit accepted")
	}
	req.Continuation = &execution.Continuation{RequestID: req.RequestID, AccountID: req.Account.ID, Model: req.Model, Interface: req.Interface, Mode: protocol.Native, AdapterVersion: req.AdapterVersion, ExpiresAt: time.Now().Add(time.Minute)}
	for _, control := range []Control{{RemainingRepairs: 1}, {AllowCommittedContinuation: true}} {
		if _, err := c.Execute(context.Background(), provider, req, committedSink{}, control); err == nil {
			t.Fatal("unauthorized repair accepted")
		}
	}
	if provider.calls != 0 {
		t.Fatal("invalid attempt reached provider")
	}
	if _, err := c.Execute(context.Background(), provider, req, committedSink{}, Control{RemainingRepairs: 1, AllowCommittedContinuation: true}); err != nil {
		t.Fatal(err)
	}
	req.Continuation.Mode = protocol.Semantic
	if _, err := c.Execute(context.Background(), provider, req, committedSink{}, Control{RemainingRepairs: 1, AllowCommittedContinuation: true}); err == nil {
		t.Fatal("cross-representation continuation accepted")
	}
	req.Continuation.Mode = protocol.Native
	req.Continuation.Transport = "different"
	if _, err := c.Execute(context.Background(), provider, req, committedSink{}, Control{RemainingRepairs: 1, AllowCommittedContinuation: true}); err == nil {
		t.Fatal("cross-interface continuation accepted")
	}
}

func TestOutputUsesAttemptCancellation(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	guard := &outputGuard{ctx: ctx, sink: fakeSink{}, mode: protocol.Native}
	cancel()
	if err := guard.Emit(context.Background(), protocol.Output{Native: &protocol.RawChunk{}}); !errors.Is(err, context.Canceled) {
		t.Fatalf("provider context bypassed cancellation: %v", err)
	}
	if guard.emitted {
		t.Fatal("canceled output reached client sink")
	}
}

func TestOutputModeAndLifetimeAreEnforced(t *testing.T) {
	provider := &fakeProvider{result: execution.Result{Status: execution.Completed, Evidence: execution.Executed}, output: &protocol.Output{Semantic: &protocol.EventBatch{}}}
	permit := &fakePermit{}
	c := Controller{Admission: fakeAdmission{permit}}
	if _, err := c.Execute(context.Background(), provider, testRequest(), fakeSink{}, Control{}); err == nil {
		t.Fatal("ignored mode violation accepted")
	}
	if permit.evidence != execution.PossiblyExecuted {
		t.Fatal("invalid result refunded RPM")
	}
	if err := provider.retained.Emit(context.Background(), protocol.Output{Native: &protocol.RawChunk{}}); err == nil {
		t.Fatal("late output accepted")
	}
}

func TestMalformedSemanticOutputNeverReachesSink(t *testing.T) {
	req := testRequest()
	req.Input = protocol.Input{Semantic: &protocol.Request{}}
	provider := &fakeProvider{result: execution.Result{Status: execution.Completed, Evidence: execution.Executed}, output: &protocol.Output{Semantic: &protocol.EventBatch{Events: []protocol.Event{{Kind: protocol.ContentDelta, ItemID: "m", Delta: &protocol.Delta{Kind: protocol.SignatureDelta}}}}}}
	permit := &fakePermit{}
	c := Controller{Admission: fakeAdmission{permit}}
	if _, err := c.Execute(context.Background(), provider, req, fakeSink{}, Control{}); err == nil {
		t.Fatal("unsigned-origin signature delta accepted")
	}
	if permit.evidence != execution.PossiblyExecuted {
		t.Fatal("invalid output refunded RPM")
	}
}

type fakeSink struct{}

func (fakeSink) Emit(context.Context, protocol.Output) error { return nil }
func (fakeSink) Committed() bool                             { return false }

func TestControllerErrorsReturnValidResults(t *testing.T) {
	writeErr := errors.New("downstream write failed")
	progress := &execution.Snapshot{Usage: runnerUsage()}
	progress.Usage.Complete = false
	progress.Usage.Items[0].Dimensions["input"] = "1"
	for _, tc := range []struct {
		name   string
		result execution.Result
		err    error
	}{
		{"completed with delivery error", execution.Result{Status: execution.Completed, Evidence: execution.Executed}, writeErr},
		{"repair with delivery error", execution.Result{Status: execution.RepairRequired, Evidence: execution.Executed, Continuation: &execution.Continuation{}}, writeErr},
		{"invalid completion", execution.Result{Status: execution.Completed, Evidence: execution.PossiblyExecuted}, nil},
		{"repair without continuation", execution.Result{Status: execution.RepairRequired, Evidence: execution.Executed}, nil},
		{"invalid failure", execution.Result{Status: execution.Failed, Evidence: execution.Executed, Failure: &execution.Failure{Class: execution.RefreshRequired}}, nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			tc.result.Usage = runnerUsage()
			tc.result.Timing.FirstEventMs = 17
			provider := &fakeProvider{checkpoint: progress, result: tc.result, err: tc.err}
			permit := new(fakePermit)
			c := Controller{Admission: fakeAdmission{permit}}
			got, err := c.Execute(t.Context(), provider, testRequest(), fakeSink{}, Control{})
			if err == nil || tc.err != nil && !errors.Is(err, tc.err) {
				t.Fatalf("lost execution or validation error: %v", err)
			}
			if invalid := got.Validate(); invalid != nil {
				t.Fatalf("invalid error result: %+v: %v", got, invalid)
			}
			if got.Status != execution.Failed || got.Evidence != execution.PossiblyExecuted || got.Failure == nil || got.Continuation != nil || CanReplay(got, false) {
				t.Fatalf("unsafe error result: %+v", got)
			}
			if got.Usage == nil || !got.Usage.Complete || got.Usage.Items[0].Dimensions["input"] != "2" || got.Timing != tc.result.Timing {
				t.Fatalf("lost terminal counters or timing: %+v", got)
			}
			if permit.calls != 1 || permit.evidence != execution.PossiblyExecuted {
				t.Fatalf("unexpected permit release: %+v", permit)
			}
		})
	}
}

func TestAttemptReleasesWithoutHiddenRetry(t *testing.T) {
	for _, transportError := range []bool{false, true} {
		permit := &fakePermit{}
		c := Controller{Admission: fakeAdmission{permit}}
		provider := &fakeProvider{result: execution.Result{Status: execution.Failed, Evidence: execution.NotSent, Failure: &execution.Failure{Class: execution.Transient}}}
		if transportError {
			provider.err = errors.New("connection lost")
		}
		req := testRequest()
		_, err := c.Execute(context.Background(), provider, req, fakeSink{}, Control{})
		if (err != nil) != transportError {
			t.Fatal(err)
		}
		if permit.calls != 1 || provider.calls != 1 {
			t.Fatalf("release=%d calls=%d", permit.calls, provider.calls)
		}
		want := execution.NotSent
		if transportError {
			want = execution.PossiblyExecuted
		}
		if permit.evidence != want {
			t.Fatalf("got %s want %s", permit.evidence, want)
		}
	}
}

func testRequest() execution.Request {
	return execution.Request{RequestID: "root", AttemptID: "a1", AdapterVersion: "1", Account: execution.Account{ID: "account", Platform: "test"}, Model: "m", Interface: protocol.Interface{Protocol: "test-protocol", Operation: "generate", Transport: "http"}, Input: protocol.Input{Native: &protocol.RawRequest{Body: []byte(`{}`)}}, Deadline: time.Now().Add(time.Minute)}
}

func TestReplayRequiresEvidenceAndNoCommit(t *testing.T) {
	r := execution.Result{Status: execution.Failed, Evidence: execution.PossiblyExecuted, Failure: &execution.Failure{Class: execution.Transient}}
	if CanReplay(r, false) {
		t.Fatal("uncertain upstream replayed")
	}
	r.Evidence = execution.Rejected
	if !CanReplay(r, false) || CanReplay(r, true) {
		t.Fatal("commit boundary ignored")
	}
}
