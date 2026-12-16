package requestmonitoring

import (
	"unicode/utf8"

	"github.com/DevilGenius/airgate-core/internal/pkg/httperrors"
	"github.com/DevilGenius/airgate-sdk/execution"
)

// AttemptError is sparse: only failed dispatches allocate a diagnostic. Attempt
// is the one-based dispatch ordinal, not a route index or an account ID. Only
// the monitor worker's redacted copy may be persisted or returned by the API.
type AttemptError struct {
	httperrors.Problem
	Attempt      int    `json:"attempt"`
	AttemptID    string `json:"attempt_id"`
	DurationMS   int64  `json:"duration_ms"`
	Committed    bool   `json:"committed"`
	AccountID    string `json:"account_id"`
	AccountType  string `json:"account_type,omitempty"`
	Platform     string `json:"platform,omitempty"`
	Model        string `json:"model,omitempty"`
	Class        string `json:"class"`
	Phase        string `json:"phase,omitempty"`
	Scope        string `json:"scope,omitempty"`
	Evidence     string `json:"evidence"`
	RetryAfterMS int64  `json:"retry_after_ms,omitzero"`
}

// AppendFailure records the next dispatch without retaining a result, raw body,
// credentials or arbitrarily large backing strings on either monitor queue.
func (r *Report) AppendFailure(d Dispatch, req execution.Request, result execution.Result) {
	f := result.Failure
	p := httperrors.ParseProblem(f.HTTPStatus, result.UpstreamErrorBody())
	if p.Message == "" && p.Type == "" && p.Code == "" {
		p.Message = f.Message
	}
	p.Message = boundedField(p.Message, 4096)
	p.Type, p.Code = boundedField(p.Type, 128), boundedField(p.Code, 128)
	p.Param, p.RequestID = boundedField(p.Param, 256), boundedField(p.RequestID, 128)
	r.FailureClass, d.HTTPStatus = string(f.Class), p.Status
	r.Errors = append(r.Errors, AttemptError{
		Problem: p, Attempt: r.Count() + 1, AttemptID: d.ID, DurationMS: d.DurationMS, Committed: d.Committed,
		AccountID: d.AccountID, AccountType: req.Account.Type, Platform: req.Account.Platform, Model: boundedField(req.Model, 256),
		Class: string(f.Class), Phase: string(f.Phase), Scope: string(f.Scope), Evidence: string(result.Evidence), RetryAfterMS: f.RetryAfter.Milliseconds(),
	})
	r.Append(d)
}

func boundedField(value string, size int) string {
	if len(value) <= size {
		return value
	}
	for size > 0 && !utf8.RuneStart(value[size]) {
		size--
	}
	return value[:size] + "…"
}
