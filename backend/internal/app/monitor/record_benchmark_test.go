package monitor

import (
	"encoding/json/v2"
	"runtime"
	"testing"
	"time"

	rm "github.com/DevilGenius/airgate-core/internal/requestmonitoring"
)

// BenchmarkMonitorRecord measures the producer, draining after each send so a
// saturated queue cannot accidentally improve the score. No database or I/O.
func BenchmarkMonitorRecord(b *testing.B) {
	for _, tc := range []struct {
		name, kind string
		status     int
	}{{"Success", "succeeded", 200}, {"Rejected", "rejected", 429}, {"Failed", "failed", 502}} {
		b.Run(tc.name, func(b *testing.B) {
			s := NewService(nil, WithQueueSize(1))
			e := rm.EventInput{
				RequestID: "01MANYREQUESTSBENCHMARK", Type: tc.kind, Severity: "info", Source: "http",
				Method: "POST", Endpoint: "/v1/responses", Model: "gpt-test", ObservedAt: time.Unix(1700000000, 0),
				Detail: map[string]any{"stage": "rpm", "protocol": "responses", "wire_status": tc.status,
					"stream": false, "journal_started": false, "blocked_count": 0, "output_written": false},
			}
			// Decode the same fixture on both revisions, outside the timed loop.
			ids := map[string]any{"UserID": 42, "APIKeyID": 55, "GroupID": 7, "HTTPStatus": tc.status}
			if tc.status == 200 {
				// Only a recovered success is queued. Older revisions ignore Report.
				ids["Report"] = map[string]any{
					"Prior": []map[string]any{{"attempt_id": "first", "kind": "initial"}},
					"Last":  map[string]any{"attempt_id": "final", "kind": "retry", "completed": true},
				}
			}
			if tc.status != 429 {
				ids["AccountID"] = 123
				e.Platform = "openai"
				e.DurationMS = 1530
				e.Detail["stage"] = "execution"
				e.Detail["journal_started"] = true
				e.Detail["effective_model"] = "gpt-test"
				e.Detail["execution_model"] = "gpt-test"
				e.Detail["first_event_ms"] = 107
				e.Detail["operation"] = "generate"
				e.Detail["bundle_id"] = int64(76)
			}
			fixture, err := json.Marshal(ids)
			if err != nil {
				b.Fatal(err)
			}
			if err = json.Unmarshal(fixture, &e); err != nil {
				b.Fatal(err)
			}
			if tc.status >= 400 {
				e.Severity = "warning"
				e.ErrorCode = "rate_limited"
			}
			b.ReportAllocs()
			for b.Loop() {
				s.RecordRequest(b.Context(), e)
				<-s.queue
			}
			if s.queuedEvents.Load() != int64(b.N) || s.droppedEvents.Load() != 0 {
				b.Fatal("lost request observation")
			}
		})
	}
}

// Each producer drains one item after each send. At most GOMAXPROCS events
// are outstanding. Verify both counters, including under channel contention.
func BenchmarkMonitorParallel(b *testing.B) {
	s := NewService(nil, WithQueueSize(runtime.GOMAXPROCS(0)))
	e := rm.EventInput{Type: "failed", Source: "http", Severity: "warning", RequestID: "r", Method: "POST", Endpoint: "/v1/responses", Model: "gpt-test", Detail: map[string]any{"stage": "execution", "protocol": "responses", "stream": true, "wire_status": 502, "execution_model": "gpt-test"}}
	b.ReportAllocs()
	b.ResetTimer()
	b.RunParallel(func(pb *testing.PB) {
		for pb.Next() {
			s.RecordRequest(b.Context(), e)
			<-s.queue
		}
	})
	if s.queuedEvents.Load() != int64(b.N) || s.droppedEvents.Load() != 0 || len(s.queue) != 0 {
		b.Fatal("request queue imbalance")
	}
}
