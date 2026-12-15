package dto

import (
	"encoding/json/jsontext"

	appmonitor "github.com/DevilGenius/airgate-core/internal/app/monitor"
	"github.com/DevilGenius/airgate-core/internal/monitoring"
)

// MonitorListQuery describes admin monitor event list filters.
type MonitorListQuery struct {
	Search          string `form:"q" binding:"max=128"`
	Status          string `form:"status"`
	Severity        string `form:"severity"`
	Type            string `form:"type"`
	Source          string `form:"source"`
	SubjectType     string `form:"subject_type"`
	AccountID       *int   `form:"account_id"`
	Platform        string `form:"platform"`
	PluginID        string `form:"plugin_id"`
	TaskType        string `form:"task_type"`
	ErrorCode       string `form:"error_code"`
	From            string `form:"from"`
	To              string `form:"to"`
	Limit           int    `form:"limit" binding:"omitempty,min=1,max=100"`
	Cursor          string `form:"cursor"`
	CursorUpdatedAt string `form:"cursor_updated_at"`
	CursorID        int    `form:"cursor_id"`
}

// MonitorEventResp is one monitor event response row.
type MonitorEventResp struct {
	Occurrences         int64                  `json:"occurrences"`
	ID                  int                    `json:"id"`
	Type                string                 `json:"type"`
	Severity            string                 `json:"severity"`
	Status              string                 `json:"status"`
	RecoveryMode        string                 `json:"recovery_mode"`
	Source              string                 `json:"source"`
	SubjectType         string                 `json:"subject_type"`
	SubjectID           string                 `json:"subject_id"`
	Hash                string                 `json:"hash"`
	Title               string                 `json:"title"`
	Message             string                 `json:"message"`
	AccountID           *int                   `json:"account_id,omitzero"`
	AccountNameSnapshot string                 `json:"account_name_snapshot,omitempty"`
	Platform            string                 `json:"platform,omitempty"`
	PluginID            string                 `json:"plugin_id,omitempty"`
	TaskType            string                 `json:"task_type,omitempty"`
	ErrorCode           string                 `json:"error_code,omitempty"`
	CreatedAt           string                 `json:"created_at"`
	UpdatedAt           string                 `json:"updated_at"`
	ResolvedAt          *string                `json:"resolved_at,omitzero"`
	AutoResolveAt       *string                `json:"auto_resolve_at,omitzero"`
	ExpiresAt           string                 `json:"expires_at"`
	Detail              map[string]interface{} `json:"detail,omitempty"`
}

// MonitorCursorResp is the cursor for updated_at desc, id desc ordering.
type MonitorCursorResp struct {
	UpdatedAt string `json:"updated_at"`
	ID        int    `json:"id"`
}

// MonitorListResp is a cursor-paged monitor event list.
type MonitorListResp struct {
	List       []MonitorEventResp `json:"list"`
	HasMore    bool               `json:"has_more"`
	NextCursor *MonitorCursorResp `json:"next_cursor,omitzero"`
}

// MonitorRequestListQuery describes admin request monitor event list filters.
type MonitorRequestListQuery struct {
	EventKind       string `form:"event" binding:"omitempty,oneof=account_disabled no_available_upstream pending_reconciliation trace_written none"`
	Sort            string `form:"sort" binding:"omitempty,oneof=started_at finished_at"`
	Search          string `form:"q" binding:"max=128"`
	Execution       string `form:"execution" binding:"omitempty,oneof=retried not_retried no_upstream"`
	Retried         bool   `form:"retried"`
	ID              int    `form:"id" binding:"omitempty,gt=0"`
	Compact         bool   `form:"compact"`
	RequestID       string `form:"request_id"`
	Severity        string `form:"severity"`
	Type            string `form:"type"`
	Source          string `form:"source"`
	APIKeyID        *int   `form:"api_key_id"`
	UserID          *int   `form:"user_id"`
	GroupID         *int   `form:"group_id"`
	AccountID       *int   `form:"account_id"`
	Platform        string `form:"platform"`
	PluginID        string `form:"plugin_id"`
	Method          string `form:"method"`
	Endpoint        string `form:"endpoint"`
	Model           string `form:"model"`
	HTTPStatus      string `form:"http_status"`
	UpstreamStatus  *int   `form:"upstream_status"`
	ErrorCode       string `form:"error_code"`
	From            string `form:"from"`
	To              string `form:"to"`
	Limit           int    `form:"limit" binding:"omitempty,min=1,max=100"`
	Cursor          string `form:"cursor"`
	CursorCreatedAt string `form:"cursor_created_at"`
	CursorID        int    `form:"cursor_id"`
}

