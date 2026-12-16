package httperrors

import (
	"net/http"
	"testing"
)

func TestIsForbiddenError(t *testing.T) {
	tests := []struct {
		name           string
		reason         string
		upstreamStatus int
		want           bool
	}{
		{name: "status", upstreamStatus: http.StatusForbidden, want: true},
		{name: "prefix", reason: "403 access denied", want: true},
		{name: "http", reason: "HTTP 403: forbidden", want: true},
		{name: "status text", reason: "status 403 from upstream", want: true},
		{name: "forbidden text", reason: "403 forbidden", want: true},
		{name: "colon", reason: "upstream returned 403: denied", want: true},
		{name: "unauthorized", reason: "HTTP 401: invalid token", upstreamStatus: http.StatusUnauthorized, want: false},
		{name: "empty", want: false},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := IsForbiddenError(tt.reason, tt.upstreamStatus); got != tt.want {
				t.Fatalf("IsForbiddenError(%q, %d) = %v, want %v", tt.reason, tt.upstreamStatus, got, tt.want)
			}
		})
	}
}

func TestIsInactiveWorkspaceMemberError(t *testing.T) {
	tests := []struct {
		name   string
		reason string
		want   bool
	}{
		{name: "inactive workspace member", reason: "HTTP 403: Personal access token owner is not an active member of the selected workspace.", want: true},
		{name: "inactive owner", reason: "HTTP 403: Personal access token owner is inactive.", want: true},
		{name: "generic forbidden", reason: "HTTP 403: forbidden", want: false},
		{name: "empty", want: false},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := IsInactiveWorkspaceMemberError(tt.reason); got != tt.want {
				t.Fatalf("IsInactiveWorkspaceMemberError(%q) = %v, want %v", tt.reason, got, tt.want)
			}
		})
	}
}

func TestIsRevokedTokenError(t *testing.T) {
	tests := []struct {
		name  string
		parts []string
		want  bool
	}{
		{name: "token_revoked code", parts: []string{"token_revoked", "Encountered invalidated oauth token for user, failing request"}, want: true},
		{name: "invalidated oauth message only", parts: []string{"HTTP 401: Encountered invalidated oauth token for user, failing request"}, want: true},
		{name: "normal expired token", parts: []string{"token_expired", "Provided authentication token is expired"}, want: false},
		{name: "empty", parts: nil, want: false},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := IsRevokedTokenError(tt.parts...); got != tt.want {
				t.Fatalf("IsRevokedTokenError(%q) = %v, want %v", tt.parts, got, tt.want)
			}
		})
	}
}
