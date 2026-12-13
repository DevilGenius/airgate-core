package plugin

import (
	"net/http"
	"strings"

	"github.com/DevilGenius/airgate-core/internal/pkg/httperrors"
	"github.com/DevilGenius/airgate-sdk/execution"
	sdk "github.com/DevilGenius/airgate-sdk/sdkgo"
)

const (
	defaultClientErrorMessage = "请求无法完成，请检查输入后重试"
	requestTooLargeMessage    = "请求内容过大，请缩小后重试"
	imageTooLargeMessage      = "图片过大，请压缩后重试"
	contextTooLargeMessage    = "Your input exceeds the context window of this model. Please adjust your input and try again."
)

// UpstreamDiagnostic is for the administrator's account test only. Do not use
// this text as a client response, scheduler judgment or journal message.
func UpstreamDiagnostic(upstream sdk.UpstreamResponse) string {
	return httperrors.ParseProblem(upstream.StatusCode, upstream.Body).Diagnostic()
}

// ClientInvalidRequest is applied only after Core has finished routing. The
// provider body can identify a known public explanation but can never become
// the client message: it may contain account details or echoed input.
func ClientInvalidRequest(result execution.Result) string {
	if result.Failure == nil {
		return defaultClientErrorMessage
	}
	if len(result.UpstreamErrorBody()) == 0 && result.Failure.Message != "" {
		return result.Failure.Message
	}
	return clientMessage(httperrors.ParseProblem(result.Failure.HTTPStatus, result.UpstreamErrorBody()))
}

func sanitizedClientErrorMessage(outcome sdk.ForwardOutcome) string {
	p := httperrors.ParseProblem(outcome.Upstream.StatusCode, outcome.Upstream.Body)
	if p.Message == "" {
		p.Message = outcome.Reason
	}
	return clientMessage(p)
}

func clientMessage(p httperrors.Problem) string {
	if containsContextTooLargeSignal(p.Code, p.Message) {
		return contextTooLargeMessage
	}
	if containsImageTooLargeSignal(p.Message) {
		return imageTooLargeMessage
	}
	if p.Status == http.StatusRequestEntityTooLarge {
		return requestTooLargeMessage
	}
	return defaultClientErrorMessage
}

func containsContextTooLargeSignal(parts ...string) bool {
	msg := strings.ToLower(strings.Join(parts, " "))
	return strings.Contains(msg, "context_too_large") ||
		strings.Contains(msg, "context_length") ||
		strings.Contains(msg, "context window") ||
		strings.Contains(msg, "too many tokens") ||
		strings.Contains(msg, "token limit") ||
		strings.Contains(msg, "上下文过长")
}

func containsImageTooLargeSignal(message string) bool {
	msg := strings.ToLower(message)
	return strings.Contains(msg, "图片过大") || strings.Contains(msg, "image") && strings.Contains(msg, "too large")
}
