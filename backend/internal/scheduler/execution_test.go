package scheduler

import (
	"errors"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/DevilGenius/airgate-core/internal/routegraph"

	"github.com/DevilGenius/airgate-core/ent/account"
	"github.com/DevilGenius/airgate-core/internal/monitoring"
	"github.com/DevilGenius/airgate-sdk/execution"
)

func TestOAuthFailureReportsWithoutCredentialVerdict(t *testing.T) {
	s := NewScheduler(nil, nil)
	recorder := &captureMonitorRecorder{}
	s.SetMonitorRecorder(recorder)
	cause := execution.OAuthRefreshError(401, []byte(`{"error":"invalid_grant","error_description":"Authorization expired","access_token":"private"}`), errors.New("refresh failed"))
	result := execution.OAuthFailure("credentials unavailable", cause)
	s.ObserveExecution(t.Context(), 12, "openai", "oauth", "wire", false, result)
	s.ObserveExecution(t.Context(), 13, "openai", "apikey", "wire", false, result)
	if len(recorder.events) != 1 || recorder.events[0].Message != "Authorization expired" || recorder.events[0].Detail["upstream_status"] != 401 || recorder.events[0].SubjectID != "12" {
		t.Fatalf("events: %+v", recorder.events)
	}
	if _, ok := ExecutionJudgment(result, "wire"); ok {
		t.Fatal("token refresh was classified as an upstream generation rejection")
	}
}

func TestUsageLimitMonitorUsesMessageWithoutChangingAccountReason(t *testing.T) {
	ctx := t.Context()
	db := openStateMachineTestDB(t, "usage_limit_monitor")
	s := NewScheduler(db, nil)
	recorder := &captureMonitorRecorder{}
	s.SetMonitorRecorder(recorder)
	a := createStateMachineAccount(ctx, db, "usage limit", false)
	failure := execution.HTTPFailure(429, nil).WithUpstreamError([]byte(`{"error":{"type":"usage_limit_reached","message":"The usage limit has been reached"}}`))
	failure.Failure.Scope = execution.ScopeAccount
	s.ObserveExecution(ctx, a.ID, a.Platform, a.Type, "wire", false, failure)
	if len(recorder.events) != 1 || recorder.events[0].Message != "The usage limit has been reached" || recorder.events[0].Detail["upstream_status"] != 429 {
		t.Fatalf("events: %+v", recorder.events)
	}
	if got := db.Account.GetX(ctx, a.ID).ErrorMsg; got != "rate_limited (HTTP 429)" {
		t.Fatalf("account reason changed: %q", got)
	}
}

func TestProviderPolicyIsIndependentOfDiagnosticAndReplay(t *testing.T) {
	ctx := t.Context()
	db := openStateMachineTestDB(t, "execution_provider_policy")
	s := NewScheduler(db, nil)
	s.state.onCriticalTransition = nil
	recorder := &captureMonitorRecorder{}
	s.SetMonitorRecorder(recorder)
	a := createStateMachineAccount(ctx, db, "policy", false)
	observe := func(r execution.Result) {
		if err := r.Validate(); err != nil {
			t.Fatal(err)
		}
		s.ObserveExecution(ctx, a.ID, a.Platform, a.Type, "model-a", false, r)
	}
	access := execution.HTTPFailure(400, nil).WithUpstreamError([]byte(`{"error":{"message":"account disabled"}}`))
	observe(access)
	if len(recorder.events) != 0 {
		t.Fatal("diagnostic changed an ordinary client error")
	}
	access.Failure.Class, access.Failure.Scope = execution.ModelAccessDenied, execution.ScopeModelFamily
	access.Failure.Backoff = &execution.Backoff{StepsMS: []int64{81000, 93000}}
	observe(access)
	if len(recorder.events) != 1 || recorder.events[0].Detail["retry_after_ms"] != int64(81000) || recorder.events[0].Detail["family"] != "model-a" || db.Account.GetX(ctx, a.ID).State != account.StateActive {
		t.Fatalf("family policy: %+v", recorder.events)
	}
	refresh := execution.HTTPFailure(401, nil)
	refresh.Failure.Class, refresh.Failure.Scope = execution.RefreshRequired, execution.ScopeAccount
	observe(refresh)
	if db.Account.GetX(ctx, a.ID).State != account.StateActive {
		t.Fatal("bearer rejection disabled account")
	}
	dead := execution.HTTPFailure(403, nil)
	dead.Failure.Class, dead.Failure.Scope = execution.AccountDisabled, execution.ScopeAccount
	observe(dead)
	if db.Account.GetX(ctx, a.ID).State != account.StateDisabled {
		t.Fatal("confirmed disablement ignored")
	}
}

