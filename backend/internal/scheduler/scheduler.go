// Package scheduler 提供模型路由和负载感知的账户调度。
package scheduler

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"sync/atomic"
	"time"

	"github.com/redis/go-redis/v9"

	"github.com/DevilGenius/airgate-core/ent"
	"github.com/DevilGenius/airgate-core/internal/infra/accountcache"
	"github.com/DevilGenius/airgate-core/internal/monitoring"
	"github.com/DevilGenius/airgate-core/internal/routegraph"
	"github.com/DevilGenius/airgate-sdk/execution"
)

var (
	ErrNoAvailableAccount           = errors.New("无可用账户")
	ErrSchedulingUnavailable        = errors.New("调度服务暂不可用")
	ErrAccountCapacityExhausted     = fmt.Errorf("%w: 账号并发容量已满", ErrNoAvailableAccount)
	ErrGroupNotFound                = errors.New("分组不存在")
	ErrContinuationAffinityMissing  = errors.New("续链请求无法定位原上游账号")
	ErrContinuationCapacityExceeded = errors.New("续链请求原上游账号容量不足")
	ErrPreviousResponseAffinitySkip = errors.New("previous_response_id 命中账号不在当前最高优先级可用层")
)

// dbTimeout 后台 DB 操作超时，防止 goroutine 泄漏。
const dbTimeout = 10 * time.Second

const redisAdmissionTimeout = time.Second

type windowCostTracker interface {
	GetSchedulability(ctx context.Context, accountID int, extra map[string]interface{}) Schedulability
	AddCost(ctx context.Context, accountID int, cost float64)
}

type rpmTracker interface {
	IncrementRPM(ctx context.Context, accountID int) (int, error)
	TryIncrementRPM(ctx context.Context, accountID int, maxRPM int, reservations ...*RPMReservation) (bool, error)
	DecrementRPM(ctx context.Context, accountID int, reservations ...*RPMReservation)
	GetSchedulability(ctx context.Context, accountID int, maxRPM int) Schedulability
}

type sessionTracker interface {
	RefreshSession(ctx context.Context, accountID int, sessionUUID string, idleTimeout time.Duration) error
	RegisterSession(ctx context.Context, accountID int, sessionUUID string, maxSessions int, idleTimeout time.Duration) (bool, error)
	GetSchedulability(ctx context.Context, accountID int, extra map[string]interface{}) Schedulability
}

type familyCooldownTracker interface {
	Until(ctx context.Context, accountID int, family string) (time.Time, bool)
	List(ctx context.Context, accountID int) []FamilyCooldownEntry
	ListBatch(ctx context.Context, accountIDs []int) map[int][]FamilyCooldownEntry
	ClearAccount(ctx context.Context, accountID int) int
}

// Scheduler 账户调度器。
//
// 两层职责清晰分离：
//   - 选号：SelectAccount（见 selection.go），基于 state + 软约束 + 负载均衡
//   - 判决：Apply（本文件），把 forwarder 的 Judgment 交给状态机执行转移
//
// 其它 method 都是对内部子组件（rpm/session/msgQueue/windowCost/state）的薄封装。
type Scheduler struct {
	pluginRouting atomic.Pointer[PluginRoutingPolicy]
	db            *ent.Client
	rdb           *redis.Client

	sticky           *StickySession
	windowCost       windowCostTracker
	rpm              rpmTracker
	session          sessionTracker
	msgQueue         *MessageQueue
	state            *StateMachine
	familyCooldown   familyCooldownTracker
	responseAffinity *ResponseAffinity
	currentLoad      func(ctx context.Context, accountID int) int
	stateCache       *accountStateCache
	modelSuccessRate *ModelSuccessRateTracker
	selectionKeys    selectionKeyCache
}

// SetMonitorRecorder injects the best-effort monitor event recorder.
func (s *Scheduler) SetMonitorRecorder(recorder monitoring.Recorder) {
	if s == nil || s.state == nil {
		return
	}
	s.state.monitor = recorder
}

