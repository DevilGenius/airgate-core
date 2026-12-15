package monitor

import (
	"slices"
	"strconv"

	"github.com/DevilGenius/airgate-core/internal/monitoring"
	rm "github.com/DevilGenius/airgate-core/internal/requestmonitoring"
)

// All dynamic allocation and sanitization of the persisted projection is done
// by the consumer. Only whitelisted, bounded native fields bypass generic map
// traversal. The optional extension map still runs through the same sanitizer.
func projectRequestDetail(in *rm.EventInput) map[string]any {
	capacity := 12
	if in.Stage != "" {
		capacity = 26
	}
	var detail map[string]any
	if len(in.Detail) == 0 && in.RequestPath == "" {
		detail = make(map[string]any, capacity)
	} else {
		detail = sanitizeDetailSized(detailWithRequestPath(in.Detail, in.RequestPath), capacity)
	}
	r := &in.Report
	var outcomeKind string
	var reason string
	if len(r.Errors) != 0 {
		// Keep retries visible even on a successful root, without a per-row
		// ledger lookup. Never mutate the producer's snapshot or copy raw JSON.
		problems := slices.Clone(r.Errors)
		for i := range problems {
			p := &problems[i]
			p.Type = truncateString(scrubText(p.Type), maxCodeLength)
			p.Code = truncateString(scrubText(p.Code), maxCodeLength)
			p.Model = truncateString(scrubText(p.Model), maxPlatformLength)
			p.Param = truncateString(scrubText(p.Param), 256)
			p.RequestID = truncateString(scrubText(p.RequestID), maxRequestIDLength)
			p.Message = truncateString(scrubText(p.Message), 2048)
		}
		detail["errors"] = problems
		last := problems[len(problems)-1]
		outcomeKind = last.Class
		reason = last.Diagnostic()
		if in.Message == "" {
			in.Message = last.Message
			if in.Message == "" {
				in.Message = reason
			}
		}
	}
	if outcomeKind == "" && r.FailureClass != "" {
		outcomeKind = r.FailureClass
	}
	if reason == "" && in.Message != "" {
		reason = in.Message
	}
	if outcomeKind != "" {
		detail["outcome_kind"] = truncateString(scrubText(outcomeKind), maxCodeLength)
	}
	if reason != "" {
		detail["reason"] = truncateString(scrubText(reason), maxMessageLength)
	}
	if in.GroupNameSnapshot != "" {
		detail["group_name"] = truncateString(scrubText(in.GroupNameSnapshot), maxSnapshotLength)
	}
	if in.Stage != "" {
		detail["stage"] = truncateString(scrubText(in.Stage), maxCodeLength)
		detail["protocol"] = truncateString(scrubText(in.Protocol), maxCodeLength)
		detail["stream"], detail["output_written"] = in.Stream, in.OutputWritten
		if in.WireStatus > 0 {
			detail["wire_status"] = in.WireStatus
		}
		if in.BundleID != 0 {
			detail["bundle_id"] = in.BundleID
		}
		if in.Operation != "" {
			detail["operation"] = truncateString(scrubText(in.Operation), maxCodeLength)
		}
		if in.PendingReconciliation {
			detail["pending_reconciliation"] = true
		}
	}
	if in.TraceDropped != "" {
		detail["trace_dropped"] = in.TraceDropped
	}
	detail["journal_started"], detail["blocked_count"] = r.Started, r.Blocked
	if r.Count() > 0 {
		detail["first_event_ms"] = r.FirstEventMS
		detail["effective_model"] = truncateString(scrubText(r.EffectiveModel), maxMessageLength)
		detail["execution_model"] = truncateString(scrubText(r.ExecutionModel), maxMessageLength)
	}
	// No JSON round trip, no generic five-element truncation, and one shared
	// reference slice for the row and (only for failed requests) trace encoder.
	var refs []rm.AttemptRef
	if n := r.Count(); n > 0 {
		refs = make([]rm.AttemptRef, 0, n)
		if len(r.Prior) > 0 {
			accounts := make([]int, 0, n-1)
			statuses := make([]int, 0, n-1)
			for _, d := range r.Prior {
				refs = append(refs, d.AttemptRef)
				if id, err := strconv.Atoi(d.AccountID); err == nil && id > 0 {
					accounts = append(accounts, id)
				}
				if d.HTTPStatus > 0 {
					statuses = append(statuses, d.HTTPStatus)
				}
			}
			if len(accounts) > 0 {
				detail["prior_accounts"] = accounts
			}
			if len(statuses) > 0 {
				detail["prior_statuses"] = statuses
			}
		}
		refs = append(refs, r.Last.AttemptRef)
	}
	completed, retries, repairs := 0, 0, 0
	for _, ref := range refs {
		if ref.Completed {
			completed++
		}
		switch ref.Kind {
		case "retry":
			retries++
		case "repair":
			repairs++
		}
	}
	detail["attempt_refs"] = refs
	detail["attempt_count"], detail["completed_count"] = len(refs), completed
	detail["retry_count"], detail["repair_count"] = retries, repairs
	detail["total_attempts"], detail["total_retries"] = len(refs), retries
	return detail
}

// Compact labels are dispatch observations, never the root HTTP status.
// IDs, metering and route details remain in the on-demand journal view.
type chainStep struct {
	Kind       string `json:"kind"`
	Status     string `json:"status"`
	HTTPStatus int    `json:"upstream_status,omitzero"`
	DurationMS int64  `json:"duration_ms"`
	AccountID  string `json:"account_id"`
	Name       string `json:"account_name,omitempty"`
}

func projectChain(out *RequestEvent, in *rm.EventInput) {
	r := &in.Report
	out.Events = []monitoring.ChainEvent{}
	steps := make([]chainStep, 0, r.Count())
	add := func(d rm.Dispatch) {
		status := d.Status
		if d.Completed {
			status = "succeeded"
		} else if status == "" || status == "completed" {
			status = "failed"
		}
		if d.Kind == "retry" {
			out.RetryCount++
		}
		steps = append(steps, chainStep{Kind: d.Kind, Status: status, HTTPStatus: d.HTTPStatus, DurationMS: d.DurationMS, AccountID: d.AccountID, Name: truncateString(scrubText(d.AccountName), maxSnapshotLength)})
		if !d.DisabledAt.IsZero() {
			out.Events = append(out.Events, monitoring.ChainEvent{Kind: monitoring.AccountDisabled, At: d.DisabledAt, Attempt: len(steps), AccountID: d.AccountID})
		}
	}
	if r.Count() > 0 {
		for _, d := range r.Prior {
			add(d)
		}
		add(r.Last)
	}
	out.Detail["steps"] = steps
	if r.NoUpstream && in.Type == rm.TypeFailed {
		out.Events = append(out.Events, monitoring.ChainEvent{Kind: monitoring.NoUpstream, At: out.CreatedAt})
	}
	if in.PendingReconciliation || r.NeedsReconciliation {
		out.Events = append(out.Events, monitoring.ChainEvent{Kind: monitoring.PendingReconciliation, At: out.CreatedAt})
	}
}
