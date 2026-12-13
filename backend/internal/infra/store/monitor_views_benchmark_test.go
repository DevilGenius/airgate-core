package store

import (
	"testing"

	appmonitor "github.com/DevilGenius/airgate-core/internal/app/monitor"
)

func BenchmarkMonitorViews(b *testing.B) {
	store, db := setupMonitorPostgres(b)
	summary, err := store.RequestSummary(b.Context())
	if err != nil || summary.Requests != 10000 || summary.Attempts != 12000 || summary.Retries != 2000 || summary.Completed != 10000 {
		b.Fatalf("invalid aggregate: %+v %v", summary, err)
	}
	b.Run("Compact50", func(b *testing.B) {
		b.ReportAllocs()
		for b.Loop() {
			page, err := store.ListRequests(b.Context(), appmonitor.RequestListFilter{Compact: true, Limit: 50})
			if err != nil || len(page.List) != 50 || !page.HasMore || page.List[0].Detail["attempt_count"] != float64(3) || page.List[0].Detail["attempt_refs"] != nil || len(page.List[0].Attempts) != 0 {
				b.Fatalf("compact page: %v %+v", err, page.NextCursor)
			}
		}
	})
	b.Run("Timeline", func(b *testing.B) {
		b.ReportAllocs()
		for b.Loop() {
			page, err := store.ListRequests(b.Context(), appmonitor.RequestListFilter{ID: 100000, Limit: 1})
			if err != nil || len(page.List) != 1 || len(page.List[0].Attempts) != 3 || page.HasMore || page.List[0].Settlement != "settled" {
				b.Fatalf("timeline: %v", err)
			}
		}
	})
	// COPY may report a failure only when flushed. Do not accept a partial batch.
	batch := make([]appmonitor.QueuedRequestEvent, 100)
	for i := range batch {
		batch[i].Type = "failed"
		batch[i].Severity = "warning"
		batch[i].Hash = "bad-batch"
	}
	batch[len(batch)-1].Detail = map[string]any{"invalid": make(chan int)}
	if err := store.InsertRequestBatch(b.Context(), batch); err == nil {
		b.Fatal("invalid detail accepted")
	}
	var n int
	if err := db.QueryRow(`SELECT count(*) FROM pg_temp.monitor_request_events WHERE hash='bad-batch'`).Scan(&n); err != nil || n != 0 {
		b.Fatalf("partial write: %d, %v", n, err)
	}
}
