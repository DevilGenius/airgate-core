package plugin

import (
	"context"
	"errors"
	"net/http"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"google.golang.org/grpc/codes"
	grpcstatus "google.golang.org/grpc/status"

	"github.com/gin-gonic/gin"

	"github.com/DevilGenius/airgate-core/ent"
	"github.com/DevilGenius/airgate-core/internal/auth"
	"github.com/DevilGenius/airgate-core/internal/billing"

	"github.com/DevilGenius/airgate-core/internal/monitoring"
	"github.com/DevilGenius/airgate-core/internal/requestmonitoring"

	"github.com/DevilGenius/airgate-core/internal/routing"
	"github.com/DevilGenius/airgate-core/internal/scheduler"
	"github.com/DevilGenius/airgate-core/internal/server/middleware"
	sdk "github.com/DevilGenius/airgate-sdk/sdkgo"
)

// 访问日志富化键的本地别名，避免在大量 c.Set 处重复写出包名。
const (
	ginCtxKeyModel     = middleware.CtxKeyAccessModel
	ginCtxKeyPlatform  = middleware.CtxKeyAccessPlatform
	ginCtxKeyAccountID = middleware.CtxKeyAccessAccountID
	ginCtxKeyAttempts  = middleware.CtxKeyAccessAttempts
)

// Forwarder 请求转发器：认证 → 余额预检 → 调度 → 并发闸门 → 转发 → 判决 → 计费 → 记录。
type Forwarder struct {
	db                   *ent.Client
	manager              *Manager
	scheduler            *scheduler.Scheduler
	concurrency          *scheduler.ConcurrencyManager
	capacityQueue        *scheduler.CapacityQueue
	calculator           *billing.Calculator
	recorder             *billing.Recorder
	monitor              monitoring.Recorder
	requestMonitor       requestmonitoring.Recorder
	requestTraceEnabled  atomic.Bool
	clientLimiter        *clientLimiter
	clientLimiterOnce    sync.Once
	credentialLocks      sync.Map
	credentialPersistSem chan struct{}
}

// NewForwarder 创建转发器。
func NewForwarder(
	db *ent.Client,
	manager *Manager,
	sched *scheduler.Scheduler,
	concurrency *scheduler.ConcurrencyManager,
	calculator *billing.Calculator,
	recorder *billing.Recorder,
) *Forwarder {
	return &Forwarder{
		db:                   db,
		manager:              manager,
		scheduler:            sched,
		concurrency:          concurrency,
		capacityQueue:        scheduler.NewCapacityQueue(capacityQueueMaxWaitersPerPool, capacityQueueMaxTotalWaiters),
		calculator:           calculator,
		recorder:             recorder,
		clientLimiter:        newClientLimiter(),
		credentialPersistSem: make(chan struct{}, 32),
	}
}

// CapacityQueueStats exposes the bounded pool queue without coupling runtime
// monitoring to Forwarder internals.
func (f *Forwarder) CapacityQueueStats() scheduler.CapacityQueueStats {
	if f == nil || f.capacityQueue == nil {
		return scheduler.CapacityQueueStats{}
	}
	return f.capacityQueue.Stats()
}

func (f *Forwarder) getClientLimiter() *clientLimiter {
	if f == nil {
		return nil
	}
	f.clientLimiterOnce.Do(func() {
		if f.clientLimiter == nil {
			f.clientLimiter = newClientLimiter()
		}
	})
	return f.clientLimiter
}

// SetMonitorRecorder injects the best-effort monitor event recorder.
func (f *Forwarder) SetMonitorRecorder(recorder monitoring.Recorder) {
	if f == nil {
		return
	}
	f.monitor = recorder
	if requestRecorder, ok := any(recorder).(requestmonitoring.Recorder); ok {
		f.requestMonitor = requestRecorder
	}
}

// SetRequestMonitorRecorder injects the best-effort request monitor recorder.
func (f *Forwarder) SetRequestMonitorRecorder(recorder requestmonitoring.Recorder) {
	if f == nil {
		return
	}
	f.requestMonitor = recorder
}

// SetRequestTraceEnabled enables or disables final-error raw tracing at runtime.
func (f *Forwarder) SetRequestTraceEnabled(enabled bool) {
	if f == nil {
		return
	}
	f.requestTraceEnabled.Store(enabled)
}

// RequestTraceEnabled reports the current runtime trace state.
func (f *Forwarder) RequestTraceEnabled() bool {
	return f != nil && f.requestTraceEnabled.Load()
}

// maxFailoverAttempts 单次请求的最大 failover 次数。
const maxFailoverAttempts = 3

// Shared across routes and attempts. Local collisions must not turn an A-sized
// pool into A repeated full eligibility scans in one HTTP request.
const maxLocalCapacityProbes = 8

