package account

import (
	"context"
	"encoding/json/v2"
	"errors"
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/DevilGenius/airgate-core/internal/app/monitor/traceredaction"
	"github.com/DevilGenius/airgate-core/internal/monitoring"
	"github.com/DevilGenius/airgate-core/internal/pkg/httperrors"
	"github.com/DevilGenius/airgate-sdk/execution"
)

// Only a Core-selected summary reaches the HTTP response. Never wrap a raw
// plugin error, upstream body, or credential in a public error.
type MaintenanceError struct {
	cause      error
	message    string
	diagnostic string // sanitized for monitoring, never used by Error()
	Warning    bool
}

func (e *MaintenanceError) Error() string { return e.message }
func (e *MaintenanceError) Unwrap() error { return e.cause }

func maintenanceWarning(class execution.FailureClass) bool {
	return class == execution.Transient || class == execution.RateLimited
}

func IsMaintenanceWarning(err error) bool {
	var issue *MaintenanceError
	return errors.As(err, &issue) && issue.Warning
}

func maintenanceResponse(body []byte) *execution.MaintenanceFailure {
	var response struct {
		Failure *execution.MaintenanceFailure `json:"failure"`
	}
	if json.Unmarshal(body, &response) != nil {
		return nil
	}
	return response.Failure
}

func safeDiagnostic(text string) string {
	text = traceredaction.SanitizeText(text)
	if r := []rune(text); len(r) > 500 {
		return string(r[:500]) + "…"
	}
	return text
}

func maintenanceProblem(m *execution.MaintenanceFailure) httperrors.Problem {
	body := m.Diagnostic
	if len(body) > execution.MaxUpstreamErrorBytes {
		body = nil
	}
	return httperrors.ParseProblem(m.Failure.HTTPStatus, body)
}

func maintenanceError(cause error, m *execution.MaintenanceFailure) *MaintenanceError {
	f := m.Failure
	p := maintenanceProblem(m)
	issue := &MaintenanceError{cause: cause, diagnostic: safeDiagnostic(p.Diagnostic()), Warning: maintenanceWarning(f.Class)}
	switch {
	case m.Reason == execution.MaintenanceNoUsage:
		issue.message = ErrUsageRefresh.Error() + "，请稍后重试"
	case m.Reason == execution.MaintenanceTimeout:
		issue.message = "上游请求超时，请稍后重试"
	case m.Reason == execution.MaintenanceTransport:
		issue.message = "上游连接失败，请稍后重试"
	case m.Reason == execution.MaintenanceInvalidResponse:
		issue.message = "上游响应格式无效，请稍后重试"
	case f.Class == execution.Transient:
		if strings.Contains(strings.ToLower(p.Type+" "+p.Code+" "+p.Message), "overloaded") || f.HTTPStatus == 529 {
			issue.message = "上游服务过载，请稍后重试"
		} else {
			issue.message = "上游服务暂时不可用，请稍后重试"
		}
	case f.Class == execution.RateLimited:
		issue.message = "上游已限流，请稍后重试"
	case f.Class == execution.AccountDisabled:
		issue.message = "上游账号已被禁用"
	case f.Class == execution.QuotaExhausted:
		issue.message = "上游账号额度不足"
	case f.Class == execution.ModelAccessDenied || f.Class == execution.Unsupported:
		issue.message = "上游账号不支持该模型或无访问权限"
	case f.Class == execution.Authentication || f.Class == execution.RefreshRequired:
		issue.message = "上游认证失败，请检查账号凭证或权限"
	default:
		issue.message = "上游拒绝了请求"
	}
	if f.HTTPStatus >= 400 && f.HTTPStatus <= 599 {
		issue.message += fmt.Sprintf(" (HTTP %d)", f.HTTPStatus)
	}
	return issue
}