func TestExecutionBackoffBlocksExistingRoutingPool(t *testing.T) {
	ctx := t.Context()
	db := openStateMachineTestDB(t, "execution_feedback")
	s := NewScheduler(db, nil)
	events := &recordingAccountStatusPublisher{}
	s.SetAccountEventPublisher(events)
	a := createStateMachineAccount(ctx, db, "upstream failure", false)
	pools := []RoutingPool{{Model: "wire", Accounts: []*routegraph.AccountNode{{Account: a}}}}
	selectOne := func() error {
		_, err := s.SelectRoutingPool(ctx, pools)
		return err
	}
	observe := func(result execution.Result) {
		s.ObserveExecution(ctx, a.ID, a.Platform, a.Type, "wire", false, result)
	}
	failure := execution.HTTPFailure(503, nil)
	failure.Failure.Message = "do not expose this upstream text"
	observe(failure)
	assertDBTransientObservedWithoutBackoff(t, db.Account.GetX(ctx, a.ID), account.StateActive)
	if err := selectOne(); err != nil {
		t.Fatal(err)
	}
	observe(execution.Result{Status: execution.Completed, Evidence: execution.Executed})
	observe(failure)
	assertDBTransientObservedWithoutBackoff(t, db.Account.GetX(ctx, a.ID), account.StateActive)
	observe(execution.HTTPFailure(400, nil))
	observe(failure)
	fresh := db.Account.GetX(ctx, a.ID)
	assertShortDBAvoidance(t, fresh, 2, 6*time.Second, 8*time.Second)
	if !strings.Contains(fresh.ErrorMsg, "503") || strings.Contains(fresh.ErrorMsg, "expose") || len(events.stateValues) != 1 || events.stateValues[0] != "degraded" {
		t.Fatal(fresh.ErrorMsg, events)
	}
	if err := selectOne(); !errors.Is(err, ErrNoAvailableAccount) {
		t.Fatalf("stale pool accepted degraded account: %v", err)
	}
	if err := s.CheckAuthorizedAccount(ctx, a, "wire", false); !errors.Is(err, ErrNoAvailableAccount) {
		t.Fatalf("admission accepted degraded account: %v", err)
	}
	observe(execution.Result{Status: execution.Completed, Evidence: execution.Executed})
	if err := selectOne(); !errors.Is(err, ErrNoAvailableAccount) {
		t.Fatalf("late successful response reopened the routing pool: %v", err)
	}
	if rate, n := s.CurrentRate(a.ID, "wire"); n != 5 || rate != .4 {
		t.Fatal(rate, n)
	}
}

func TestChainSeesOnlyCommittedDisableTransition(t *testing.T) {
	ctx := t.Context()
	db := openStateMachineTestDB(t, "chain_disable_feedback")
	s := NewScheduler(db, nil)
	s.state.onCriticalTransition = nil
	recorder := &captureMonitorRecorder{}
	s.SetMonitorRecorder(recorder)
	a := createStateMachineAccount(ctx, db, "chain account", false)
	for i, code := range []int{429, 401, 401} {
		var f monitoring.DispatchFeedback
		s.ObserveExecution(monitoring.WithDispatch(ctx, &f), a.ID, a.Platform, a.Type, "wire", false, execution.HTTPFailure(code, nil))
		if (i == 1) != !f.DisabledAt.IsZero() {
			t.Fatalf("observation %d: %+v", i, f)
		}
	}
	if len(recorder.events) != 0 {
		t.Fatalf("request observations leaked to background: %+v", recorder.events)
	}
}

