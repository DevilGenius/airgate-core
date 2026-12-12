package catalog

import (
	"context"
	"log/slog"
	"time"

	"github.com/lib/pq"
)

// ListenChanges uses a dedicated PostgreSQL session. A one-element queue
// coalesces bursts; Watch still polls after notification loss or outage.
// The consumer owns the context. Do not close changes on exit: a closed
// channel would force Watch into a permanent tight loop.
func ListenChanges(ctx context.Context, dsn string, changes chan<- struct{}) {
	if ctx.Err() != nil || changes == nil {
		return
	}
	l := pq.NewListener(dsn, time.Second, 30*time.Second, nil)
	stop := context.AfterFunc(ctx, func() { _ = l.Close() })
	defer func() {
		if stop() {
			_ = l.Close()
		}
	}()
	if err := l.Listen("airgate_routing_changed"); err != nil {
		if ctx.Err() == nil {
			slog.WarnContext(ctx, "routing_listen_unavailable")
		}
		return
	}
	signal := func() {
		select {
		case changes <- struct{}{}:
		default:
		}
	}
	// Close the race between the initial scan and LISTEN becoming active.
	signal()
	ping := time.NewTicker(30 * time.Second)
	defer ping.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case _, ok := <-l.Notify:
			if !ok {
				return
			}
			// pq also delivers nil on reconnect, requiring a full DB reread.
			signal()
		case <-ping.C:
			if err := l.Ping(); err != nil && ctx.Err() == nil {
				slog.WarnContext(ctx, "routing_listen_disconnected")
			}
		}
	}
}
