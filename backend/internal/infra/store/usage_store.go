package store

import (
	"context"
	"fmt"
	"sort"
	"strings"
	"time"

	"entgo.io/ent/dialect"
	"entgo.io/ent/dialect/sql"

	"github.com/DevilGenius/airgate-core/ent"
	entaccount "github.com/DevilGenius/airgate-core/ent/account"
	entgroup "github.com/DevilGenius/airgate-core/ent/group"
	"github.com/DevilGenius/airgate-core/ent/predicate"
	entusagelog "github.com/DevilGenius/airgate-core/ent/usagelog"
	entuser "github.com/DevilGenius/airgate-core/ent/user"
	appusage "github.com/DevilGenius/airgate-core/internal/app/usage"
	"github.com/DevilGenius/airgate-core/internal/pkg/timezone"
	"github.com/DevilGenius/airgate-core/internal/reporting"
)

// UsageStore 使用 Ent 实现使用记录仓储。
type UsageStore struct {
	db *ent.Client
}

var usageLogListFields = []string{
	entusagelog.FieldID,
	entusagelog.FieldPlatform,
	entusagelog.FieldModel,
	entusagelog.FieldInputTokens,
	entusagelog.FieldOutputTokens,
	entusagelog.FieldCachedInputTokens,
	entusagelog.FieldCacheCreationTokens,
	entusagelog.FieldReasoningOutputTokens,
	entusagelog.FieldInputPrice,
	entusagelog.FieldOutputPrice,
	entusagelog.FieldCachedInputPrice,
	entusagelog.FieldCacheCreationPrice,
	entusagelog.FieldInputCost,
	entusagelog.FieldOutputCost,
	entusagelog.FieldCachedInputCost,
	entusagelog.FieldCacheCreationCost,
	entusagelog.FieldTotalCost,
	entusagelog.FieldActualCost,
	entusagelog.FieldBilledCost,
	entusagelog.FieldAccountCost,
	entusagelog.FieldRateMultiplier,
	entusagelog.FieldSellRate,
	entusagelog.FieldAccountRateMultiplier,
	entusagelog.FieldServiceTier,
	entusagelog.FieldStream,
	entusagelog.FieldDurationMs,
	entusagelog.FieldFirstEventMs,
	entusagelog.FieldFirstTokenMs,
	entusagelog.FieldWsDialMs,
	entusagelog.FieldUserAgent,
	entusagelog.FieldIPAddress,
	entusagelog.FieldEndpoint,
	entusagelog.FieldReasoningEffort,
	entusagelog.FieldUsageMetadata,
	entusagelog.FieldUserIDSnapshot,
	entusagelog.FieldUserEmailSnapshot,
	entusagelog.FieldCreatedAt,
	entusagelog.APIKeyColumn,
	entusagelog.AccountColumn,
	entusagelog.GroupColumn,
	entusagelog.UserColumn,
}

// NewUsageStore 创建使用记录仓储。
func NewUsageStore(db *ent.Client) *UsageStore {
	return &UsageStore{db: db}
}

// ListUser 查询用户使用记录。
func (s *UsageStore) ListUser(ctx context.Context, userID int64, filter appusage.ListFilter) ([]appusage.LogRecord, bool, *int64, error) {
	filter.RequestedModelOnly = true
	query := s.db.UsageLog.Query().
		Where(usageUserPredicate(userID))
	query = applyUsageListFilter(query, filter)
	if filter.BeforeID > 0 {
		query = query.Where(entusagelog.IDLT(int(filter.BeforeID)))
	}

	logs, err := query.
		Select(usageLogListFields...).
		WithUser().
		WithAPIKey().
		WithAccount().
		WithGroup().
		Limit(filter.PageSize + 1).
		Order(ent.Desc(entusagelog.FieldID)).
		All(ctx)
	if err != nil {
		return nil, false, nil, err
	}

	return mapUsageLogPage(logs, filter.PageSize)
}