// capacityQueueWaitTimeout 是一次客户端请求在所有路由间共享的总容量等待预算。
// 队列只吸收短暂槽位竞争；持续过载在 1 秒内快速返回 429。
const capacityQueueWaitTimeout = time.Second

const (
	capacityQueueMaxWaitersPerPool = 64
	capacityQueueMaxTotalWaiters   = 1024
)

// 499 是 nginx 风格的 Client Closed Request，仅用于本地日志和状态归类。
const statusClientClosedRequest = 499

// allRoutesFailedDefaultRetryAfter 客户端最终被拒时，若没有任何上游 RetryAfter 可参考
// （比如 max_concurrency 打满、所有账号都在冷却但 state_until 没回填到这一层），
// 给客户端一个保守的退避建议。1s 既能避免雪崩，又比 60s 更贴合"瞬时打满"的真实恢复节奏。
const allRoutesFailedDefaultRetryAfter = time.Second

func canceledRequestStatus(err error) int {
	switch {
	case err == nil:
		return 0
	case errors.Is(err, context.Canceled):
		return statusClientClosedRequest
	case errors.Is(err, context.DeadlineExceeded):
		return http.StatusGatewayTimeout
	default:
		return 0
	}
}

func canceledForwardStatus(ctx context.Context) int {
	if errors.Is(context.Cause(ctx), scheduler.ErrLeaseLost) {
		return http.StatusServiceUnavailable
	}
	return canceledRequestStatus(ctx.Err())
}

func recoverContinuationPickAccountError(state *forwardState, err error) (handled bool, recovered bool, recoverErr error) {
	return recoverContinuationPickAccountErrorWithManager(nil, state, err)
}

func (f *Forwarder) recoverContinuationPickAccountError(state *forwardState, err error) (handled bool, recovered bool, recoverErr error) {
	var manager *Manager
	if f != nil {
		manager = f.manager
	}
	return recoverContinuationPickAccountErrorWithManager(manager, state, err)
}

func recoverContinuationPickAccountErrorWithManager(manager *Manager, state *forwardState, err error) (handled bool, recovered bool, recoverErr error) {
	if !isRecoverableContinuationPickAccountError(err) {
		return false, false, nil
	}
	recovered, recoverErr = recoverContinuationAffinityMissingWithManager(manager, state)
	return true, recovered, recoverErr
}

func isRecoverableContinuationPickAccountError(err error) bool {
	return errors.Is(err, scheduler.ErrContinuationCapacityExceeded) ||
		errors.Is(err, scheduler.ErrContinuationAffinityMissing) ||
		errors.Is(err, scheduler.ErrPreviousResponseAffinitySkip)
}

func markCanceledRequest(c *gin.Context, status int) {
	if c == nil || status == 0 || c.Writer.Written() {
		return
	}
	if status == http.StatusServiceUnavailable {
		openAIRateLimitError(c, status, "lease_lost", "执行租约已丢失，请稍后重试", time.Second)
		return
	}
	c.Status(status)
}

func finalizeRequestContext(ctx context.Context) context.Context {
	if canceledRequestStatus(ctx.Err()) != 0 {
		return context.Background()
	}
	return ctx
}

func hasForwardResult(execution forwardExecution) bool {
	if execution.outcome.Kind != sdk.OutcomeUnknown {
		return true
	}
	if execution.outcome.Upstream.StatusCode > 0 || len(execution.outcome.Upstream.Body) > 0 || len(execution.outcome.Upstream.Headers) > 0 {
		return true
	}
	return execution.outcome.Usage != nil || len(execution.outcome.UpdatedCredentials) > 0
}

type allRoutesFailureSummary struct {
	rateLimitedSeen             bool
	rateLimitedRetryAfter       time.Duration
	localCapacitySeen           bool
	continuationUnavailable     bool
	continuationAffinityMissing bool
	accountUnavailable          bool
	accountDeadSeen             bool
	upstreamTimeoutSeen         bool
	upstreamFailureSeen         bool
	contextTooLargeSeen         bool
}

func (s *allRoutesFailureSummary) recordExecution(execution forwardExecution) {
	switch execution.outcome.Kind {
	case sdk.OutcomeAccountRateLimited:
		s.rateLimitedSeen = true
		s.recordRetryAfter(execution.outcome.RetryAfter)
	case sdk.OutcomeAccountDead:
		s.accountDeadSeen = true
	case sdk.OutcomeAccountUnavailable, sdk.OutcomeAccountQuotaExhausted:
		s.accountUnavailable = true
	case sdk.OutcomeUpstreamTransient:
		if isTimeoutFailure(execution) {
			s.upstreamTimeoutSeen = true
			return
		}
		s.upstreamFailureSeen = true
	case sdk.OutcomeFamilyTransient:
		s.upstreamFailureSeen = true
	case sdk.OutcomeUnknown:
		if execution.err != nil {
			s.upstreamFailureSeen = true
		}
	}
}

