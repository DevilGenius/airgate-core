package scheduler

import (
	"context"
	"net/http"
	"strconv"

	"github.com/DevilGenius/airgate-sdk/execution"
	sdk "github.com/DevilGenius/airgate-sdk/sdkgo"
)

// ObserveExecution runs once per validated physical result, independent of
// replay eligibility, priceability and the final outcome of the root request.
func (s *Scheduler) ObserveExecution(ctx context.Context, accountID int, platform, model string, isPool bool, result execution.Result) {
	j, ok := ExecutionJudgment(result, ModelFamily(platform, model))
	if !ok {
		return
	}
	j.IsPool = isPool
	s.observeJudgment(ctx, accountID, model, j)
}

// ExecutionJudgment classifies a validated execution for health reporting, not replay.
func ExecutionJudgment(result execution.Result, family string) (Judgment, bool) {
	j := Judgment{Family: family, Kind: sdk.OutcomeClientError}
	if result.Status == execution.Completed && result.Evidence == execution.Executed {
		j.Kind = sdk.OutcomeSuccess
		return j, true
	}
	f := result.Failure
	if result.Status != execution.Failed || f == nil || f.Scope == execution.ScopeEndpointParameter {
		return Judgment{}, false
	}
	// A rejected HTTP upgrade is a real upstream observation even though
	// generation was never sent. Local validation and admission are not.
	if result.Evidence == execution.NotSent && f.HTTPStatus < 400 {
		return Judgment{}, false
	}
	j.UpstreamStatus = f.HTTPStatus
	// Raw provider error strings may contain request data. Persist only facts.
	j.Reason = string(f.Class)
	if f.HTTPStatus != 0 {
		j.Reason += " (HTTP " + strconv.Itoa(f.HTTPStatus) + ")"
	}
	switch f.Class {
	case execution.Authentication:
		j.Kind = sdk.OutcomeAccountUnavailable
		if f.HTTPStatus == http.StatusUnauthorized {
			j.Kind = sdk.OutcomeAccountDead
		}
	case execution.QuotaExhausted:
		j.Kind = sdk.OutcomeAccountQuotaExhausted
	case execution.RateLimited:
		j.Kind, j.RetryAfter = sdk.OutcomeAccountRateLimited, f.RetryAfter
		if f.Scope == execution.ScopeAccount {
			j.Family = ""
		}
	case execution.Transient:
		j.Kind = sdk.OutcomeUpstreamTransient
		if f.Scope == execution.ScopeModelFamily {
			j.Kind = sdk.OutcomeFamilyTransient
		}
	}
	return j, true
}

// Both diagnostics and admitted executions report health without touching RPM:
// diagnostics never reserve it, and execution permits already own the refund.
func (s *Scheduler) observeJudgment(ctx context.Context, accountID int, model string, j Judgment) {
	if s == nil || accountID <= 0 {
		return
	}
	s.modelSuccessRate.record(accountID, model, classifyModelResult(j.Kind, j.UpstreamStatus, j.Reason))
	if s.state == nil || s.state.db == nil {
		return
	}
	feedbackCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), dbTimeout)
	defer cancel()
	s.state.Apply(feedbackCtx, accountID, j)
}