// ListAdmin 查询管理员使用记录。
func (s *UsageStore) ListAdmin(ctx context.Context, filter appusage.ListFilter) ([]appusage.LogRecord, bool, *int64, error) {
	query := s.db.UsageLog.Query()
	if filter.UserID != nil {
		query = query.Where(usageUserPredicate(*filter.UserID))
	}
	query = applyUsageListFilter(query, filter)
	if filter.BeforeID > 0 {
		query = query.Where(entusagelog.IDLT(int(filter.BeforeID)))
	}

	logs, err := query.
		Select(usageLogListFields...).
		WithUser().
		WithAPIKey().
		WithAccount().
		WithGroup().
		Limit(filter.PageSize + 1).
		Order(ent.Desc(entusagelog.FieldID)).
		All(ctx)
	if err != nil {
		return nil, false, nil, err
	}

	return mapUsageLogPage(logs, filter.PageSize)
}

func mapUsageLogPage(logs []*ent.UsageLog, pageSize int) ([]appusage.LogRecord, bool, *int64, error) {
	hasMore := len(logs) > pageSize
	if hasMore {
		logs = logs[:pageSize]
	}

	result := make([]appusage.LogRecord, 0, len(logs))
	for _, item := range logs {
		result = append(result, mapUsageLog(item))
	}

	var nextCursor *int64
	if hasMore && len(result) > 0 {
		cursor := result[len(result)-1].ID
		nextCursor = &cursor
	}
	return result, hasMore, nextCursor, nil
}

// SummaryUser 查询用户汇总统计。
func (s *UsageStore) SummaryUser(ctx context.Context, userID int64, filter appusage.StatsFilter) (appusage.Summary, error) {
	filter.RequestedModelOnly = true
	query := s.db.UsageLog.Query().
		Where(usageUserPredicate(userID))
	query = applyUsageStatsFilter(query, filter)
	return scanSummary(ctx, query)
}

// SummaryAdmin 查询管理员汇总统计。
func (s *UsageStore) SummaryAdmin(ctx context.Context, filter appusage.StatsFilter) (appusage.Summary, error) {
	if summary, handled, err := s.summaryAdminFromAPIKeyRollups(ctx, filter); handled {
		return summary, err
	}
	query := s.db.UsageLog.Query()
	if filter.UserID != nil {
		query = query.Where(usageUserPredicate(*filter.UserID))
	}
	query = applyUsageStatsFilter(query, filter)
	return scanSummary(ctx, query)
}

// StatsByModel 按模型分组统计。
func (s *UsageStore) StatsByModel(ctx context.Context, filter appusage.StatsFilter) ([]appusage.ModelStats, error) {
	query := s.db.UsageLog.Query()
	if filter.UserID != nil {
		query = query.Where(usageUserPredicate(*filter.UserID))
	}
	query = applyUsageStatsFilter(query, filter)

	var rows []struct {
		Model        string  `json:"model"`
		Count        int     `json:"count"`
		InputTokens  int64   `json:"input_tokens"`
		OutputTokens int64   `json:"output_tokens"`
		TotalCost    float64 `json:"total_cost"`
		ActualCost   float64 `json:"actual_cost"`
		BilledCost   float64 `json:"billed_cost"`
	}
	err := query.Aggregate(
		func(s *sql.Selector) string {
			model := s.C(entusagelog.FieldModel)
			if filter.RequestedModelOnly {
				model = requestedUsageModel(s)
			}
			s.GroupBy(model)
			return model + " AS model"
		},
		ent.Count(),
		ent.As(ent.Sum(entusagelog.FieldInputTokens), "input_tokens"),
		ent.As(ent.Sum(entusagelog.FieldOutputTokens), "output_tokens"),
		ent.As(ent.Sum(entusagelog.FieldTotalCost), "total_cost"),
		ent.As(ent.Sum(entusagelog.FieldActualCost), "actual_cost"),
		ent.As(ent.Sum(entusagelog.FieldBilledCost), "billed_cost"),
	).
		Scan(ctx, &rows)
	if err != nil {
		return nil, err
	}

	result := make([]appusage.ModelStats, 0, len(rows))
	for _, row := range rows {
		result = append(result, appusage.ModelStats{
			Model:      row.Model,
			Requests:   int64(row.Count),
			Tokens:     row.InputTokens + row.OutputTokens,
			TotalCost:  row.TotalCost,
			ActualCost: row.ActualCost,
			BilledCost: row.BilledCost,
		})
	}
	sort.Slice(result, func(i, j int) bool {
		if result[i].Requests == result[j].Requests {
			return result[i].Model < result[j].Model
		}
		return result[i].Requests > result[j].Requests
	})
	return result, nil
}