// MonitorRequestEventResp is one request monitor event response row.
type MonitorRequestEventResp struct {
	StartedAt           string                        `json:"started_at"`
	FinishedAt          string                        `json:"finished_at"`
	UpdatedAt           string                        `json:"updated_at"`
	Events              []monitoring.ChainEvent       `json:"events"`
	Attempts            []appmonitor.ExecutionAttempt `json:"attempts,omitempty"`
	Settlement          string                        `json:"settlement,omitempty"`
	ID                  int                           `json:"id"`
	Type                string                        `json:"type"`
	Severity            string                        `json:"severity"`
	Source              string                        `json:"source"`
	Hash                string                        `json:"hash"`
	TraceHash           string                        `json:"trace_hash,omitempty"`
	Fingerprint         string                        `json:"fingerprint,omitempty"`
	Title               string                        `json:"title"`
	Message             string                        `json:"message"`
	RequestID           string                        `json:"request_id,omitempty"`
	APIKeyID            *int                          `json:"api_key_id,omitzero"`
	APIKeyNameSnapshot  string                        `json:"api_key_name_snapshot,omitempty"`
	UserID              *int                          `json:"user_id,omitzero"`
	UserEmailSnapshot   string                        `json:"user_email_snapshot,omitempty"`
	GroupID             *int                          `json:"group_id,omitzero"`
	AccountID           *int                          `json:"account_id,omitzero"`
	AccountNameSnapshot string                        `json:"account_name_snapshot,omitempty"`
	Platform            string                        `json:"platform,omitempty"`
	PluginID            string                        `json:"plugin_id,omitempty"`
	Method              string                        `json:"method,omitempty"`
	Endpoint            string                        `json:"endpoint,omitempty"`
	Model               string                        `json:"model,omitempty"`
	HTTPStatus          *int                          `json:"http_status,omitzero"`
	UpstreamStatus      *int                          `json:"upstream_status,omitzero"`
	ErrorCode           string                        `json:"error_code,omitempty"`
	DurationMS          int64                         `json:"duration_ms,omitzero"`
	CreatedAt           string                        `json:"created_at"`
	ExpiresAt           string                        `json:"expires_at"`
	Detail              map[string]interface{}        `json:"detail,omitempty"`
}

// MonitorRequestCursorResp is the cursor for created_at desc, id desc ordering.
type MonitorRequestCursorResp struct {
	CreatedAt string `json:"created_at"`
	ID        int    `json:"id"`
}

// MonitorRequestListResp is a cursor-paged request monitor event list.
type MonitorRequestListResp struct {
	List       []MonitorRequestEventResp `json:"list"`
	HasMore    bool                      `json:"has_more"`
	NextCursor *MonitorRequestCursorResp `json:"next_cursor,omitzero"`
}

// MonitorRequestClearResp is returned after clearing request monitor rows.
type MonitorRequestClearResp struct {
	Deleted int `json:"deleted"`
}

// MonitorRuntimeFeatureStateResp is the persisted runtime feature state.
type MonitorRuntimeFeatureStateResp struct {
	RequestTraceEnabled bool `json:"request_trace_enabled"`
	TextHashEnabled     bool `json:"text_hash_enabled"`
	ImageHashEnabled    bool `json:"image_hash_enabled"`
}

// MonitorRuntimeFeatureUpdateReq changes one or more runtime features.
type MonitorRuntimeFeatureUpdateReq struct {
	RequestTraceEnabled *bool `json:"request_trace_enabled"`
	TextHashEnabled     *bool `json:"text_hash_enabled"`
	ImageHashEnabled    *bool `json:"image_hash_enabled"`
}

// MonitorRequestTraceResp is one verified, decompressed raw request trace.
type MonitorRequestTraceResp struct {
	Hash           string         `json:"hash"`
	HashAlgorithm  string         `json:"hash_algorithm"`
	SchemaVersion  int            `json:"schema_version"`
	Encoding       string         `json:"encoding"`
	RawSize        int64          `json:"raw_size"`
	CompressedSize int64          `json:"compressed_size"`
	SeenCount      int64          `json:"seen_count"`
	FirstSeenAt    string         `json:"first_seen_at"`
	LastSeenAt     string         `json:"last_seen_at"`
	Payload        jsontext.Value `json:"payload"`
}

// MonitorTypeCountResp is a grouped count row.
type MonitorTypeCountResp struct {
	Type  string `json:"type"`
	Count int64  `json:"count"`
}

// MonitorSubjectCountResp is a top API key/account row.
type MonitorSubjectCountResp struct {
	ID    int    `json:"id"`
	Name  string `json:"name"`
	Count int64  `json:"count"`
}

// MonitorSummaryResp is the admin monitor overview.
type MonitorSummaryResp struct {
	ChecksActive        int64                     `json:"checks_active"`
	ServiceActive       int64                     `json:"service_active"`
	ActiveTotal         int64                     `json:"active_total"`
	CriticalTotal       int64                     `json:"critical_total"`
	CriticalActiveTotal int64                     `json:"critical_active_total"`
	ErrorTotal          int64                     `json:"error_total"`
	ErrorActiveTotal    int64                     `json:"error_active_total"`
	WarningTotal        int64                     `json:"warning_total"`
	WarningActiveTotal  int64                     `json:"warning_active_total"`
	Warning5MTotal      int64                     `json:"warning_5m_total"`
	Warning1HTotal      int64                     `json:"warning_1h_total"`
	InfoTotal           int64                     `json:"info_total"`
	InfoActiveTotal     int64                     `json:"info_active_total"`
	Info5MTotal         int64                     `json:"info_5m_total"`
	Info1HTotal         int64                     `json:"info_1h_total"`
	ByType              []MonitorTypeCountResp    `json:"by_type"`
	TopAccounts         []MonitorSubjectCountResp `json:"top_accounts"`
	Recent              []MonitorEventResp        `json:"recent"`
}
