package dashboard

import (
	"context"
	"encoding/json/v2"
	"fmt"
	"sort"
	"time"

	"github.com/google/uuid"
	"github.com/redis/go-redis/v9"
	"golang.org/x/sync/errgroup"
	"golang.org/x/sync/singleflight"

	"github.com/DevilGenius/airgate-core/internal/pkg/timezone"
	sdk "github.com/DevilGenius/airgate-sdk/sdkgo"
)

// Service 提供仪表盘用例编排。
type Service struct {
	repo        Repository
	rdb         *redis.Client
	now         func() time.Time
	trendFlight singleflight.Group
}

// NewService 创建仪表盘服务。
func NewService(repo Repository, rdb ...*redis.Client) *Service {
	var cache *redis.Client
	if len(rdb) > 0 {
		cache = rdb[0]
	}
	return &Service{
		repo: repo,
		rdb:  cache,
		now:  time.Now,
	}
}

const (
	trendCacheTTL = 15 * time.Second
	trendLockTTL  = 5 * time.Second
	trendLockWait = 1 * time.Second
	// 缓存键版本随 payload 结构变化递增，避免旧缓存缺少新增字段（如 Key Top 12 的 billed_cost）。
	trendCacheKeyPrefix = "ag:dashboard:trend:v5"
	// tpmPerRPMBaseline is the reference workload of 1 RPM and 100k TPM.
	tpmPerRPMBaseline = 100000.0
)

var trendLockReleaseScript = redis.NewScript(`
	local key = KEYS[1]
	local token = ARGV[1]
	if redis.call('GET', key) == token then
	return redis.call('DEL', key)
	end
	return 0
`)

var newTrendLockToken = uuid.NewString

// Stats 查询仪表盘统计。userID 为 0 表示查全部。
// tz 为调用方的 IANA 时区名（如 "Asia/Shanghai"、"America/New_York"），决定"今天"的起点；
// 为空或无法解析时回退到服务器本地时区。
func (s *Service) Stats(ctx context.Context, userID int, tz string) (Stats, error) {
	loc := timezone.Resolve(tz)
	now := s.now().In(loc)
	todayStart := timezone.StartOfDay(now)
	oneMinAgo := now.Add(-1 * time.Minute)
	tenMinAgo := now.Add(-10 * time.Minute)

	snapshot, err := s.repo.LoadStatsSnapshot(ctx, todayStart, oneMinAgo, tenMinAgo, userID)
	if err != nil {
		sdk.LoggerFromContext(ctx).Error("dashboard_query_failed",
			sdk.LogFieldUserID, userID,
			sdk.LogFieldReason, "stats_snapshot",
			sdk.LogFieldError, err,
		)
		return Stats{}, err
	}

	result := Stats{
		TotalAPIKeys:            snapshot.TotalAPIKeys,
		EnabledAPIKeys:          snapshot.EnabledAPIKeys,
		TotalAccounts:           snapshot.TotalAccounts,
		EnabledAccounts:         snapshot.EnabledAccounts,
		ClosedAccounts:          snapshot.ClosedAccounts,
		ErrorAccounts:           snapshot.ErrorAccounts,
		TodayRequests:           snapshot.TodayRequests,
		TodayImageRequests:      snapshot.TodayImageRequests,
		AllTimeRequests:         snapshot.AllTimeRequests,
		TotalUsers:              snapshot.TotalUsers,
		NewUsersToday:           snapshot.NewUsersToday,
		TodayTokens:             snapshot.TodayTokens,
		TodayCost:               snapshot.TodayCost,
		TodayStandardCost:       snapshot.TodayStandardCost,
		AllTimeTokens:           snapshot.AllTimeTokens,
		AllTimeCost:             snapshot.AllTimeCost,
		AllTimeStandardCost:     snapshot.AllTimeStandardCost,
		ActiveUsers:             snapshot.ActiveUsers,
		RPM1M:                   float64(snapshot.RecentRequests1M),
		TPM1M:                   float64(snapshot.RecentTokens1M),
		RPM10M:                  float64(snapshot.RecentRequests10M) / 10.0,
		TPM10M:                  float64(snapshot.RecentTokens10M) / 10.0,
		AccountCostPerMinute1M:  snapshot.RecentAccountCost1M,
		AccountCostPerMinute10M: snapshot.RecentAccountCost10M / 10.0,
		UsageEstimates:          snapshot.UsageEstimates,
	}
	result.TPMPerRPMCoefficient1M = tpmPerRPMCoefficient(result.RPM1M, result.TPM1M)
	result.TPMPerRPMCoefficient10M = tpmPerRPMCoefficient(result.RPM10M, result.TPM10M)
	if snapshot.TodayNonImageRequests > 0 {
		result.AvgDurationMs = float64(snapshot.TodayNonImageDurationMs) / float64(snapshot.TodayNonImageRequests)
	}
	if snapshot.TodayFirstEventRequests > 0 {
		result.AvgFirstEventMs = float64(snapshot.TodayFirstEventMs) / float64(snapshot.TodayFirstEventRequests)
	}
	if snapshot.TodayFirstTokenRequests > 0 {
		result.AvgFirstTokenMs = float64(snapshot.TodayFirstTokenMs) / float64(snapshot.TodayFirstTokenRequests)
	}
	if snapshot.TodayImageRequests > 0 {
		result.AvgImageDurationMs = float64(snapshot.TodayImageDurationMs) / float64(snapshot.TodayImageRequests)
	}

	return result, nil
}