// NewScheduler 构造调度器。
func NewScheduler(db *ent.Client, rdb *redis.Client) *Scheduler {
	rpm := NewRPMCounter(rdb)
	fc := NewFamilyCooldown(rdb)
	sm := NewStateMachine(db, fc)
	stateCache := newAccountStateCache()
	s := &Scheduler{
		db:               db,
		rdb:              rdb,
		sticky:           NewStickySession(rdb),
		windowCost:       NewWindowCostChecker(db, rdb),
		rpm:              rpm,
		session:          NewSessionManager(rdb),
		msgQueue:         NewMessageQueue(rdb, rpm),
		state:            sm,
		familyCooldown:   fc,
		responseAffinity: NewResponseAffinity(rdb),
		stateCache:       stateCache,
		modelSuccessRate: NewModelSuccessRateTracker(rdb),
	}
	s.state.onCriticalTransition = func(accountID int) {
		s.RefreshRouteGraphAccount(context.Background(), accountID)
	}
	s.state.onStateSnapshotUpdated = stateCache.Store
	return s
}

// StartModelSuccessRateSync starts the background Redis synchronization loop.
// Request-time reads use only the tracker's in-memory snapshot.
func (s *Scheduler) StartModelSuccessRateSync(ctx context.Context) {
	if s == nil || s.modelSuccessRate == nil {
		return
	}
	s.modelSuccessRate.Run(ctx)
}

// RecordModelExecution updates background probe statistics without degrading a credential.
func (s *Scheduler) RecordModelExecution(accountID int, model string, result execution.Result) {
	if s == nil || s.modelSuccessRate == nil {
		return
	}
	if j, ok := ExecutionJudgment(result, ""); ok {
		s.modelSuccessRate.record(accountID, model, classifyModelResult(j.Kind, j.UpstreamStatus, j.Reason))
	}
}

