package plugin

import (
	"encoding/json/v2"

	"net/http"

	"strings"

	sdk "github.com/DevilGenius/airgate-sdk/sdkgo"
)

const (
	defaultClientErrorMessage = "请求无法完成，请检查输入后重试"
	imageTooLargeMessage      = "图片过大，请压缩后重试"
	contextTooLargeMessage    = "Your input exceeds the context window of this model. Please adjust your input and try again."
)

func sanitizedClientErrorMessage(outcome sdk.ForwardOutcome) string {
	message := extractErrorMessage(outcome.Upstream.Body)
	code := extractErrorCode(outcome.Upstream.Body)
	if message == "" {
		message = outcome.Reason
	}
	if containsContextTooLargeSignal(code, message) {
		return contextTooLargeMessage
	}
	if containsImageTooLargeSignal(message) || outcome.Upstream.StatusCode == http.StatusRequestEntityTooLarge {
		return imageTooLargeMessage
	}
	if message != "" {
		return message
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
	return strings.Contains(msg, "too large") || strings.Contains(msg, "request entity too large") || strings.Contains(msg, "413") || strings.Contains(msg, "图片过大")
}

func extractErrorMessage(body []byte) string {
	if len(body) == 0 {
		return ""
	}
	var payload struct {
		Error any `json:"error"`
	}
	if err := json.Unmarshal(body, &payload); err != nil {
		return ""
	}
	switch e := payload.Error.(type) {
	case string:
		return e
	case map[string]any:
		if msg, ok := e["message"].(string); ok {
			return msg
		}
	}
	return ""
}

func extractErrorCode(body []byte) string {
	if len(body) == 0 {
		return ""
	}
	var payload struct {
		Error any `json:"error"`
	}
	if err := json.Unmarshal(body, &payload); err != nil {
		return ""
	}
	if e, ok := payload.Error.(map[string]any); ok {
		if code, ok := e["code"].(string); ok {
			return code
		}
	}
	return ""
}
