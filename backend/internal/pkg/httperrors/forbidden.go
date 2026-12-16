package httperrors

import (
	"net/http"
	"strings"
)

func IsForbiddenError(reason string, upstreamStatus int) bool {
	if upstreamStatus == http.StatusForbidden {
		return true
	}
	reason = strings.ToLower(strings.TrimSpace(reason))
	return strings.HasPrefix(reason, "403") ||
		strings.Contains(reason, "http 403") ||
		strings.Contains(reason, "status 403") ||
		strings.Contains(reason, "403 forbidden") ||
		strings.Contains(reason, "403:")
}

func IsInactiveWorkspaceMemberError(reason string) bool {
	reason = strings.ToLower(strings.TrimSpace(reason))
	return strings.Contains(reason, "not an active member of the selected workspace") ||
		strings.Contains(reason, "personal access token owner is inactive")
}

func IsRevokedTokenError(parts ...string) bool {
	combined := strings.ReplaceAll(strings.ToLower(strings.Join(parts, " ")), "_", " ")
	return strings.Contains(combined, "token revoked") ||
		strings.Contains(combined, "invalidated oauth token")
}
