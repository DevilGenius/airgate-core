package monitor

import (
	"github.com/DevilGenius/airgate-core/internal/requestmonitoring"
	"github.com/DevilGenius/airgate-sdk/execution"
)

// RequestSummary covers recorded terminal events in the last hour, not all
// ingress calls. Repairs are not fresh retries.
type RequestSummary struct {
	Events    int64 `json:"events"`
	Requests  int64 `json:"requests"`
	Succeeded int64 `json:"succeeded"`
	Failed    int64 `json:"failed"`
	Rejected  int64 `json:"rejected"`
	Canceled  int64 `json:"canceled"`
	Attempts  int64 `json:"attempts"`
	Completed int64 `json:"completed"`
	Retries   int64 `json:"retries"`
	Repairs   int64 `json:"repairs"`
	Blocked   int64 `json:"blocked"`
}

// ExecutionAttempt is a read-only allowlist, not a serialization of the ledger.
// In particular, never return provider messages, identity or opaque attributes.
type ExecutionAttempt struct {
	requestmonitoring.AttemptRef
	RouteID        string              `json:"route_id"`
	Layer          int                 `json:"layer"`
	Platform       string              `json:"platform"`
	AccountID      string              `json:"account_id"`
	Protocol       string              `json:"protocol"`
	EffectiveModel string              `json:"effective_model"`
	ExecutionModel string              `json:"execution_model"`
	Status         string              `json:"status"`
	Evidence       string              `json:"evidence"`
	FailureClass   string              `json:"failure_class,omitempty"`
	FailureScope   string              `json:"failure_scope,omitempty"`
	HTTPStatus     int                 `json:"upstream_status,omitzero"`
	Timing         execution.Timing    `json:"timing"`
	MeterState     string              `json:"meter_state"`
	MeterScheme    string              `json:"meter_scheme,omitempty"`
	Usage          []map[string]string `json:"usage,omitempty"`
}
