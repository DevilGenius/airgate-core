package dashboard

import (
	"context"
	"time"
)

// Repository 定义仪表盘域持久化接口。
type Repository interface {
	LoadStatsSnapshot(ctx context.Context, todayStart, oneMinAgo, tenMinAgo time.Time, userID int) (StatsSnapshot, error)
	ListTrendLogs(ctx context.Context, startTime, endTime time.Time, userID int) ([]TrendLog, error)
	ListAPIKeyTrendLogs(ctx context.Context, startTime, endTime time.Time, userID int, granularity string, loc *time.Location) ([]APIKeyTrendLog, error)
	LoadDistributionStats(ctx context.Context, startTime, endTime time.Time, userID int) (DistributionSnapshot, error)
}

// StatsSnapshot 表示从存储层读取的原始统计快照。
type StatsSnapshot struct {
	TotalAPIKeys            int64
	EnabledAPIKeys          int64
	TotalAccounts           int64
	EnabledAccounts         int64
	ClosedAccounts          int64
	ErrorAccounts           int64
	TotalUsers              int64
	NewUsersToday           int64
	TodayRequests           int64
	TodayImageRequests      int64
	TodayNonImageRequests   int64
	AllTimeRequests         int64
	TodayTokens             int64
	TodayCost               float64
	TodayStandardCost       float64
	TodayNonImageDurationMs int64
	TodayFirstEventRequests int64
	TodayFirstEventMs       int64
	TodayFirstTokenRequests int64
	TodayFirstTokenMs       int64
	TodayImageDurationMs    int64
	ActiveUsers             int64
	AllTimeTokens           int64
	AllTimeCost             float64
	AllTimeStandardCost     float64
	RecentRequests1M        int64
	RecentTokens1M          int64
	RecentRequests10M       int64
	RecentTokens10M         int64
	RecentAccountCost1M     float64
	RecentAccountCost10M    float64
	UsageEstimates          []UsageEstimate
}

// Stats 表示仪表盘统计结果。
type Stats struct {
	TotalAPIKeys            int64
	EnabledAPIKeys          int64
	TotalAccounts           int64
	EnabledAccounts         int64
	ClosedAccounts          int64
	ErrorAccounts           int64
	TodayRequests           int64
	TodayImageRequests      int64
	AllTimeRequests         int64
	TotalUsers              int64
	NewUsersToday           int64
	TodayTokens             int64
	TodayCost               float64
	TodayStandardCost       float64
	AllTimeTokens           int64
	AllTimeCost             float64
	AllTimeStandardCost     float64
	RPM1M                   float64
	TPM1M                   float64
	RPM10M                  float64
	TPM10M                  float64
	TPMPerRPMCoefficient1M  float64
	TPMPerRPMCoefficient10M float64
	AvgFirstEventMs         float64
	AvgFirstTokenMs         float64
	AvgDurationMs           float64
	AvgImageDurationMs      float64
	ActiveUsers             int64
	AccountCostPerMinute1M  float64
	AccountCostPerMinute10M float64
	UsageEstimates          []UsageEstimate
}

// UsageEstimate 表示非 Free 账号短期总量和其中的 5h 部分。
type UsageEstimate struct {
	Plan    string
	Windows []UsageEstimateWindow
}

// UsageEstimateWindow 表示一个套餐池窗口的有效性、日增长、总容量和剩余成本估值。
type UsageEstimateWindow struct {
	AccountCount       int
	Window             string
	Status             string
	DailyGrowthPercent float64 // 正数的当日累计用量增长（已消耗百分比增量）
	FullCost           float64
	RemainingCost      *float64
	// RemainingMinutes 在 Status=ready 且仍有剩余标准额度时为空，表示可用时长无上限。
	RemainingMinutes *float64
}

// TrendQuery 表示趋势查询参数。
type TrendQuery struct {
	Range       string
	Granularity string
	StartDate   string
	EndDate     string
	UserID      int
	TZ          string // IANA 时区名；为空时使用服务器本地时区
}

// Trend 表示仪表盘趋势结果。
type Trend struct {
	ModelDistribution   []ModelStats        `json:",omitzero"`
	UserRanking         []UserRanking       `json:",omitzero"`
	AccountDistribution []DistributionStats `json:",omitzero"`
	GroupDistribution   []DistributionStats `json:",omitzero"`
	TokenTrend          []TimeBucket        `json:",omitzero"`
	TopUsers            []UserTrend         `json:",omitzero"`
	TopAPIKeys          []APIKeyTrend       `json:",omitzero"`
}

// DistributionSnapshot 表示小时汇总中按上游凭证和分组聚合的统计。
type DistributionSnapshot struct {
	Accounts []DistributionStats
	Groups   []DistributionStats
}

// DistributionStats 表示一个上游凭证或分组的分布统计。
type DistributionStats struct {
	ID           int64
	Name         string
	Requests     int64
	Tokens       int64
	ActualCost   float64
	StandardCost float64
}

// TrendLog 表示趋势聚合所需的使用日志。
type TrendLog struct {
	UserID              int
	UserEmail           string
	Model               string
	Requests            int64
	InputTokens         int64
	OutputTokens        int64
	CachedInputTokens   int64
	CacheCreationTokens int64
	ActualCost          float64
	StandardCost        float64
	CreatedAt           time.Time
}

// APIKeyTrendLog 表示 API Key 小时汇总中的一条时间桶记录。
type APIKeyTrendLog struct {
	APIKeyID   int
	APIKeyName string
	Requests   int64
	Tokens     int64
	// BilledCost 是该时间桶内该 Key 的计费金额（sum(billed_cost)，已含 sell_rate）。
	BilledCost float64
	CreatedAt  time.Time
}

// ModelStats 表示模型分布统计。
type ModelStats struct {
	Model        string
	Requests     int64
	Tokens       int64
	ActualCost   float64
	StandardCost float64
}

// UserRanking 表示用户消费排行。
type UserRanking struct {
	UserID       int64
	Email        string
	Requests     int64
	Tokens       int64
	ActualCost   float64
	StandardCost float64
}

// TimeBucket 表示趋势时间桶。
type TimeBucket struct {
	Time          string
	InputTokens   int64
	OutputTokens  int64
	CachedInput   int64
	CacheCreation int64
	ActualCost    float64
	StandardCost  float64
}

// UserTrend 表示单个用户的趋势。
type UserTrend struct {
	UserID int64
	Email  string
	Trend  []UserTrendPoint
}

// UserTrendPoint 表示单个用户趋势点。
type UserTrendPoint struct {
	Time   string
	Tokens int64
}

// APIKeyTrend 表示单个 API Key 的 Top12 使用趋势。
type APIKeyTrend struct {
	APIKeyID int64
	Name     string
	Trend    []APIKeyTrendPoint
}

type APIKeyTrendPoint struct {
	Time   string
	Tokens int64
	// BilledCost 是该时间桶内该 Key 的计费金额，与 Tokens 同桶聚合，供仪表盘 Key Top 12 悬浮提示展示。
	BilledCost float64
}