// tpmPerRPMCoefficient returns the ratio of average tokens per request to the
// reference workload (1 RPM, 100k TPM). A window with no requests has no
// meaningful average and therefore returns zero.
func tpmPerRPMCoefficient(rpm, tpm float64) float64 {
	if rpm <= 0 || tpm <= 0 {
		return 0
	}
	return tpm / rpm / tpmPerRPMBaseline
}

// Trend 查询仪表盘趋势。
// query.TZ 决定时间范围边界以及输出时间桶的格式化时区；为空时回退到服务器本地时区。
func (s *Service) Trend(ctx context.Context, query TrendQuery) (Trend, error) {
	loc := timezone.Resolve(query.TZ)
	now := s.now().In(loc)
	startTime, endTime := resolveTrendTimeRange(query, now)
	cacheKey := trendCacheKey(query, loc, startTime, endTime)
	result := s.trendFlight.DoChan(cacheKey, func() (any, error) {
		// A cancelled tab must not cancel another caller sharing the same query.
		// Bound shared work even if every waiting caller disconnects.
		loadCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 30*time.Second)
		defer cancel()
		return s.loadTrendWithCache(loadCtx, query, loc, startTime, endTime, cacheKey)
	})
	select {
	case <-ctx.Done():
		return Trend{}, ctx.Err()
	case loaded := <-result:
		if loaded.Err != nil {
			return Trend{}, loaded.Err
		}
		return loaded.Val.(Trend), nil
	}
}

func (s *Service) loadTrendWithCache(ctx context.Context, query TrendQuery, loc *time.Location, startTime, endTime time.Time, cacheKey string) (Trend, error) {
	if trend, ok := s.loadTrendCache(ctx, cacheKey); ok {
		return trend, nil
	}

	if token, ok, lockBusy := s.tryLockTrendCache(ctx, cacheKey); ok {
		defer s.releaseTrendCacheLock(context.Background(), cacheKey, token)

		if trend, ok := s.loadTrendCache(ctx, cacheKey); ok {
			return trend, nil
		}

		trend, err := s.loadTrendFresh(ctx, query, loc, startTime, endTime)
		if err != nil {
			sdk.LoggerFromContext(ctx).Error("dashboard_query_failed",
				sdk.LogFieldUserID, query.UserID,
				sdk.LogFieldReason, "trend_logs",
				sdk.LogFieldError, err,
			)
			return Trend{}, err
		}
		s.storeTrendCache(ctx, cacheKey, trend)
		return trend, nil
	} else if lockBusy {
		if trend, ok := s.waitForTrendCache(ctx, cacheKey, trendLockWait); ok {
			return trend, nil
		}
	}

	trend, err := s.loadTrendFresh(ctx, query, loc, startTime, endTime)
	if err != nil {
		sdk.LoggerFromContext(ctx).Error("dashboard_query_failed",
			sdk.LogFieldUserID, query.UserID,
			sdk.LogFieldReason, "trend_logs",
			sdk.LogFieldError, err,
		)
		return Trend{}, err
	}
	s.storeTrendCache(ctx, cacheKey, trend)
	return trend, nil
}

