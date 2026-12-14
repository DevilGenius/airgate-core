package attempt

import (
	"context"
	"log/slog"
	"time"
)

type PruneResult struct {
	Removed, Deferred int
}

// RunRetention is independent of monitor cleanup. A full batch indicates a
// backlog; yield between transactions rather than holding a long-lived lock.
func (j DurableJournal) RunRetention(ctx context.Context) {
	const batch = 500
	timer := time.NewTimer(0)
	defer timer.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-timer.C:
		}
		pass, cancel := context.WithTimeout(ctx, 5*time.Second)
		result, err := j.Store.PruneExpired(pass, batch)
		cancel()
		if ctx.Err() != nil {
			return
		}
		delay := time.Minute
		if err != nil {
			slog.WarnContext(ctx, "execution_journal_cleanup_failed", "error", err)
		} else if count := result.Removed + result.Deferred; count > 0 {
			slog.DebugContext(ctx, "execution_journal_pruned", "requests", result.Removed, "deferred", result.Deferred)
			if count == batch {
				delay = 200 * time.Millisecond
			}
		}
		timer.Reset(delay)
	}
}