func recordMaintenanceFailure(ctx context.Context, recorder monitoring.Recorder, item Account, operation string, m *execution.MaintenanceFailure, rpcStatus ...int) {
	if recorder == nil || item.ID <= 0 {
		return
	}
	issue := maintenanceError(nil, m)
	severity := monitoring.SeverityError
	if issue.Warning {
		severity = monitoring.SeverityWarning
	}
	p := maintenanceProblem(m)
	message := issue.diagnostic
	if message == "" {
		message = issue.message
	}
	code := string(m.Failure.Class)
	if m.Reason != "" {
		code = m.Reason
	}
	detail := map[string]any{"operation": operation, "upstream_status": m.Failure.HTTPStatus,
		"upstream_code": safeDiagnostic(p.Code), "upstream_type": safeDiagnostic(p.Type), "model": safeDiagnostic(m.Model),
		"retry_after_ms": m.Failure.RetryAfter.Milliseconds()}
	if len(rpcStatus) > 0 {
		detail["rpc_status"] = rpcStatus[0]
	}
	recorder.Record(ctx, monitoring.EventInput{
		Type: monitoring.TypeUpstreamAccountError, Severity: severity, Source: monitoring.SourceAccountChecker,
		SubjectType: monitoring.SubjectAccount, SubjectID: strconv.Itoa(item.ID), AccountID: &item.ID,
		AccountNameSnapshot: item.Name, Platform: item.Platform, ErrorCode: safeDiagnostic(operation + "_" + code),
		Title: "Account " + operation + " failed", Message: message,
		Detail: detail,
	})
}

func (e accountUsageError) applyLimit(info *AccountUsageInfo) {
	info.RateLimited = true
	if e.Failure != nil {
		info.RetryAfterSeconds = max(info.RetryAfterSeconds, int64(e.Failure.Failure.RetryAfter/time.Second))
	}
}

func (e accountUsageError) limited() bool {
	if e.Failure != nil {
		return e.Failure.Failure.Class == execution.RateLimited
	}
	return usageErrorStatus(e.Message) == http.StatusTooManyRequests
}

func usageFailureReason(m *execution.MaintenanceFailure, p httperrors.Problem, fallback string) string {
	if diag := safeDiagnostic(p.Diagnostic()); diag != "" {
		return diag
	}
	if m != nil && m.Failure.HTTPStatus >= http.StatusBadRequest {
		if m.Failure.Class != "" {
			return fmt.Sprintf("HTTP %d: %s", m.Failure.HTTPStatus, m.Failure.Class)
		}
		return fmt.Sprintf("HTTP %d", m.Failure.HTTPStatus)
	}
	return fallback
}

func (s *accountUsageService) observeUsageFailure(ctx context.Context, item Account, e accountUsageError) {
	m := e.Failure
	if m != nil {
		recordMaintenanceFailure(ctx, s.monitor, item, "usage_probe", m)
	}
	if s.stateWriter == nil || item.UpstreamIsPool || item.State == "disabled" {
		return
	}
	if m == nil {
		s.markAccountUsageError(ctx, item.ID, e.Message)
		return
	}
	f := m.Failure
	p := maintenanceProblem(m)
	switch {
	case f.Class == execution.AccountDisabled ||
		f.Class == execution.Authentication && (f.HTTPStatus == http.StatusUnauthorized || httperrors.IsInactiveWorkspaceMemberError(p.Message) || httperrors.IsRevokedTokenError(p.Code, p.Message)):
		s.stateWriter.MarkDisabled(ctx, item.ID, usageFailureReason(m, p, "上游已确认账号或工作区成员不可用"))
	case f.Class == execution.Authentication && f.HTTPStatus == http.StatusForbidden:
		s.stateWriter.MarkDegraded(ctx, item.ID, usageFailureReason(m, p, "上游拒绝访问 (HTTP 403)"))
	case f.Scope == execution.ScopeModelFamily && m.Model != "" && (f.Class == execution.Transient || f.Class == execution.ModelAccessDenied):
		// The probe ran, but a stream error is never replay permission.
		r := execution.Result{Status: execution.Failed, Evidence: execution.PossiblyExecuted, Failure: &f}
		s.stateWriter.ObserveExecution(ctx, item.ID, item.Platform, item.Type, m.Model, false, r.WithUpstreamError(m.Diagnostic))
	}
}
