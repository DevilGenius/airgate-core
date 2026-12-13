package monitor

import (
	"strconv"

	rm "github.com/DevilGenius/airgate-core/internal/requestmonitoring"
)

// All dynamic allocation and sanitization of the persisted projection is done
// by the consumer. Only whitelisted, bounded native fields bypass generic map
// traversal. The optional extension map still runs through the same sanitizer.
func projectRequestDetail(in *rm.EventInput) map[string]any {
	capacity := 8
	if in.Stage != "" {
		capacity = 22
	}
	var detail map[string]any
	if len(in.Detail) == 0 && in.RequestPath == "" {
		detail = make(map[string]any, capacity)
	} else {
		detail = sanitizeDetailSized(detailWithRequestPath(in.Detail, in.RequestPath), capacity)
	}
	r := &in.Report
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
	return detail
}