func (s *allRoutesFailureSummary) recordRetryAfter(retryAfter time.Duration) {
	if retryAfter <= 0 {
		return
	}
	if s.rateLimitedRetryAfter == 0 || retryAfter < s.rateLimitedRetryAfter {
		s.rateLimitedRetryAfter = retryAfter
	}
}

func (s *allRoutesFailureSummary) recordPickAccountError(err error) {
	if errors.Is(err, scheduler.ErrContinuationCapacityExceeded) {
		s.continuationUnavailable = true
		return
	}
	if errors.Is(err, scheduler.ErrContinuationAffinityMissing) {
		s.continuationAffinityMissing = true
		return
	}
	s.accountUnavailable = true
}

func (s *allRoutesFailureSummary) recordLocalCapacityFailure() {
	s.localCapacitySeen = true
}

func (s *allRoutesFailureSummary) recordContinuationRecoveryError(err error) bool {
	if errors.Is(err, errContinuationRecoveryContextTooLarge) {
		s.contextTooLargeSeen = true
		return true
	}
	return false
}

type allRoutesFailureResponse struct {
	status     int
	errType    string
	code       string
	message    string
	retryAfter time.Duration
}

func writeAllRoutesFailed(c *gin.Context, summary allRoutesFailureSummary) {
	writeAllRoutesFailedResponse(c, selectAllRoutesFailureResponse(summary))
}

func writeAllRoutesFailedResponse(c *gin.Context, response allRoutesFailureResponse) {
	if response.status == http.StatusTooManyRequests {
		openAIRateLimitError(c, response.status, response.code, response.message, response.retryAfter)
		return
	}
	openAIError(c, response.status, response.errType, response.code, response.message)
}

func selectAllRoutesFailureResponse(summary allRoutesFailureSummary) allRoutesFailureResponse {
	if summary.contextTooLargeSeen {
		return allRoutesFailureResponse{
			status:  http.StatusRequestEntityTooLarge,
			errType: "invalid_request_error",
			code:    "context_too_large",
			message: contextTooLargeMessage,
		}
	}
	if summary.continuationAffinityMissing {
		return allRoutesFailureResponse{
			status:  http.StatusBadRequest,
			errType: "invalid_request_error",
			code:    "continuation_affinity_missing",
			message: "无法定位 previous_response_id 对应的上游会话，请使用同一会话重试或提供完整上下文",
		}
	}
	if summary.rateLimitedSeen {
		retryAfter := summary.rateLimitedRetryAfter
		if retryAfter <= 0 {
			retryAfter = allRoutesFailedDefaultRetryAfter
		}
		return allRoutesFailureResponse{
			status:     http.StatusTooManyRequests,
			errType:    "rate_limit_error",
			code:       "account_rate_limited",
			message:    "上游账号当前被限流，请稍后重试",
			retryAfter: retryAfter,
		}
	}
	if summary.continuationUnavailable {
		return allRoutesFailureResponse{
			status:     http.StatusTooManyRequests,
			errType:    "rate_limit_error",
			code:       "continuation_unavailable",
			message:    "续链上下文暂不可用，请稍后重试或提供完整上下文",
			retryAfter: allRoutesFailedDefaultRetryAfter,
		}
	}
	if summary.localCapacitySeen {
		return allRoutesFailureResponse{
			status:     http.StatusTooManyRequests,
			errType:    "rate_limit_error",
			code:       "account_capacity_exhausted",
			message:    "上游容量暂时不足，请稍后重试",
			retryAfter: allRoutesFailedDefaultRetryAfter,
		}
	}
	if summary.upstreamTimeoutSeen {
		return allRoutesFailureResponse{
			status:  http.StatusGatewayTimeout,
			errType: "server_error",
			code:    "upstream_timeout",
			message: "上游请求超时，请稍后重试",
		}
	}
	if summary.upstreamFailureSeen {
		return allRoutesFailureResponse{
			status:  http.StatusBadGateway,
			errType: "server_error",
			code:    "upstream_error",
			message: "上游服务暂不可用，请稍后重试",
		}
	}
	if summary.accountUnavailable {
		return allRoutesFailureResponse{
			status:     http.StatusTooManyRequests,
			errType:    "rate_limit_error",
			code:       "account_attempts_exhausted",
			message:    "上游账号尝试已耗尽，请稍后重试",
			retryAfter: allRoutesFailedDefaultRetryAfter,
		}
	}
	if summary.accountDeadSeen {
		return allRoutesFailureResponse{
			status:  http.StatusServiceUnavailable,
			errType: "server_error",
			code:    "no_available_account",
			message: "暂无可用上游账号，请稍后重试",
		}
	}
	return allRoutesFailureResponse{
		status:  http.StatusServiceUnavailable,
		errType: "server_error",
		code:    "all_routes_failed",
		message: "请求暂时无法完成，请稍后重试",
	}
}