// OnAccountsDeleted removes scheduler-owned in-memory state for deleted
// accounts and prevents its dirty state from being persisted.
func (s *Scheduler) OnAccountsDeleted(accountIDs []int) {
	if s == nil {
		return
	}
	keys := make([]string, 0, len(accountIDs))
	for _, accountID := range accountIDs {
		if accountID <= 0 {
			continue
		}
		if s.modelSuccessRate != nil {
			s.modelSuccessRate.Forget(accountID)
		}
		keys = append(keys, accountcache.ModelStatsKey(accountID))
	}
	if s.rdb == nil || len(keys) == 0 {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	_ = s.rdb.Del(ctx, keys...).Err()
}

// ModelSuccessRateSnapshot returns statistics and their bucket timeline from
// one shared clock sample.
func (s *Scheduler) ModelSuccessRateSnapshot(accountID int) ([]ModelSuccessRateStats, ModelSuccessRateWindow) {
	if s == nil || s.modelSuccessRate == nil {
		return nil, ModelSuccessRateWindow{}
	}
	return s.modelSuccessRate.Snapshot(accountID)
}

// ListModelDemotions returns the scheduling models currently demoted for one
// account (current 30-minute bucket success rate below the given threshold).
func (s *Scheduler) ListModelDemotions(accountID int, threshold float64) []ModelDemotion {
	if s == nil || s.modelSuccessRate == nil {
		return nil
	}
	return s.modelSuccessRate.DemotedModels(accountID, threshold)
}

// BindResponseAccount 记录 Responses response_id 所在账号，用于后续 previous_response_id 续链路由。
func (s *Scheduler) BindResponseAccount(ctx context.Context, groupID int, platform, responseID string, accountID int, owners ...int) {
	if s == nil || s.responseAffinity == nil {
		return
	}
	s.responseAffinity.Bind(ctx, groupID, platform, responseID, accountID, owners...)
}

func (s *Scheduler) RefreshRouteGraphGroup(ctx context.Context, groupID int) {
	if s == nil || groupID <= 0 {
		return
	}
	if err := routegraph.RefreshGroup(ctx, s.db, groupID); err != nil {
		slog.Warn("routegraph_refresh_failed", "entity", "group", "group_id", groupID, "error", err)
	}
}

func (s *Scheduler) RemoveRouteGraphGroup(groupID int) {
	if s == nil || groupID <= 0 {
		return
	}
	routegraph.RemoveGroup(groupID)
}

func (s *Scheduler) RefreshRouteGraphAccount(ctx context.Context, accountID int) {
	if s == nil || accountID <= 0 {
		return
	}
	if err := routegraph.RefreshAccount(ctx, s.db, accountID); err != nil {
		slog.Warn("routegraph_refresh_failed", "entity", "account", "account_id", accountID, "error", err)
		return
	}
	s.stateCache.Delete(accountID)
}

func (s *Scheduler) RemoveRouteGraphAccount(accountID int) {
	if s == nil || accountID <= 0 {
		return
	}
	routegraph.RemoveAccount(accountID)
	s.stateCache.Delete(accountID)
}

func (s *Scheduler) RefreshRouteGraphUser(ctx context.Context, userID int) {
	if s == nil || userID <= 0 {
		return
	}
	if err := routegraph.RefreshUser(ctx, s.db, userID); err != nil {
		slog.Warn("routegraph_refresh_failed", "entity", "user", "user_id", userID, "error", err)
	}
}

func (s *Scheduler) RemoveRouteGraphUser(userID int) {
	if s == nil || userID <= 0 {
		return
	}
	routegraph.RemoveUser(userID)
}

func (s *Scheduler) RefreshRouteGraphAPIKey(ctx context.Context, keyID int) {
	if s == nil || keyID <= 0 {
		return
	}
	if err := routegraph.RefreshAPIKey(ctx, s.db, keyID); err != nil {
		slog.Warn("routegraph_refresh_failed", "entity", "api_key", "api_key_id", keyID, "error", err)
	}
}

func (s *Scheduler) RemoveRouteGraphAPIKey(keyID int) {
	if s == nil || keyID <= 0 {
		return
	}
	routegraph.RemoveAPIKey(keyID)
}

// Apply 把 forwarder 的判决交给状态机。是 forwarder 与 scheduler 的唯一接触面。
// 非 Success 判决先回退 RPM 配额（上游没真正消耗），再施加状态转移。
func (s *Scheduler) Apply(ctx context.Context, accountID int, j Judgment, reservations ...*RPMReservation) {
	if !j.Kind.IsSuccess() {
		s.DecrementRPM(ctx, accountID, reservations...)
	}
	s.state.Apply(ctx, accountID, j)
}

// IncrementRPM 递增 RPM 计数。
func (s *Scheduler) IncrementRPM(ctx context.Context, accountID int) {
	if _, err := s.rpm.IncrementRPM(ctx, accountID); err != nil {
		slog.Debug("递增 RPM 计数失败", "account_id", accountID, "error", err)
	}
}

// TryIncrementRPM 原子检查上限并递增。已达上限返回 false（未递增）。
func (s *Scheduler) TryIncrementRPM(ctx context.Context, accountID int, maxRPM int, reservations ...*RPMReservation) bool {
	allowed, err := s.TryIncrementRPMWithError(ctx, accountID, maxRPM, reservations...)
	if err != nil {
		slog.Debug("原子递增 RPM 失败", "account_id", accountID, "error", err)
		return false
	}
	return allowed
}

func (s *Scheduler) TryIncrementRPMWithError(ctx context.Context, accountID int, maxRPM int, reservations ...*RPMReservation) (bool, error) {
	return s.rpm.TryIncrementRPM(ctx, accountID, maxRPM, reservations...)
}

// DecrementRPM 回退 RPM 计数（请求未实际消耗上游配额时调用）。
func (s *Scheduler) DecrementRPM(ctx context.Context, accountID int, reservations ...*RPMReservation) {
	s.rpm.DecrementRPM(ctx, accountID, reservations...)
}

// RefreshSession 刷新会话时间戳（成功时调用）。
func (s *Scheduler) RefreshSession(ctx context.Context, accountID int, sessionID string, extra map[string]interface{}) {
	if sessionID == "" {
		return
	}
	idleTimeout := time.Duration(ExtraInt(extra, "session_idle_timeout")) * time.Second
	if idleTimeout <= 0 {
		idleTimeout = defaultSessionIdleTimeout
	}
	if err := s.session.RefreshSession(ctx, accountID, sessionID, idleTimeout); err != nil {
		slog.Debug("刷新会话时间戳失败", "account_id", accountID, "error", err)
	}
}

// RegisterSession 登记会话（选中账号时调用）。
func (s *Scheduler) RegisterSession(ctx context.Context, accountID int, sessionID string, extra map[string]interface{}) bool {
	if sessionID == "" {
		return true
	}
	maxSessions := ExtraInt(extra, "max_sessions")
	if maxSessions <= 0 {
		return true
	}
	idleTimeout := time.Duration(ExtraInt(extra, "session_idle_timeout")) * time.Second
	if idleTimeout <= 0 {
		idleTimeout = defaultSessionIdleTimeout
	}
	allowed, _ := s.session.RegisterSession(ctx, accountID, sessionID, maxSessions, idleTimeout)
	return allowed
}

// defaultMsgLockWait msg lock 的默认 wait timeout。
// 消息锁默认关闭；仅 account.extra.msg_lock_enabled=true 时启用。
// 通过 account.extra.msg_lock_wait_seconds 可调整等待时长。
const defaultMsgLockWait = 3 * time.Second

// MessageLockEnabled 返回账号是否显式启用真实用户消息串行锁。
func MessageLockEnabled(extra map[string]interface{}) bool {
	return ExtraBool(extra, "msg_lock_enabled")
}

// MessageLockMaxWaiters 返回账号消息锁实际生效的排队上限。
func MessageLockMaxWaiters(extra map[string]interface{}) int {
	maxWaiters := ExtraInt(extra, "msg_lock_max_waiters")
	if maxWaiters <= 0 {
		return defaultMaxWaiters
	}
	return maxWaiters
}

// AcquireMessageLock 真实用户消息的账号级串行锁。
// wait timeout：extra.msg_lock_wait_seconds > 0 时用配置值，否则用 defaultMsgLockWait。
// max waiters：extra.msg_lock_max_waiters > 0 时限制同账号排队请求数，默认 defaultMaxWaiters。
func (s *Scheduler) AcquireMessageLock(ctx context.Context, accountID int, requestID string, extra map[string]interface{}) (bool, error) {
	lockTTL := defaultLockTTL
	if ttlSec := ExtraInt(extra, "msg_lock_ttl_seconds"); ttlSec > 0 {
		lockTTL = time.Duration(ttlSec) * time.Second
	}
	wait := defaultMsgLockWait
	if waitSec := ExtraInt(extra, "msg_lock_wait_seconds"); waitSec > 0 {
		wait = time.Duration(waitSec) * time.Second
	}
	maxWaiters := MessageLockMaxWaiters(extra)
	return s.msgQueue.WaitAcquire(ctx, accountID, requestID, lockTTL, wait, maxWaiters)
}

// MessageQueueStats returns message-lock waiter counters for runtime monitoring.
func (s *Scheduler) MessageQueueStats(ctx context.Context) MessageQueueStats {
	if s == nil || s.msgQueue == nil {
		return MessageQueueStats{}
	}
	return s.msgQueue.Stats(ctx)
}

// ReleaseMessageLock 释放消息锁。
func (s *Scheduler) ReleaseMessageLock(ctx context.Context, accountID int, requestID string) {
	if err := s.msgQueue.Release(ctx, accountID, requestID); err != nil {
		slog.Debug("释放消息锁失败", "account_id", accountID, "error", err)
	}
}

// EnforceMessageDelay 按 RPM 均摊延迟。
func (s *Scheduler) EnforceMessageDelay(ctx context.Context, accountID int, extra map[string]interface{}) {
	baseRPM := ExtraInt(extra, "base_rpm")
	if baseRPM <= 0 {
		baseRPM = ExtraInt(extra, "max_rpm")
	}
	if baseRPM <= 0 {
		return
	}
	if err := s.msgQueue.EnforceDelay(ctx, accountID, baseRPM); err != nil {
		slog.Debug("消息延迟失败", "account_id", accountID, "error", err)
	}
}

// AddWindowCost 请求计费后增量更新窗口费用。
func (s *Scheduler) AddWindowCost(ctx context.Context, accountID int, cost float64) {
	s.windowCost.AddCost(ctx, accountID, cost)
}

// ListFamilyCooldowns 返回指定账号当前生效中的所有家族级限流冷却。
// 后台管理页用来展示"哪个账号的哪个家族被限流了，还剩多久"。
func (s *Scheduler) ListFamilyCooldowns(ctx context.Context, accountID int) []FamilyCooldownEntry {
	if s.familyCooldown == nil {
		return nil
	}
	return s.familyCooldown.List(ctx, accountID)
}

// ListFamilyCooldownsBatch 批量返回多个账号当前生效中的所有家族级限流冷却。
func (s *Scheduler) ListFamilyCooldownsBatch(ctx context.Context, accountIDs []int) map[int][]FamilyCooldownEntry {
	if s.familyCooldown == nil {
		return nil
	}
	return s.familyCooldown.ListBatch(ctx, accountIDs)
}

// ClearFamilyCooldowns 清除指定账号当前所有家族级限流冷却。
func (s *Scheduler) ClearFamilyCooldowns(ctx context.Context, accountID int) int {
	if s.familyCooldown == nil {
		return 0
	}
	cleared := s.familyCooldown.ClearAccount(ctx, accountID)
	if cleared > 0 {
		s.state.publishAccountFamilyCooldownClear(accountID)
	}
	return cleared
}