func (s *Service) loadTrendFresh(ctx context.Context, query TrendQuery, loc *time.Location, startTime, endTime time.Time) (Trend, error) {
	var logs []TrendLog
	var apiKeyLogs []APIKeyTrendLog
	var distribution DistributionSnapshot
	queries, queryCtx := errgroup.WithContext(ctx)
	queries.Go(func() error {
		var err error
		logs, err = s.repo.ListTrendLogs(queryCtx, startTime, endTime, query.UserID)
		return err
	})
	queries.Go(func() error {
		var err error
		apiKeyLogs, err = s.repo.ListAPIKeyTrendLogs(queryCtx, startTime, endTime, query.UserID, query.Granularity, loc)
		return err
	})
	queries.Go(func() error {
		var err error
		distribution, err = s.repo.LoadDistributionStats(queryCtx, startTime, endTime, query.UserID)
		return err
	})
	if err := queries.Wait(); err != nil {
		return Trend{}, err
	}

	return Trend{
		ModelDistribution:   aggregateModelDistribution(logs),
		UserRanking:         aggregateUserRanking(logs),
		AccountDistribution: distribution.Accounts,
		GroupDistribution:   distribution.Groups,
		TokenTrend:          aggregateTokenTrend(logs, query.Granularity, loc),
		TopUsers:            aggregateTopUsers(logs, query.Granularity, loc),
		TopAPIKeys:          aggregateTopAPIKeys(apiKeyLogs, query.Granularity, loc),
	}, nil
}

func trendCacheKey(query TrendQuery, loc *time.Location, startTime, endTime time.Time) string {
	// Queries read whole hourly rollup buckets. Keep the key stable for the same
	// bucket range; the TTL controls freshness, not a moving 15-second key that
	// discards a still-fresh result at every wall-clock boundary.
	endBucket := endTime.UTC().Truncate(time.Hour)
	if endBucket.Before(endTime) {
		endBucket = endBucket.Add(time.Hour)
	}
	return fmt.Sprintf("%s:%s:%s:%d:%d:%d:%s:%s:%s",
		trendCacheKeyPrefix,
		loc.String(),
		query.Range,
		query.UserID,
		startTime.UTC().Unix(),
		endBucket.Unix(),
		query.Granularity,
		query.StartDate,
		query.EndDate,
	)
}

func (s *Service) loadTrendCache(ctx context.Context, key string) (Trend, bool) {
	if s.rdb == nil {
		return Trend{}, false
	}
	raw, err := s.rdb.Get(ctx, key).Bytes()
	if err != nil {
		return Trend{}, false
	}
	var trend Trend
	if err := json.Unmarshal(raw, &trend); err != nil {
		_ = s.rdb.Del(ctx, key).Err()
		return Trend{}, false
	}
	return trend, true
}

func (s *Service) storeTrendCache(ctx context.Context, key string, trend Trend) {
	if s.rdb == nil {
		return
	}
	raw, err := json.Marshal(trend)
	if err != nil {
		return
	}
	_ = s.rdb.Set(ctx, key, raw, trendCacheTTL).Err()
}

func (s *Service) tryLockTrendCache(ctx context.Context, key string) (string, bool, bool) {
	if s.rdb == nil {
		return "", false, false
	}
	token := newTrendLockToken()
	ok, err := s.rdb.SetNX(ctx, key+":lock", token, trendLockTTL).Result()
	if err != nil {
		return "", false, false
	}
	if !ok {
		return "", false, true
	}
	return token, true, false
}

func (s *Service) releaseTrendCacheLock(ctx context.Context, key, token string) {
	if s.rdb == nil || token == "" {
		return
	}
	_, _ = trendLockReleaseScript.Run(ctx, s.rdb, []string{key + ":lock"}, token).Result()
}

func (s *Service) waitForTrendCache(ctx context.Context, key string, timeout time.Duration) (Trend, bool) {
	if s.rdb == nil {
		return Trend{}, false
	}
	deadline := time.Now().Add(timeout)
	delay := 50 * time.Millisecond
	for {
		if trend, ok := s.loadTrendCache(ctx, key); ok {
			return trend, true
		}
		remaining := time.Until(deadline)
		if remaining <= 0 {
			return Trend{}, false
		}
		wait := delay
		if remaining < wait {
			wait = remaining
		}
		timer := time.NewTimer(wait)
		select {
		case <-ctx.Done():
			stopTrendWaitTimer(timer)
			return Trend{}, false
		case <-timer.C:
		}
		if delay < 250*time.Millisecond {
			delay *= 2
		}
	}
}

func stopTrendWaitTimer(timer *time.Timer) {
	if !timer.Stop() {
		select {
		case <-timer.C:
		default:
		}
	}
}