// StatsByUser 按用户分组统计。
func (s *UsageStore) StatsByUser(ctx context.Context, filter appusage.StatsFilter) ([]appusage.UserStats, error) {
	query := s.db.UsageLog.Query()
	if filter.UserID != nil {
		query = query.Where(usageUserPredicate(*filter.UserID))
	}
	query = applyUsageStatsFilter(query, filter)

	var rows []struct {
		UserID       int     `json:"user_id_snapshot"`
		Count        int     `json:"count"`
		InputTokens  int64   `json:"input_tokens"`
		OutputTokens int64   `json:"output_tokens"`
		TotalCost    float64 `json:"total_cost"`
		ActualCost   float64 `json:"actual_cost"`
		BilledCost   float64 `json:"billed_cost"`
		UserEmail    string  `json:"user_email_snapshot"`
	}
	err := query.GroupBy(entusagelog.FieldUserIDSnapshot).
		Aggregate(
			ent.Count(),
			ent.As(ent.Sum(entusagelog.FieldInputTokens), "input_tokens"),
			ent.As(ent.Sum(entusagelog.FieldOutputTokens), "output_tokens"),
			ent.As(ent.Sum(entusagelog.FieldTotalCost), "total_cost"),
			ent.As(ent.Sum(entusagelog.FieldActualCost), "actual_cost"),
			ent.As(ent.Sum(entusagelog.FieldBilledCost), "billed_cost"),
			ent.As(ent.Max(entusagelog.FieldUserEmailSnapshot), "user_email_snapshot"),
		).
		Scan(ctx, &rows)
	if err != nil {
		return nil, err
	}

	userIDs := make([]int, 0, len(rows))
	seenUserIDs := make(map[int]struct{}, len(rows))
	for _, row := range rows {
		if row.UserID > 0 && row.UserEmail == "" {
			if _, ok := seenUserIDs[row.UserID]; ok {
				continue
			}
			seenUserIDs[row.UserID] = struct{}{}
			userIDs = append(userIDs, row.UserID)
		}
	}
	emailMap := make(map[int]string)
	if len(userIDs) > 0 {
		users, err := s.db.User.Query().Where(entuser.IDIn(userIDs...)).All(ctx)
		if err != nil {
			return nil, err
		}
		for _, item := range users {
			emailMap[item.ID] = item.Email
		}
	}

	result := make([]appusage.UserStats, 0, len(rows))
	for _, row := range rows {
		result = append(result, appusage.UserStats{
			UserID:     int64(row.UserID),
			Email:      coalesceString(row.UserEmail, emailMap[row.UserID]),
			Requests:   int64(row.Count),
			Tokens:     row.InputTokens + row.OutputTokens,
			TotalCost:  row.TotalCost,
			ActualCost: row.ActualCost,
			BilledCost: row.BilledCost,
		})
	}
	sort.Slice(result, func(i, j int) bool {
		if result[i].Requests == result[j].Requests {
			return result[i].UserID < result[j].UserID
		}
		return result[i].Requests > result[j].Requests
	})
	return result, nil
}

// StatsByAccount 按账号分组统计。
func (s *UsageStore) StatsByAccount(ctx context.Context, filter appusage.StatsFilter) ([]appusage.AccountStats, error) {
	query := s.db.UsageLog.Query()
	if filter.UserID != nil {
		query = query.Where(usageUserPredicate(*filter.UserID))
	}
	query = applyUsageStatsFilter(query, filter)

	var rows []struct {
		AccountID    int     `json:"account_usage_logs"`
		Count        int     `json:"count"`
		InputTokens  int64   `json:"input_tokens"`
		OutputTokens int64   `json:"output_tokens"`
		TotalCost    float64 `json:"total_cost"`
		ActualCost   float64 `json:"actual_cost"`
		BilledCost   float64 `json:"billed_cost"`
	}
	err := query.GroupBy("account_usage_logs").
		Aggregate(
			ent.Count(),
			ent.As(ent.Sum(entusagelog.FieldInputTokens), "input_tokens"),
			ent.As(ent.Sum(entusagelog.FieldOutputTokens), "output_tokens"),
			ent.As(ent.Sum(entusagelog.FieldTotalCost), "total_cost"),
			ent.As(ent.Sum(entusagelog.FieldActualCost), "actual_cost"),
			ent.As(ent.Sum(entusagelog.FieldBilledCost), "billed_cost"),
		).
		Scan(ctx, &rows)
	if err != nil {
		return nil, err
	}

	accountIDs := make([]int, 0, len(rows))
	for _, row := range rows {
		if row.AccountID > 0 {
			accountIDs = append(accountIDs, row.AccountID)
		}
	}
	nameMap := make(map[int]string)
	if len(accountIDs) > 0 {
		accounts, err := s.db.Account.Query().Where(entaccount.IDIn(accountIDs...)).All(ctx)
		if err != nil {
			return nil, err
		}
		for _, item := range accounts {
			nameMap[item.ID] = item.Name
		}
	}

	result := make([]appusage.AccountStats, 0, len(rows))
	for _, row := range rows {
		result = append(result, appusage.AccountStats{
			AccountID:  int64(row.AccountID),
			Name:       nameMap[row.AccountID],
			Requests:   int64(row.Count),
			Tokens:     row.InputTokens + row.OutputTokens,
			TotalCost:  row.TotalCost,
			ActualCost: row.ActualCost,
			BilledCost: row.BilledCost,
		})
	}
	sort.Slice(result, func(i, j int) bool {
		if result[i].Requests == result[j].Requests {
			return result[i].AccountID < result[j].AccountID
		}
		return result[i].Requests > result[j].Requests
	})
	return result, nil
}

