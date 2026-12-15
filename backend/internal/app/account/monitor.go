package account

import (
	"context"
	"errors"
	"strconv"

	"github.com/DevilGenius/airgate-core/internal/monitoring"
)

func monitorErrorMessage(err error) string {
	if err == nil {
		return ""
	}
	var issue *MaintenanceError
	if errors.As(err, &issue) && issue.diagnostic != "" {
		return issue.diagnostic
	}
	return safeDiagnostic(err.Error())
}

func (s *Service) recordTokenRefreshFailure(ctx context.Context, item Account, code string, err error, severity string) {
	if s == nil || s.monitor == nil || item.ID <= 0 {
		return
	}
	accountID := item.ID
	message := monitorErrorMessage(err)
	s.monitor.Record(ctx, monitoring.EventInput{
		Type:                monitoring.TypeUpstreamAccountError,
		Severity:            severity,
		Source:              monitoring.SourceTokenRefresh,
		SubjectType:         monitoring.SubjectAccount,
		SubjectID:           strconv.Itoa(item.ID),
		AccountID:           &accountID,
		AccountNameSnapshot: item.Name,
		Platform:            item.Platform,
		ErrorCode:           code,
		Title:               "Account token refresh failed",
		Message:             message,
		Detail: map[string]interface{}{
			"account_type": item.Type,
			"state":        item.State,
			"error_code":   code,
			"operation":    "token_refresh",
		},
	})
}

func (s *Service) recordConnectivityTestFailure(ctx context.Context, item Account, modelID string, code string, err error) {
	if s == nil || s.monitor == nil || item.ID <= 0 {
		return
	}
	accountID := item.ID
	message := monitorErrorMessage(err)
	severity := monitoring.SeverityError
	if IsMaintenanceWarning(err) {
		severity = monitoring.SeverityWarning
	}
	s.monitor.Record(ctx, monitoring.EventInput{
		Type:                monitoring.TypeUpstreamAccountError,
		Severity:            severity,
		Source:              monitoring.SourceAccountChecker,
		SubjectType:         monitoring.SubjectAccount,
		SubjectID:           strconv.Itoa(item.ID),
		AccountID:           &accountID,
		AccountNameSnapshot: item.Name,
		Platform:            item.Platform,
		ErrorCode:           code,
		Title:               "Account connectivity test failed",
		Message:             message,
		Detail: map[string]interface{}{
			"account_type": item.Type,
			"state":        item.State,
			"model":        modelID,
			"error_code":   code,
			"operation":    "connectivity_test",
		},
	})
}

func (s *Service) resolveAccountMonitorEvents(ctx context.Context, accountID int) {
	if s == nil || s.monitor == nil || accountID <= 0 {
		return
	}
	s.monitor.ResolveBySubject(ctx, monitoring.ResolveQuery{
		Type:        monitoring.TypeUpstreamAccountError,
		SubjectType: monitoring.SubjectAccount,
		SubjectID:   strconv.Itoa(accountID),
		AccountID:   &accountID,
	})
}