func TestExecutionCredentialSignals(t *testing.T) {
	ctx := t.Context()
	db := openStateMachineTestDB(t, "execution_statuses")
	s := NewScheduler(db, nil)
	s.state.onCriticalTransition = nil
	publisher := &recordingAccountStatusPublisher{}
	s.SetAccountEventPublisher(publisher)
	for _, code := range []int{401, 403, 429, 502} {
		a := createStateMachineAccount(ctx, db, http.StatusText(code), true)
		result := execution.HTTPFailure(code, http.Header{"Retry-After": {"13"}})
		result.Evidence = execution.NotSent // failed WebSocket upgrade
		observe := func() { s.ObserveExecution(ctx, a.ID, a.Platform, a.Type, "wire", true, result) }
		observe()
		switch code {
		case 401:
			if got := db.Account.GetX(ctx, a.ID).State; got != account.StateDisabled {
				t.Fatal(got)
			}
		case 403, 502:
			assertDBTransientObservedWithoutBackoff(t, db.Account.GetX(ctx, a.ID), account.StateActive)
			observe()
			assertShortDBAvoidance(t, db.Account.GetX(ctx, a.ID), 2, 6*time.Second, 8*time.Second)
		case 429:
			if len(publisher.cooldownAccountIDs) != 1 || publisher.cooldownAccountIDs[0] != a.ID || db.Account.GetX(ctx, a.ID).State != account.StateActive {
				t.Fatal("missing isolated model cooldown")
			}
			result.Failure.Scope = execution.ScopeAccount
			observe()
			fresh := db.Account.GetX(ctx, a.ID)
			if fresh.State != account.StateRateLimited || fresh.StateUntil == nil || time.Until(*fresh.StateUntil) < 11*time.Second || time.Until(*fresh.StateUntil) > 13*time.Second {
				t.Fatal(fresh.State, fresh.StateUntil)
			}
		}
	}
	a := createStateMachineAccount(ctx, db, "model overload", false)
	s.SetFamilyTransientBackoffPolicy(FamilyTransientBackoffPolicy{Seconds: 9})
	overloaded := execution.HTTPFailure(502, nil)
	overloaded.Failure.Scope = execution.ScopeModelFamily
	s.ObserveExecution(ctx, a.ID, a.Platform, a.Type, "wire", false, overloaded)
	if len(publisher.cooldownAccountIDs) != 2 || publisher.cooldownAccountIDs[1] != a.ID || db.Account.GetX(ctx, a.ID).State != account.StateActive {
		t.Fatal("family overload did not follow configured cooldown")
	}
	quota := execution.HTTPFailure(403, nil)
	quota.Failure.Class = execution.QuotaExhausted
	s.ObserveExecution(ctx, a.ID, a.Platform, a.Type, "wire", false, quota)
	if db.Account.GetX(ctx, a.ID).State != account.StateDisabled {
		t.Fatal("explicit quota exhaustion was treated as ordinary 403")
	}
	for _, result := range []execution.Result{
		{Status: execution.Failed, Evidence: execution.NotSent, Failure: &execution.Failure{Class: execution.Authentication}},
		{Status: execution.Failed, Evidence: execution.NotSent, Failure: &execution.Failure{Class: execution.Transient}},
		{Status: execution.Failed, Evidence: execution.Rejected, Failure: &execution.Failure{Class: execution.Unsupported, Scope: execution.ScopeEndpointParameter}},
		{Status: execution.RepairRequired, Evidence: execution.Executed, Continuation: &execution.Continuation{}},
	} {
		if _, ok := ExecutionJudgment(result, "wire"); ok {
			t.Fatal("unexpected credential verdict", result)
		}
	}
}