// StatsByGroup 按分组统计。
func (s *UsageStore) StatsByGroup(ctx context.Context, filter appusage.StatsFilter) ([]appusage.GroupStats, error) {
	query := s.db.UsageLog.Query()
	if filter.UserID != nil {
		query = query.Where(usageUserPredicate(*filter.UserID))
	}
	query = applyUsageStatsFilter(query, filter)

	var rows []struct {
		GroupID      int     `json:"group_usage_logs"`
		Count        int     `json:"count"`
		InputTokens  int64   `json:"input_tokens"`
		OutputTokens int64   `json:"output_tokens"`
		TotalCost    float64 `json:"total_cost"`
		ActualCost   float64 `json:"actual_cost"`
		BilledCost   float64 `json:"billed_cost"`
	}
	err := query.GroupBy("group_usage_logs").
		Aggregate(
			ent.Count(),
			ent.As(ent.Sum(entusagelog.FieldInputTokens), "input_tokens"),
			ent.As(ent.Sum(entusagelog.FieldOutputTokens), "output_tokens"),
			ent.As(ent.Sum(entusagelog.FieldTotalCost), "total_cost"),
			ent.As(ent.Sum(entusagelog.FieldActualCost), "actual_cost"),
			ent.As(ent.Sum(entusagelog.FieldBilledCost), "billed_cost"),
		).
		Scan(ctx, &rows)
	if err != nil {
		return nil, err
	}

	groupIDs := make([]int, 0, len(rows))
	for _, row := range rows {
		if row.GroupID > 0 {
			groupIDs = append(groupIDs, row.GroupID)
		}
	}
	nameMap := make(map[int]string)
	if len(groupIDs) > 0 {
		groups, err := s.db.Group.Query().Where(entgroup.IDIn(groupIDs...)).All(ctx)
		if err != nil {
			return nil, err
		}
		for _, item := range groups {
			nameMap[item.ID] = item.Name
		}
	}

	result := make([]appusage.GroupStats, 0, len(rows))
	for _, row := range rows {
		result = append(result, appusage.GroupStats{
			GroupID:    int64(row.GroupID),
			Name:       nameMap[row.GroupID],
			Requests:   int64(row.Count),
			Tokens:     row.InputTokens + row.OutputTokens,
			TotalCost:  row.TotalCost,
			ActualCost: row.ActualCost,
			BilledCost: row.BilledCost,
		})
	}
	sort.Slice(result, func(i, j int) bool {
		if result[i].Requests == result[j].Requests {
			return result[i].GroupID < result[j].GroupID
		}
		return result[i].Requests > result[j].Requests
	})
	return result, nil
}

