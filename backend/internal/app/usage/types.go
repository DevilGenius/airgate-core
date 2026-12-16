package usage

import (
	"context"
	"time"
)

// ListFilter 使用记录列表筛选。
type ListFilter struct {
	Page     int
	PageSize int
	BeforeID int64
	Snapshot string
	// PageIDs is set only by the pagination service, never bound from HTTP input.
	PageIDs   []int64
	UserID    *int64
	APIKeyID  *int64
	AccountID *int64
	// AccountSearch 仅用于管理员按上游凭证名称或邮箱筛选使用记录。
	AccountSearch string
	GroupID       *int64
	Platform      string
	Model         string
	StartDate     string
	EndDate       string
	TZ            string // IANA 时区名，用于解析 StartDate/EndDate
	// ScopedToKey 标记当前查询是被某个 API Key（end customer）发起的。
	// handler 必须根据 CtxKeyAPIKeyID 强制设置 APIKeyID 并打开此标志，
	// 后续 mapper 据此切换到 CustomerUsageLogResp，避免泄漏平台真实成本。
	ScopedToKey        bool
	RequestedModelOnly bool // 普通用户与 API Key 按请求模型筛选，管理员按实际模型筛选。
}

// StatsFilter 聚合统计筛选。
type StatsFilter struct {
	UserID             *int64
	APIKeyID           *int64
	AccountSearch      string
	Platform           string
	Model              string
	StartDate          string
	EndDate            string
	TZ                 string // IANA 时区名，用于解析 StartDate/EndDate
	ScopedToKey        bool   // 与 ListFilter.ScopedToKey 同义
	RequestedModelOnly bool
}

// TrendFilter 趋势统计筛选。
type TrendFilter struct {
	StatsFilter
	Granularity        string
	DefaultRecentHours int
}

// LogRecord 使用记录领域对象。
type LogRecord struct {
	ID                    int64
	UserID                int64
	UserEmail             string
	UserDeleted           bool
	APIKeyID              int64
	APIKeyName            string
	APIKeyHint            string
	APIKeyDeleted         bool
	AccountID             int64
	AccountName           string
	AccountEmail          string
	AccountType           string
	AccountDeleted        bool
	GroupID               int64
	Platform              string
	Model                 string
	InputTokens           int
	OutputTokens          int
	CachedInputTokens     int
	CacheCreationTokens   int
	ReasoningOutputTokens int
	InputPrice            float64
	OutputPrice           float64
	CachedInputPrice      float64
	CacheCreationPrice    float64
	InputCost             float64
	OutputCost            float64
	CachedInputCost       float64
	CacheCreationCost     float64
	TotalCost             float64
	ActualCost            float64 // 平台真实成本（用户扣费）
	BilledCost            float64 // 客户账面消耗（reseller 销售管道）
	AccountCost           float64 // 账号实际成本（账号管理统计专用）
	RateMultiplier        float64 // 快照：本次生效的平台计费倍率
	SellRate              float64 // 快照：本次生效的销售倍率（0 表示客户侧免费，1 表示不加价）
	AccountRateMultiplier float64 // 快照：本次生效的 account_rate
	ServiceTier           string
	Stream                bool
	DurationMs            int64
	FirstEventMs          int64
	FirstTokenMs          int64
	WSDialMs              int64
	UserAgent             string
	IPAddress             string
	Endpoint              string
	ReasoningEffort       string
	UsageMetadata         map[string]string
	CreatedAt             string
}

// ListResult 使用记录列表结果。
type ListResult struct {
	List       []LogRecord
	Total      int64
	Page       int
	PageSize   int
	HasMore    bool
	NextCursor *int64
	TotalExact bool
}

// PaginationInfo describes an exact browsing snapshot, prepared independently
// from the latest-records request so counting never delays the first table rows.
type PaginationInfo struct {
	Status     string    `json:"status"`
	Snapshot   string    `json:"snapshot,omitempty"`
	Total      int64     `json:"total"`
	CreatedAt  time.Time `json:"created_at,omitempty"`
	ExpiresAt  time.Time `json:"expires_at,omitempty"`
	Refreshing bool      `json:"refreshing,omitzero"`
}

