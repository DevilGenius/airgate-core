package account

import (
	"context"
	"net/http"
	"time"

	"github.com/DevilGenius/airgate-sdk/execution"
)

// Only an account-specific response can attribute an HTTP 429 to this account.
// A plugin may return the status directly or report it in a successful envelope.
func parseUsageProbeResponse(id, status int, headers http.Header, body []byte) (AccountUsageInfo, []accountUsageError, bool) {
	switch status {
	case http.StatusOK:
		return parseSingleAccountUsagePluginResponse(id, body)
	case http.StatusTooManyRequests:
		info, _, _ := parseSingleAccountUsagePluginResponse(id, body)
		info.RateLimited = true
		delay := execution.HTTPFailure(status, headers).Failure.RetryAfter
		info.RetryAfterSeconds = max(info.RetryAfterSeconds, int64(delay/time.Second))
		return info, nil, true
	default:
		return AccountUsageInfo{}, nil, false
	}
}

// A 429 overrides partial windows below 100%. Do not invent usage or shorten
// a known cooldown. Without a reset hint use the scheduler's one-minute default.
func (s *accountUsageService) markUsageRateLimited(ctx context.Context, item Account, info AccountUsageInfo) {
	if s.stateWriter == nil || item.State == "disabled" {
		return
	}
	const maxDelay = 7 * 24 * time.Hour
	now := s.now()
	delay := time.Duration(min(max(info.RetryAfterSeconds, 0), int64(maxDelay/time.Second))) * time.Second
	for _, w := range info.Windows {
		if w.IgnoreLimit || w.EnforceLimit != nil && !*w.EnforceLimit || w.UsedPercent < 100 {
			continue
		}
		if reset, ok := accountUsageWindowResetAt(w, now); ok {
			delay = max(delay, reset.Sub(now))
		}
	}
	if delay <= 0 {
		delay = time.Minute
	}
	until := now.Add(min(delay, maxDelay))
	if item.State == "rate_limited" && item.StateUntil != nil && item.StateUntil.After(until) {
		until = *item.StateUntil
	}
	s.stateWriter.MarkRateLimited(ctx, item.ID, until, "HTTP 429: usage probe rate limited")
}