// TrendEntries returns SQL-aggregated buckets, never raw usage entities.
func (s *UsageStore) TrendEntries(ctx context.Context, filter appusage.TrendFilter) ([]appusage.TrendEntry, error) {
	if filter.DefaultRecentHours > 24*366 || filter.DefaultRecentHours < 0 {
		return nil, reporting.ErrInvalidRange
	}
	granularity := filter.Granularity
	if granularity == "" {
		granularity = "day"
	}
	if granularity != "day" && granularity != "hour" {
		return nil, reporting.ErrInvalidRange
	}
	maxDays := 366
	if granularity == "hour" {
		maxDays = 31
	}
	from, until, err := reporting.Range(filter.StartDate, filter.EndDate, filter.TZ, time.Now(), time.Duration(filter.DefaultRecentHours)*time.Hour, maxDays)
	if err != nil {
		return nil, err
	}
	owner := "admin"
	if filter.UserID != nil {
		owner = fmt.Sprintf("user:%d", *filter.UserID)
	}
	ctx, release, err := reporting.Acquire(ctx, owner)
	if err != nil {
		return nil, err
	}
	defer release()
	query := s.db.UsageLog.Query()
	if filter.UserID != nil {
		query = query.Where(usageUserPredicate(*filter.UserID))
	}
	statsFilter := filter.StatsFilter
	statsFilter.StartDate, statsFilter.EndDate = "", ""
	query = applyUsageStatsFilter(query, statsFilter)
	query = query.Where(usageTimeRange(s.db.Driver().Dialect(), from, until))
	var result []appusage.TrendEntry
	err = query.Limit(1025).Aggregate(
		usageBucketTimestamp(s.db.Driver().Dialect(), granularity, from, until, timezone.Resolve(filter.TZ)),
		ent.As(usageLogSum(entusagelog.FieldInputTokens), "input_tokens"),
		ent.As(usageLogSum(entusagelog.FieldOutputTokens), "output_tokens"),
		ent.As(usageLogSum(entusagelog.FieldCachedInputTokens), "cached_input_tokens"),
		ent.As(usageLogSum(entusagelog.FieldCacheCreationTokens), "cache_creation_tokens"),
		ent.As(usageLogSum(entusagelog.FieldActualCost), "actual_cost"),
		ent.As(usageLogSum(entusagelog.FieldBilledCost), "billed_cost"),
		ent.As(usageLogSum(entusagelog.FieldTotalCost), "standard_cost"),
	).Scan(ctx, &result)
	if err != nil {
		return nil, err
	}
	if len(result) > 1024 {
		return nil, reporting.ErrTooManyGroups
	}
	return result, nil
}

func usageUserPredicate(userID int64) predicate.UsageLog {
	id := int(userID)
	// 新写入的 usage_log 都带 user_id_snapshot，因此先走快路径；
	// 仅对极少量历史老数据回退到 relation，避免 OR 直接把规划器打回全表扫。
	return entusagelog.Or(
		entusagelog.UserIDSnapshotEQ(id),
		entusagelog.And(
			entusagelog.UserIDSnapshotEQ(0),
			entusagelog.HasUserWith(entuser.IDEQ(id)),
		),
	)
}

func usageLogColumnEQ(column string, value int) predicate.UsageLog {
	return predicate.UsageLog(func(s *sql.Selector) {
		s.Where(sql.EQ(s.C(column), value))
	})
}

func coalesceString(primary, fallback string) string {
	if primary != "" {
		return primary
	}
	return fallback
}

func applyUsageListFilter(query *ent.UsageLogQuery, filter appusage.ListFilter) *ent.UsageLogQuery {
	return query.Where(usageListPredicates(filter)...)
}

func usageListPredicates(filter appusage.ListFilter) []predicate.UsageLog {
	var predicates []predicate.UsageLog
	if filter.PageIDs != nil {
		ids := make([]int, len(filter.PageIDs))
		for i, id := range filter.PageIDs {
			ids[i] = int(id)
		}
		predicates = append(predicates, entusagelog.IDIn(ids...))
	}
	if filter.APIKeyID != nil {
		predicates = append(predicates, usageLogColumnEQ(entusagelog.APIKeyColumn, int(*filter.APIKeyID)))
	}
	if filter.AccountID != nil {
		predicates = append(predicates, entusagelog.HasAccountWith(entaccount.IDEQ(int(*filter.AccountID))))
	}
	if filter.GroupID != nil {
		predicates = append(predicates, entusagelog.HasGroupWith(entgroup.IDEQ(int(*filter.GroupID))))
	}
	return append(predicates, usageStatsPredicates(appusage.StatsFilter{
		RequestedModelOnly: filter.RequestedModelOnly,
		AccountSearch:      filter.AccountSearch,
		Platform:           filter.Platform,
		Model:              filter.Model,
		StartDate:          filter.StartDate,
		EndDate:            filter.EndDate,
		TZ:                 filter.TZ,
		ScopedToKey:        filter.ScopedToKey,
	})...)
}

