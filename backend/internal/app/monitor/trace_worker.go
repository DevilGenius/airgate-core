package monitor

import (
	"context"
	"log/slog"
	"net/http"
	"time"

	"github.com/DevilGenius/airgate-core/internal/monitoring"
	"github.com/DevilGenius/airgate-core/internal/requestmonitoring"
)

// StartRequestTraceLoop runs the dedicated raw request trace encoder/persister.
func StartRequestTraceLoop(ctx context.Context, service *Service) {
	if service != nil {
		service.StartRequestTraceLoop(ctx)
	}
}

// StartRequestTraceLoop runs only when WithRequestTrace enabled the bounded queue.
func (s *Service) StartRequestTraceLoop(ctx context.Context) {
	if s == nil || s.traceQueue == nil {
		return
	}
	s.superviseLoop(ctx, "monitor_request_trace", &s.workerPanics, func() {
		s.runRequestTraceLoop(ctx)
	})
}

func (s *Service) runRequestTraceLoop(ctx context.Context) {
	for {
		select {
		case <-ctx.Done():
			tailCtx, cancel := context.WithTimeout(context.Background(), tailFlushTimeout)
			s.flushRequestTraceTail(tailCtx)
			cancel()
			return
		case item := <-s.traceQueue:
			// The dequeued item is no longer visible to the shutdown drain.
			// Give its transaction a bounded chance to finish across cancellation.
			writeCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), tailFlushTimeout)
			s.persistRequestTrace(writeCtx, item)
			cancel()
			if ctx.Err() != nil {
				tailCtx, stop := context.WithTimeout(context.Background(), tailFlushTimeout)
				s.flushRequestTraceTail(tailCtx)
				stop()
				return
			}
		}
	}
}

func (s *Service) flushRequestTraceTail(ctx context.Context) {
	for {
		select {
		case <-ctx.Done():
			return
		case item := <-s.traceQueue:
			s.persistRequestTrace(ctx, item)
		default:
			return
		}
	}
}

func (s *Service) persistRequestTrace(ctx context.Context, item queuedRequestTrace) {
	if item.Bytes > 0 {
		defer s.traceQueuedBytes.Add(-item.Bytes)
	}
	repo, ok := s.repo.(RequestTraceRepository)
	if !ok {
		item.Event.TraceDropped = "repository_unsupported"
		s.enqueueRequestEvent(item.Event)
		return
	}
	event := s.normalizeRequestInput(item.Event)
	item.Trace.Attempts, _ = event.Detail["attempt_refs"].([]requestmonitoring.AttemptRef)
	if event.ErrorCode != "" {
		item.Trace.Final.ErrorCode = event.ErrorCode
	}
	if item.Trace.Final.Message == "" {
		item.Trace.Final.Message = event.Message
	}
	if item.Trace.RequestHeaders == nil {
		item.Trace.RequestHeaders = http.Header{"Content-Type": {"application/json"}}
	}
	stored, err := encodeRequestTrace(item.Trace)
	if err != nil {
		slog.Warn("monitor_request_trace_encode_failed", "error", err)
		s.workerFault("trace_encode_failed", "Trace encoding failed")
		event.Detail["trace_dropped"] = "encode_failed"
		if flushErr := s.flushRequestBatch(ctx, []QueuedRequestEvent{event}); flushErr != nil {
			slog.Warn("monitor_request_trace_event_fallback_failed", "error", flushErr)
		}
		return
	}
	// The trace and chain commit together. Keep a pristine fallback for a
	// failed transaction; a queued or encoded trace is not a written trace.
	written := event
	written.TraceHash = stored.Hash
	written.UpdatedAt = time.Now().UTC()
	written.Events = append(event.Events, monitoring.ChainEvent{Kind: monitoring.TraceWritten, At: written.UpdatedAt})
	if err := repo.UpsertRequestTrace(ctx, stored, written); err != nil {
		slog.Warn("monitor_request_trace_persist_failed", "trace_hash", stored.Hash, "error", err)
		s.workerFault("trace_persist_failed", "Trace persistence failed")
		event.Detail["trace_dropped"] = "persist_failed"
		if flushErr := s.flushRequestBatch(ctx, []QueuedRequestEvent{event}); flushErr != nil {
			slog.Warn("monitor_request_trace_event_fallback_failed", "error", flushErr)
		}
		return
	}
	s.flushedEvents.Add(1)
	s.broadcastMonitorChanged("request_trace_recorded")
}