// resolveTrendTimeRange 根据查询计算 [startTime, endTime) 区间。
// now 必须已处于目标时区，这样 startOfDay 和 ParseInLocation 才会使用调用方时区。
func resolveTrendTimeRange(query TrendQuery, now time.Time) (time.Time, time.Time) {
	endTime := now
	loc := now.Location()

	switch query.Range {
	case "today":
		return timezone.StartOfDay(now), endTime
	case "7d":
		return timezone.StartOfDay(now.AddDate(0, 0, -6)), endTime
	case "30d":
		return timezone.StartOfDay(now.AddDate(0, 0, -29)), endTime
	case "90d":
		return timezone.StartOfDay(now.AddDate(0, 0, -89)), endTime
	case "custom":
		startTime := timezone.StartOfDay(now.AddDate(0, 0, -30))
		if query.StartDate != "" {
			if parsed, err := timezone.ParseDate(query.StartDate, loc); err == nil {
				startTime = parsed
			}
		}
		if query.EndDate != "" {
			if parsed, err := timezone.ParseDate(query.EndDate, loc); err == nil {
				endTime = parsed.AddDate(0, 0, 1)
			}
		}
		return startTime, endTime
	default:
		return timezone.StartOfDay(now), endTime
	}
}

func aggregateModelDistribution(logs []TrendLog) []ModelStats {
	modelMap := make(map[string]*ModelStats)
	for _, item := range logs {
		stat := modelMap[item.Model]
		if stat == nil {
			stat = &ModelStats{Model: item.Model}
			modelMap[item.Model] = stat
		}
		stat.Requests += trendLogRequests(item)
		stat.Tokens += item.InputTokens + item.OutputTokens + item.CachedInputTokens + item.CacheCreationTokens
		stat.ActualCost += item.ActualCost
		stat.StandardCost += item.StandardCost
	}

	result := make([]ModelStats, 0, len(modelMap))
	for _, item := range modelMap {
		result = append(result, *item)
	}
	sort.Slice(result, func(i, j int) bool {
		return result[i].Requests > result[j].Requests
	})
	return result
}

func aggregateUserRanking(logs []TrendLog) []UserRanking {
	userMap := make(map[int]*UserRanking)
	for _, item := range logs {
		ranking := userMap[item.UserID]
		if ranking == nil {
			ranking = &UserRanking{
				UserID: int64(item.UserID),
				Email:  item.UserEmail,
			}
			userMap[item.UserID] = ranking
		}
		ranking.Requests += trendLogRequests(item)
		ranking.Tokens += item.InputTokens + item.OutputTokens + item.CachedInputTokens + item.CacheCreationTokens
		ranking.ActualCost += item.ActualCost
		ranking.StandardCost += item.StandardCost
	}

	result := make([]UserRanking, 0, len(userMap))
	for _, item := range userMap {
		result = append(result, *item)
	}
	sort.Slice(result, func(i, j int) bool {
		return result[i].ActualCost > result[j].ActualCost
	})
	return result
}

func aggregateTokenTrend(logs []TrendLog, granularity string, loc *time.Location) []TimeBucket {
	layout := trendTimeLayout(granularity)
	bucketMap := make(map[string]*TimeBucket)
	for _, item := range logs {
		key := item.CreatedAt.In(loc).Format(layout)
		bucket := bucketMap[key]
		if bucket == nil {
			bucket = &TimeBucket{Time: key}
			bucketMap[key] = bucket
		}
		bucket.InputTokens += item.InputTokens
		bucket.OutputTokens += item.OutputTokens
		bucket.CachedInput += item.CachedInputTokens
		bucket.CacheCreation += item.CacheCreationTokens
		bucket.ActualCost += item.ActualCost
		bucket.StandardCost += item.StandardCost
	}

	result := make([]TimeBucket, 0, len(bucketMap))
	for _, item := range bucketMap {
		result = append(result, *item)
	}
	sort.Slice(result, func(i, j int) bool {
		return result[i].Time < result[j].Time
	})
	return result
}

