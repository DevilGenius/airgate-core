package server

import (
	"context"
	"testing"
	"time"

	appmonitor "github.com/DevilGenius/airgate-core/internal/app/monitor"
	"github.com/DevilGenius/airgate-core/internal/auth"
	rm "github.com/DevilGenius/airgate-core/internal/requestmonitoring"
)

// This fixture includes root ID generation, principal binding and construction
// of the report. It does not include unrelated network, routing or journal I/O.
func benchmarkIngress(ctx context.Context, s *Server, n int) {
	o := s.observeNative(rm.SourceHTTP, "POST", "/v1/responses")
	o.principal(&auth.APIKeyInfo{KeyID: 55, UserID: 42, GroupID: 7, KeyName: "bench"})
	o.event.Model = "gpt-test"
	o.event.Stage, o.event.Protocol, o.event.Stream = "execution", "responses", true
	o.event.BundleID, o.event.Operation, o.event.WireStatus = 76, "generate", 200
	o.event.OutputWritten = true
	r := &o.event.Report
	r.Started, r.Platform, r.FirstEventMS = true, "openai", 107
	r.ExecutionModel, r.EffectiveModel = "gpt-test", "gpt-test"
	for i := 0; i < n; i++ {
		d := rm.Dispatch{AccountID: "123", AttemptRef: rm.AttemptRef{ID: "first", Kind: "initial", DurationMS: 100}}
		if i > 0 {
			d.ID, d.Kind = "second", "retry"
		}
		if i == n-1 {
			d.ID, d.Completed, d.Committed = "final", true, true
		} else {
			d.HTTPStatus = 429
		}
		r.Append(d)
	}
	o.finish(ctx, 0)
}

type pipelineRepo struct {
	appmonitor.Repository
	size  int
	ready chan bool
}

func (r *pipelineRepo) InsertRequestBatch(_ context.Context, batch []appmonitor.QueuedRequestEvent) error {
	valid := len(batch) == 128
	for i := range batch {
		e := &batch[i]
		valid = valid && e.Type == rm.TypeSucceeded && e.RequestID != "" && e.Hash != "" && e.AccountID != nil && *e.AccountID == 123 && e.Detail["attempt_count"] == r.size && e.Detail["completed_count"] == 1 && e.Detail["retry_count"] == r.size-1
	}
	r.ready <- valid
	return nil
}

// The first success must skip the queue. For retried requests wait for the
// worker to consume all 128 records and verify their projections.
func BenchmarkNativeMonitorPipeline(b *testing.B) {
	for _, tc := range []struct {
		name string
		n    int
	}{{"Success", 1}, {"TwoRetries", 3}} {
		b.Run(tc.name, func(b *testing.B) {
			if tc.n == 1 {
				// No worker is needed: a first-pass success must never reach it.
				s := &Server{monitor: appmonitor.NewService(nil, appmonitor.WithQueueSize(1))}
				b.ReportAllocs()
				for b.Loop() {
					for range 128 {
						benchmarkIngress(b.Context(), s, tc.n)
					}
				}
				if stats := s.monitor.RuntimeStats(); stats.QueuedTotal != 0 || stats.DroppedTotal != 0 {
					b.Fatalf("unexpected event: %+v", stats)
				}
				b.ReportMetric(float64(b.Elapsed().Nanoseconds())/float64(b.N*128), "ns/request")
				return
			}
			repo := &pipelineRepo{size: tc.n, ready: make(chan bool, 1)}
			s := &Server{monitor: appmonitor.NewService(repo, appmonitor.WithQueueSize(256), appmonitor.WithFlushBatchSize(128), appmonitor.WithFlushInterval(time.Hour))}
			ctx, cancel := context.WithCancel(b.Context())
			done := make(chan struct{})
			go func() { defer close(done); s.monitor.StartAggregatorLoop(ctx) }()
			defer func() { cancel(); <-done }()
			deadline := time.NewTimer(2 * time.Minute)
			defer deadline.Stop()
			b.ReportAllocs()
			for b.Loop() {
				for range 128 {
					benchmarkIngress(ctx, s, tc.n)
				}
				select {
				case valid := <-repo.ready:
					if !valid {
						b.Fatal("bad projection")
					}
				case <-deadline.C:
					b.Fatal("worker stalled or lost an event")
				}
			}
			cancel()
			<-done
			stats := s.monitor.RuntimeStats()
			if stats.DroppedTotal != 0 || stats.FlushedTotal != int64(b.N)*128 || stats.QueuedTotal != stats.FlushedTotal {
				b.Fatalf("incomplete batch: %+v", stats)
			}
			b.ReportMetric(float64(b.Elapsed().Nanoseconds())/float64(b.N*128), "ns/request")
		})
	}
}