func applyUsageStatsFilter(query *ent.UsageLogQuery, filter appusage.StatsFilter) *ent.UsageLogQuery {
	return query.Where(usageStatsPredicates(filter)...)
}

// Match userVisibleUsage for both mapped requests and records without a mapping.
func requestedUsageModel(s *sql.Selector) string {
	metadata := s.C(entusagelog.FieldUsageMetadata)
	requested := metadata + "->>'routing.requested_model'"
	if s.Dialect() == dialect.SQLite {
		requested = `json_extract(` + metadata + `, '$."routing.requested_model"')`
	}
	return "COALESCE(NULLIF(" + requested + ", ''), " + s.C(entusagelog.FieldModel) + ")"
}

func usageStatsPredicates(filter appusage.StatsFilter) []predicate.UsageLog {
	var predicates []predicate.UsageLog
	if filter.APIKeyID != nil {
		predicates = append(predicates, usageLogColumnEQ(entusagelog.APIKeyColumn, int(*filter.APIKeyID)))
	}
	if accountSearch := strings.TrimSpace(filter.AccountSearch); accountSearch != "" {
		// 账号名称和邮箱只在 accounts 小表中匹配，再通过已有的账号外键索引过滤 usage_logs。
		// 这里不使用 accountscope.Query，确保软删除账号的历史使用记录仍可搜索。
		predicates = append(predicates, entusagelog.HasAccountWith(entaccount.Or(
			entaccount.NameContainsFold(accountSearch),
			entaccount.EmailContainsFold(accountSearch),
		)))
	}
	if filter.Platform != "" {
		predicates = append(predicates, entusagelog.PlatformEQ(filter.Platform))
	}
	containsModel := entusagelog.ModelContains
	if filter.RequestedModelOnly {
		containsModel = func(model string) predicate.UsageLog {
			return func(s *sql.Selector) {
				s.Where(sql.Contains(requestedUsageModel(s), model))
			}
		}
	}
	includeModels, excludeModels := appusage.ParseModelFilter(filter.Model)
	if len(includeModels) > 0 {
		includePredicates := make([]predicate.UsageLog, 0, len(includeModels))
		for _, model := range includeModels {
			includePredicates = append(includePredicates, containsModel(model))
		}
		predicates = append(predicates, entusagelog.Or(includePredicates...))
	}
	if len(excludeModels) > 0 {
		excludePredicates := make([]predicate.UsageLog, 0, len(excludeModels))
		for _, model := range excludeModels {
			excludePredicates = append(excludePredicates, containsModel(model))
		}
		predicates = append(predicates, entusagelog.Not(entusagelog.Or(excludePredicates...)))
	}
	loc := timezone.Resolve(filter.TZ)
	if filter.StartDate != "" {
		if parsed, err := timezone.ParseDate(filter.StartDate, loc); err == nil {
			predicates = append(predicates, entusagelog.CreatedAtGTE(parsed))
		}
	}
	if filter.EndDate != "" {
		if parsed, err := timezone.ParseDate(filter.EndDate, loc); err == nil {
			predicates = append(predicates, entusagelog.CreatedAtLT(parsed.AddDate(0, 0, 1)))
		}
	}
	return predicates
}