func returnableUpstream(up sdk.UpstreamResponse) bool {
	return up.StatusCode > 0 && len(up.Body) > 0
}

func isTimeoutFailure(execution forwardExecution) bool {
	if execution.outcome.Upstream.StatusCode == http.StatusGatewayTimeout {
		return true
	}
	if errors.Is(execution.err, context.DeadlineExceeded) {
		return true
	}
	var timeoutErr interface{ Timeout() bool }
	if errors.As(execution.err, &timeoutErr) && timeoutErr.Timeout() {
		return true
	}
	reason := strings.ToLower(judgmentReason(execution))
	return strings.Contains(reason, "timeout") || strings.Contains(reason, "timed out") || strings.Contains(reason, "deadline exceeded")
}

func routesForAPIKey(state *forwardState) []routing.Candidate {
	if state == nil || state.keyInfo == nil {
		return nil
	}
	if !apiKeyGroupMatchResult(state).OK {
		return nil
	}
	route := keyInfoRoute(state.keyInfo)
	route.Platform = state.requestedPlatform
	route.DispatchPlans = state.dispatch.Plans()
	return []routing.Candidate{route}
}

func apiKeyGroupMatchResult(state *forwardState) routing.GroupMatchResult {
	if state == nil || state.keyInfo == nil {
		return routing.GroupMatchResult{}
	}
	return routing.GroupMatchesRequirements(entGroupFromKeyInfo(state.keyInfo), state.requirements)
}

func entGroupFromKeyInfo(keyInfo *auth.APIKeyInfo) *ent.Group {
	if keyInfo == nil {
		return nil
	}
	return &ent.Group{
		ID:                keyInfo.GroupID,
		OperationPolicies: keyInfo.GroupOperationPolicies,
	}
}

func keyInfoRoute(keyInfo *auth.APIKeyInfo) routing.Candidate {
	return routing.Candidate{
		GroupID:                keyInfo.GroupID,
		EffectiveRate:          billing.ResolveBillingRateForGroup(keyInfo.UserGroupRates, keyInfo.GroupID, keyInfo.GroupRateMultiplier),
		GroupRateMultiplier:    keyInfo.GroupRateMultiplier,
		GroupServiceTier:       keyInfo.GroupServiceTier,
		GroupOperationPolicies: cloneOperationPolicies(keyInfo.GroupOperationPolicies),
		GroupPluginSettings:    clonePluginSettings(keyInfo.GroupPluginSettings),
	}
}

func keyInfoForRoute(base *auth.APIKeyInfo, route routing.Candidate) *auth.APIKeyInfo {
	info := *base
	info.GroupID = route.GroupID
	info.GroupRateMultiplier = route.GroupRateMultiplier
	info.GroupServiceTier = route.GroupServiceTier
	info.GroupOperationPolicies = cloneOperationPolicies(route.GroupOperationPolicies)
	info.GroupPluginSettings = clonePluginSettings(route.GroupPluginSettings)
	return &info
}

// canFailover 是否允许换账号重试。
// 流式已写入 → 不可；err 非 nil（插件自身崩）→ 可；
// 其余由 Kind.ShouldFailover() 决定。图片提交同样使用这套判定。
func (f *Forwarder) canFailover(c *gin.Context, state *forwardState, execution forwardExecution) bool {
	if terminalForwardFailure(execution.outcome, execution.err) {
		c.Header("X-Should-Retry", "false")
		return false
	}
	if state.stream && c.Writer.Written() {
		return false
	}
	if state.requireContinuationAffinity {
		return false
	}
	if execution.outcome.Kind == sdk.OutcomeClientError {
		return false
	}
	if execution.err != nil {
		return true
	}
	return execution.outcome.ShouldFailover()
}

func terminalForwardFailure(outcome sdk.ForwardOutcome, err error) bool {
	return outcome.FailoverScope == sdk.FailoverScopeTerminal || grpcstatus.Code(err) == codes.ResourceExhausted
}

func (f *Forwarder) canDispatchCandidateFailover(c *gin.Context, state *forwardState, execution forwardExecution) bool {
	if execution.outcome.FailoverScope != sdk.FailoverScopeDispatchCandidate {
		return false
	}
	if state == nil {
		return false
	}
	if state.stream && c.Writer.Written() {
		return false
	}
	if state.requireContinuationAffinity {
		return false
	}
	return state.advanceDispatchCandidate()
}

func canStartForwardAttempt(state *forwardState, attempt int) bool {
	return attempt < maxFailoverAttempts
}
