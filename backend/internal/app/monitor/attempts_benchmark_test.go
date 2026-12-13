package monitor

import (
	"fmt"
	"testing"

	rm "github.com/DevilGenius/airgate-core/internal/requestmonitoring"
)

// Unlike the cross-revision producer benchmark this includes native attempt
// references and history filter keys. Even the maximum budget must cost one row.
func BenchmarkMonitorAttempts(b *testing.B) {
	for _, n := range []int{1, 3, 32} {
		b.Run(fmt.Sprintf("%d", n), func(b *testing.B) {
			s := NewService(nil, WithQueueSize(1))
			event := rm.EventInput{RequestID: "root", Type: rm.TypeSucceeded, Severity: rm.SeverityInfo, Source: rm.SourceHTTP,
				Method: "POST", Endpoint: "/v1/responses", Model: "alias", Platform: "openai",
				Stage: "execution", Stream: true, Protocol: "responses", Operation: "generate", OutputWritten: true,
				Report: rm.Report{Started: true, ExecutionModel: "wire", EffectiveModel: "selected", FirstEventMS: 123}}
			for i := 0; i < n; i++ {
				ref := rm.AttemptRef{ID: fmt.Sprintf("attempt-%d", i), DurationMS: 100, Kind: "initial", Completed: i == n-1, Committed: i == n-1}
				if i > 0 {
					ref.Kind = "retry"
				}
				event.Report.Append(rm.Dispatch{AccountID: "1", HTTPStatus: 429, AttemptRef: ref})
			}
			wantCompleted := 1
			if n == 1 {
				event.Type, event.Severity, event.HTTPStatus = rm.TypeFailed, rm.SeverityWarning, 502
				event.Report.Last.Completed = false
				wantCompleted = 0
			}
			b.ReportAllocs()
			for b.Loop() {
				s.RecordRequest(b.Context(), event)
				item := s.normalizeRequestInput((<-s.queue).Request)
				if item.Detail["attempt_count"] != n || item.Detail["retry_count"] != n-1 || item.Detail["completed_count"] != wantCompleted {
					b.Fatal("lost attempt")
				}
			}
			if s.queuedEvents.Load() != int64(b.N) || s.droppedEvents.Load() != 0 {
				b.Fatal("unexpected event count")
			}
		})
	}
}