func aggregateTopUsers(logs []TrendLog, granularity string, loc *time.Location) []UserTrend {
	type userTotal struct {
		UserID int
		Email  string
		Tokens int64
	}

	totalMap := make(map[int]*userTotal)
	for _, item := range logs {
		total := totalMap[item.UserID]
		if total == nil {
			total = &userTotal{UserID: item.UserID, Email: item.UserEmail}
			totalMap[item.UserID] = total
		}
		total.Tokens += item.InputTokens + item.OutputTokens + item.CachedInputTokens + item.CacheCreationTokens
	}

	totals := make([]userTotal, 0, len(totalMap))
	for _, item := range totalMap {
		totals = append(totals, *item)
	}
	sort.Slice(totals, func(i, j int) bool {
		return totals[i].Tokens > totals[j].Tokens
	})
	if len(totals) > 12 {
		totals = totals[:12]
	}

	layout := trendTimeLayout(granularity)
	topUserSet := make(map[int]bool, len(totals))
	for _, item := range totals {
		topUserSet[item.UserID] = true
	}

	userBuckets := make(map[int]map[string]int64)
	for _, item := range logs {
		if !topUserSet[item.UserID] {
			continue
		}
		key := item.CreatedAt.In(loc).Format(layout)
		if userBuckets[item.UserID] == nil {
			userBuckets[item.UserID] = make(map[string]int64)
		}
		userBuckets[item.UserID][key] += item.InputTokens + item.OutputTokens + item.CachedInputTokens + item.CacheCreationTokens
	}

	result := make([]UserTrend, 0, len(totals))
	for _, item := range totals {
		points := make([]UserTrendPoint, 0, len(userBuckets[item.UserID]))
		for key, tokens := range userBuckets[item.UserID] {
			points = append(points, UserTrendPoint{
				Time:   key,
				Tokens: tokens,
			})
		}
		sort.Slice(points, func(i, j int) bool {
			return points[i].Time < points[j].Time
		})
		result = append(result, UserTrend{
			UserID: int64(item.UserID),
			Email:  item.Email,
			Trend:  points,
		})
	}

	return result
}

// apiKeyBucket 汇总单个 API Key 在一个时间桶内的 Token 与计费金额。
type apiKeyBucket struct {
	Tokens     int64
	BilledCost float64
}

func aggregateTopAPIKeys(logs []APIKeyTrendLog, granularity string, loc *time.Location) []APIKeyTrend {
	if len(logs) == 0 {
		return nil
	}
	type keyTotal struct {
		ID     int
		Name   string
		Tokens int64
	}
	totalMap := make(map[int]*keyTotal)
	for _, item := range logs {
		total := totalMap[item.APIKeyID]
		if total == nil {
			total = &keyTotal{ID: item.APIKeyID, Name: item.APIKeyName}
			totalMap[item.APIKeyID] = total
		}
		if item.APIKeyName != "" {
			total.Name = item.APIKeyName
		}
		total.Tokens += item.Tokens
	}
	totals := make([]keyTotal, 0, len(totalMap))
	for _, item := range totalMap {
		totals = append(totals, *item)
	}
	sort.Slice(totals, func(i, j int) bool {
		if totals[i].Tokens == totals[j].Tokens {
			return totals[i].ID < totals[j].ID
		}
		return totals[i].Tokens > totals[j].Tokens
	})
	if len(totals) > 12 {
		totals = totals[:12]
	}

	layout := trendTimeLayout(granularity)
	topSet := make(map[int]bool, len(totals))
	for _, item := range totals {
		topSet[item.ID] = true
	}
	buckets := make(map[int]map[string]*apiKeyBucket)
	for _, item := range logs {
		if !topSet[item.APIKeyID] {
			continue
		}
		key := item.CreatedAt.In(loc).Format(layout)
		if buckets[item.APIKeyID] == nil {
			buckets[item.APIKeyID] = make(map[string]*apiKeyBucket)
		}
		bucket := buckets[item.APIKeyID][key]
		if bucket == nil {
			bucket = &apiKeyBucket{}
			buckets[item.APIKeyID][key] = bucket
		}
		bucket.Tokens += item.Tokens
		bucket.BilledCost += item.BilledCost
	}

	result := make([]APIKeyTrend, 0, len(totals))
	for _, item := range totals {
		points := make([]APIKeyTrendPoint, 0, len(buckets[item.ID]))
		for key, bucket := range buckets[item.ID] {
			points = append(points, APIKeyTrendPoint{Time: key, Tokens: bucket.Tokens, BilledCost: bucket.BilledCost})
		}
		sort.Slice(points, func(i, j int) bool { return points[i].Time < points[j].Time })
		result = append(result, APIKeyTrend{APIKeyID: int64(item.ID), Name: item.Name, Trend: points})
	}
	return result
}

func trendTimeLayout(granularity string) string {
	if granularity == "hour" {
		return "2006-01-02 15:00"
	}
	return "2006-01-02"
}

func trendLogRequests(item TrendLog) int64 {
	if item.Requests > 0 {
		return item.Requests
	}
	return 1
}