func scanSummary(ctx context.Context, query *ent.UsageLogQuery) (appusage.Summary, error) {
	var rows []struct {
		TotalRequests       int64   `json:"total_requests"`
		InputTokens         int64   `json:"input_tokens"`
		OutputTokens        int64   `json:"output_tokens"`
		CachedInputTokens   int64   `json:"cached_input_tokens"`
		CacheCreationTokens int64   `json:"cache_creation_tokens"`
		TotalCost           float64 `json:"total_cost"`
		ActualCost          float64 `json:"actual_cost"`
		BilledCost          float64 `json:"billed_cost"`
	}
	err := query.
		Aggregate(
			ent.As(ent.Count(), "total_requests"),
			ent.As(usageLogSum(entusagelog.FieldInputTokens), "input_tokens"),
			ent.As(usageLogSum(entusagelog.FieldOutputTokens), "output_tokens"),
			ent.As(usageLogSum(entusagelog.FieldCachedInputTokens), "cached_input_tokens"),
			ent.As(usageLogSum(entusagelog.FieldCacheCreationTokens), "cache_creation_tokens"),
			ent.As(usageLogSum(entusagelog.FieldTotalCost), "total_cost"),
			ent.As(usageLogSum(entusagelog.FieldActualCost), "actual_cost"),
			ent.As(usageLogSum(entusagelog.FieldBilledCost), "billed_cost"),
		).
		Scan(ctx, &rows)
	if err != nil {
		return appusage.Summary{}, err
	}

	summary := appusage.Summary{}
	if len(rows) > 0 {
		summary.TotalRequests = rows[0].TotalRequests
		summary.TotalTokens = rows[0].InputTokens + rows[0].OutputTokens + rows[0].CachedInputTokens + rows[0].CacheCreationTokens
		summary.TotalCost = rows[0].TotalCost
		summary.TotalActualCost = rows[0].ActualCost
		summary.TotalBilledCost = rows[0].BilledCost
	}
	return summary, nil
}

func usageLogSum(field string) ent.AggregateFunc {
	return func(s *sql.Selector) string {
		return "COALESCE(SUM(" + s.C(field) + "), 0)"
	}
}

func mapUsageLog(item *ent.UsageLog) appusage.LogRecord {
	record := appusage.LogRecord{
		ID:                    int64(item.ID),
		Platform:              item.Platform,
		Model:                 item.Model,
		InputTokens:           item.InputTokens,
		OutputTokens:          item.OutputTokens,
		CachedInputTokens:     item.CachedInputTokens,
		CacheCreationTokens:   item.CacheCreationTokens,
		ReasoningOutputTokens: item.ReasoningOutputTokens,
		InputPrice:            item.InputPrice,
		OutputPrice:           item.OutputPrice,
		CachedInputPrice:      item.CachedInputPrice,
		CacheCreationPrice:    item.CacheCreationPrice,
		InputCost:             item.InputCost,
		OutputCost:            item.OutputCost,
		CachedInputCost:       item.CachedInputCost,
		CacheCreationCost:     item.CacheCreationCost,
		TotalCost:             item.TotalCost,
		ActualCost:            item.ActualCost,
		BilledCost:            item.BilledCost,
		AccountCost:           item.AccountCost,
		RateMultiplier:        item.RateMultiplier,
		SellRate:              item.SellRate,
		AccountRateMultiplier: item.AccountRateMultiplier,
		ServiceTier:           item.ServiceTier,
		Stream:                item.Stream,
		DurationMs:            item.DurationMs,
		FirstEventMs:          item.FirstEventMs,
		FirstTokenMs:          item.FirstTokenMs,
		WSDialMs:              item.WsDialMs,
		UserAgent:             item.UserAgent,
		IPAddress:             item.IPAddress,
		Endpoint:              item.Endpoint,
		ReasoningEffort:       item.ReasoningEffort,
		UsageMetadata:         item.UsageMetadata,
		CreatedAt:             item.CreatedAt.Format(time.RFC3339),
	}

	if item.Edges.User != nil {
		record.UserID = int64(item.Edges.User.ID)
		record.UserEmail = item.Edges.User.Email
	} else {
		record.UserID = int64(item.UserIDSnapshot)
		record.UserEmail = item.UserEmailSnapshot
		record.UserDeleted = record.UserID > 0
	}
	record.APIKeyDeleted = item.Edges.APIKey == nil || item.Edges.APIKey.DeletedAt != nil
	if item.Edges.APIKey != nil {
		record.APIKeyID = int64(item.Edges.APIKey.ID)
		record.APIKeyName = item.Edges.APIKey.Name
		record.APIKeyHint = item.Edges.APIKey.KeyHint
	}
	if item.Edges.Account != nil {
		record.AccountID = int64(item.Edges.Account.ID)
		record.AccountDeleted = item.Edges.Account.DeletedAt != nil
		if item.Edges.Account.Email != nil {
			record.AccountEmail = *item.Edges.Account.Email
		}
		record.AccountName = item.Edges.Account.Name
		record.AccountType = item.Edges.Account.Type
	} else {
		record.AccountName = "-"
	}
	if item.Edges.Group != nil {
		record.GroupID = int64(item.Edges.Group.ID)
	}

	return record
}

var _ appusage.Repository = (*UsageStore)(nil)