type PaginationRepository interface {
	BuildPageIndex(context.Context, ListFilter) (*PageIndex, error)
}

// Summary 汇总统计。
// BilledCost 仅在 reseller / customer scope 的查询里被前端使用；
// admin 视图通过 mapper 不暴露此字段。
type Summary struct {
	TotalRequests   int64
	TotalTokens     int64
	TotalCost       float64
	TotalActualCost float64
	TotalBilledCost float64
}

// ModelStats 按模型统计。
type ModelStats struct {
	Model      string `json:"model"`
	Requests   int64  `json:"requests"`
	Tokens     int64  `json:"tokens"`
	TotalCost  float64
	ActualCost float64
	BilledCost float64
}

// UserStats 按用户统计。
type UserStats struct {
	UserID     int64  `json:"user_id"`
	Email      string `json:"email"`
	Requests   int64  `json:"requests"`
	Tokens     int64  `json:"tokens"`
	TotalCost  float64
	ActualCost float64
	BilledCost float64
}

// AccountStats 按账号统计。
type AccountStats struct {
	AccountID  int64  `json:"account_id"`
	Name       string `json:"name"`
	Requests   int64  `json:"requests"`
	Tokens     int64  `json:"tokens"`
	TotalCost  float64
	ActualCost float64
	BilledCost float64
}

// GroupStats 按分组统计。
type GroupStats struct {
	GroupID    int64  `json:"group_id"`
	Name       string `json:"name"`
	Requests   int64  `json:"requests"`
	Tokens     int64  `json:"tokens"`
	TotalCost  float64
	ActualCost float64
	BilledCost float64
}

// StatsResult 管理员统计结果。
type StatsResult struct {
	Summary
	ByModel   []ModelStats
	ByUser    []UserStats
	ByAccount []AccountStats
	ByGroup   []GroupStats
}

// UserStatsResult 当前用户统计页需要的完整聚合结果。
type UserStatsResult struct {
	Summary Summary
	ByModel []ModelStats
}

// TrendEntry 趋势聚合的原始项。
type TrendEntry struct {
	CreatedAt           string  `json:"created_at"`
	InputTokens         int64   `json:"input_tokens"`
	OutputTokens        int64   `json:"output_tokens"`
	CachedInputTokens   int64   `json:"cached_input_tokens"`
	CacheCreationTokens int64   `json:"cache_creation_tokens"`
	ActualCost          float64 `json:"actual_cost"`
	StandardCost        float64 `json:"standard_cost"`
	BilledCost          float64 `json:"billed_cost"`
}

// TrendBucket 趋势时间桶。
type TrendBucket struct {
	Time          string  `json:"time"`
	InputTokens   int64   `json:"input_tokens"`
	OutputTokens  int64   `json:"output_tokens"`
	CacheCreation int64   `json:"cache_creation"`
	CacheRead     int64   `json:"cache_read"`
	ActualCost    float64 `json:"actual_cost"`
	StandardCost  float64 `json:"standard_cost"`
	BilledCost    float64 `json:"billed_cost,omitzero"`
}

// Repository 使用记录仓储接口。
type Repository interface {
	ListUser(context.Context, int64, ListFilter) ([]LogRecord, bool, *int64, error)
	ListAdmin(context.Context, ListFilter) ([]LogRecord, bool, *int64, error)
	SummaryUser(context.Context, int64, StatsFilter) (Summary, error)
	SummaryAdmin(context.Context, StatsFilter) (Summary, error)
	StatsByModel(context.Context, StatsFilter) ([]ModelStats, error)
	StatsByUser(context.Context, StatsFilter) ([]UserStats, error)
	StatsByAccount(context.Context, StatsFilter) ([]AccountStats, error)
	StatsByGroup(context.Context, StatsFilter) ([]GroupStats, error)
	TrendEntries(context.Context, TrendFilter) ([]TrendEntry, error)
}
