package account

import (
	"context"
	"time"
)

// A full window with no reset is different from no full window: it must not
// clear a previous limit. Display-only windows never establish a limit.
func saturatedUsageReset(windows []AccountUsageWindow, now time.Time) (latest time.Time, saturated bool) {
	for _, w := range windows {
		if w.IgnoreLimit || w.EnforceLimit != nil && !*w.EnforceLimit || w.UsedPercent < 100 {
			continue
		}
		saturated = true
		if reset, ok := accountUsageWindowResetAt(w, now); ok && (latest.IsZero() || reset.After(latest)) {
			latest = reset
		}
	}
	return latest, saturated
}

// Explicit 429s take precedence over partial or absent windows. Only these
// observations use the fallback, seven-day cap and existing-cooldown floor.
func usageLimitUntil(now, reset time.Time, retrySeconds int64, item Account) time.Time {
	const maxDelay = 7 * 24 * time.Hour
	seconds := min(max(retrySeconds, 0), int64(maxDelay/time.Second))
	delay := max(time.Duration(seconds)*time.Second, reset.Sub(now))
	if delay <= 0 {
		delay = time.Minute
	}
	until := now.Add(min(delay, maxDelay))
	if item.State == "rate_limited" && item.StateUntil != nil && item.StateUntil.After(until) {
		return *item.StateUntil
	}
	return until
}

// applyUsageLimits consumes only this probe's observations, never the merged
// cache or local daily statistics. An account gets at most one state change.
func (s *accountUsageService) applyUsageLimits(ctx context.Context, item Account, info AccountUsageInfo) {
	if s.stateWriter == nil || item.State == "disabled" {
		return
	}
	now := s.now()
	reset, saturated := saturatedUsageReset(info.Windows, now)
	switch {
	case info.RateLimited:
		until := usageLimitUntil(now, reset, info.RetryAfterSeconds, item)
		s.stateWriter.MarkRateLimited(ctx, item.ID, until, "HTTP 429: usage probe rate limited")
	case !reset.IsZero():
		s.stateWriter.MarkRateLimited(ctx, item.ID, reset, "quota window saturated")
	case !saturated && len(info.Windows) != 0:
		s.stateWriter.ClearRateLimited(ctx, item.ID)
	}
}
