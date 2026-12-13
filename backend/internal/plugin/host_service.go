package plugin

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"sync/atomic"
	"time"

	"github.com/google/uuid"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	"github.com/DevilGenius/airgate-core/ent"
	"github.com/DevilGenius/airgate-core/internal/billing"
	"github.com/DevilGenius/airgate-core/internal/dispatchresolver"
	"github.com/DevilGenius/airgate-core/internal/routegraph"
	"github.com/DevilGenius/airgate-core/internal/routing"
	"github.com/DevilGenius/airgate-core/internal/scheduler"
	pb "github.com/DevilGenius/airgate-sdk/protocol/proto"
	sdk "github.com/DevilGenius/airgate-sdk/sdkgo"
)

// HostService 是 Core 暴露给插件的反向 gRPC 能力的"底层实现"。
//
// 它本身不做插件 capability 校验。真正面向插件的实现是 pluginHostHandle，
// 它在 Invoke / InvokeStream 入口按 method 做 capability 校验，再委托给本结构。
//
// 设计原则（详见 ADR-0001）：
//   - 提供通用平台原语层——新增插件应只组合已有 RPC，无需扩 proto；
//   - probe.forward 与生成请求严格隔离：跳过 usage_log 写入和余额扣款，
//     但仍然上报健康状态；
//   - gateway.forward 与 HTTP 共用原生生成、调度和结算管线；
//   - 不要求插件持有 admin_api_key——broker 子进程隧道天然互信，但仍然要做
//     capability 级权限隔离。
type HostService struct {
	Generate    HostGenerator
	db          *ent.Client
	manager     *Manager
	scheduler   *scheduler.Scheduler
	concurrency *scheduler.ConcurrencyManager
	calculator  *billing.Calculator
	recorder    *billing.Recorder
}

// NewHostService 构造 HostService 工厂。
// 由 server 在创建 Manager + scheduler 之后立即创建并 SetHostService 注入到 Manager。
//
// HostService 自身不实现 pb.CoreInvokeServiceServer——用 NewPluginHandle 给每个插件
// 派生一个 pluginHostHandle 才是真正的 server 实例。
func NewHostService(
	db *ent.Client,
	mgr *Manager,
	sched *scheduler.Scheduler,
	concurrency *scheduler.ConcurrencyManager,
	calculator *billing.Calculator,
	recorder *billing.Recorder,
) *HostService {
	return &HostService{
		db:          db,
		manager:     mgr,
		scheduler:   sched,
		concurrency: concurrency,
		calculator:  calculator,
		recorder:    recorder,
	}
}

// NewPluginHandle 为指定插件派生一个 host handle。
//
// 调用流程：
//  1. Manager 在 spawn 插件之前调本方法创建一个 handle，初始 capability = nil（拒绝所有）
//  2. 把 handle 作为 CoreInvokeImpl 注入 GatewayGRPCPlugin / ExtensionGRPCPlugin / MiddlewareGRPCPlugin
//  3. spawn 完成 → Info() 拿到 capability 列表 → 调 handle.SetCapabilities(...)
//  4. 之后插件调任何 RPC 都会按当前 capability set 过滤
//
// Capability binding completes before Init. A candidate can restore shared
// state during initialization using its own authenticated Host connection.
func (h *HostService) NewPluginHandle(pluginName string) *pluginHostHandle {
	return &pluginHostHandle{base: h, pluginName: pluginName}
}

// ============================================================================
// pluginHostHandle —— 实际暴露给插件的 server，做 capability 校验后委托到 base
// ============================================================================

// pluginHostHandle 是一个 per-plugin 的 CoreInvokeServiceServer。
//
// 持有一个不可变的 base + 一个可变的 capability set（atomic 保护）。每个 RPC 入口先
// requireMethod 再委托。capability set 的写入是 spawn 后由 manager 完成的，写入之后
// 在该插件生命周期内通常不再变（OnConfigUpdate 重新走 Init 时会重新创建 handle）。
type pluginHostHandle struct {
	pb.UnimplementedCoreInvokeServiceServer

	base       *HostService
	pluginName string

	// caps 指针指向一个 map[sdk.Capability]bool。nil = capability 尚未绑定，所有 RPC 都拒绝。
	// 用 atomic.Pointer 是为了让 SetCapabilities 与 RPC 处理并发安全，无需 mutex。
	caps atomic.Pointer[map[sdk.Capability]bool]
}

// SetCapabilities 由 Manager 在 spawn 完成、Info() 拿到 capability 列表后调用。
//
// 空 set（len=0）== 显式声明"什么都不要"，所有 RPC 都被拒。
func (h *pluginHostHandle) SetCapabilities(caps map[sdk.Capability]bool) {
	cloned := make(map[sdk.Capability]bool, len(caps))
	for k, v := range caps {
		cloned[k] = v
	}
	h.caps.Store(&cloned)
}

func (h *pluginHostHandle) requireMethod(method string) error {
	caps := h.caps.Load()
	if caps == nil {
		slog.Warn("host_service_capability_unbound",
			sdk.LogFieldPluginID, h.pluginName, "method", method)
		return status.Errorf(codes.PermissionDenied,
			"plugin %q capabilities are not bound", h.pluginName)
	}
	if (*caps)[sdk.CapabilityHostInvoke] || (*caps)[sdk.CapabilityForHostMethod(method)] {
		return nil
	}
	slog.Warn("host_service_method_denied",
		sdk.LogFieldPluginID, h.pluginName, "method", method)
	return status.Errorf(codes.PermissionDenied,
		"plugin %q lacks host invoke capability for method %q", h.pluginName, method)
}

func (h *pluginHostHandle) Invoke(ctx context.Context, req *pb.HostInvokeRequest) (*pb.HostInvokeResponse, error) {
	if req == nil || req.Method == "" {
		return nil, status.Error(codes.InvalidArgument, "method 不能为空")
	}
	if err := h.requireMethod(req.Method); err != nil {
		return nil, err
	}
	payload, err := h.base.invoke(ctx, h.pluginName, req.Method, req.Payload, req.IdempotencyKey, req.Metadata)
	if err != nil {
		return nil, err
	}
	encoded, err := json.Marshal(payload)
	if err != nil {
		return nil, status.Errorf(codes.Internal, "encode response payload: %v", err)
	}
	return &pb.HostInvokeResponse{
		Status:   "ok",
		Payload:  encoded,
		Metadata: map[string]string{"method": req.Method},
	}, nil
}

func (h *pluginHostHandle) InvokeStream(stream pb.CoreInvokeService_InvokeStreamServer) error {
	first, err := stream.Recv()
	if err != nil {
		return err
	}
	if first.Method == "" {
		return status.Error(codes.InvalidArgument, "stream 首帧 method 不能为空")
	}
	if err := h.requireMethod(first.Method); err != nil {
		return err
	}
	return h.base.invokeStream(stream.Context(), h.pluginName, first, stream)
}

const (
	hostMethodSchedulerSelectAccount = "scheduler.select_account"
	hostMethodSchedulerReportResult  = "scheduler.report_account_result"
	hostMethodProbeForward           = "probe.forward"
	hostMethodGroupsList             = "groups.list"
	hostMethodGatewayForward         = "gateway.forward"
	hostMethodPlatformsList          = "platforms.list"
	hostMethodModelsList             = "models.list"
	hostMethodUsersGet               = "users.get"
	hostMethodAssetsStore            = "assets.store"
	hostMethodAssetsStoreURL         = "assets.store_url"
	hostMethodAssetsGetURL           = "assets.get_url"
	hostMethodAssetsGetBytes         = "assets.get_bytes"
	hostMethodAssetsDelete           = "assets.delete"
	hostMethodTasksCreate            = "tasks.create"
	hostMethodTasksUpdate            = "tasks.update"
	hostMethodTasksGet               = "tasks.get"
	hostMethodTasksList              = "tasks.list"
	hostMethodTasksDelete            = "tasks.delete"
)

func (h *HostService) invoke(
	ctx context.Context,
	pluginID, method string,
	payload []byte,
	idempotencyKey string,
	metadata map[string]string,
) (map[string]interface{}, error) {
	_ = metadata
	switch method {
	case sdk.CredentialsCASMethod:
		return h.persistCredentials(ctx, pluginID, payload)
	case sdk.RuntimeStateMethod:
		if h.manager == nil {
			return nil, status.Error(codes.Unavailable, "runtime state unavailable")
		}
		return h.manager.runtimeState.invoke(ctx, pluginID, payload)
	case hostMethodSchedulerSelectAccount:
		var req hostSelectAccountRequest
		if err := decodeHostPayload(payload, &req); err != nil {
			return nil, err
		}
		return h.selectAccount(ctx, req)
	case hostMethodSchedulerReportResult:
		var req hostReportAccountResultRequest
		if err := decodeHostPayload(payload, &req); err != nil {
			return nil, err
		}
		return h.reportAccountResult(ctx, req)
	case hostMethodProbeForward:
		var req hostProbeForwardRequest
		if err := decodeHostPayload(payload, &req); err != nil {
			return nil, err
		}
		return h.probeForward(ctx, req)
	case hostMethodGroupsList:
		return h.listGroups(ctx)
	case hostMethodGatewayForward:
		var req hostForwardRequest
		if err := decodeHostPayload(payload, &req); err != nil {
			return nil, err
		}
		return h.generate(ctx, pluginID, req, nil)
	case hostMethodPlatformsList:
		return h.listPlatforms(ctx)
	case hostMethodModelsList:
		var req hostListModelsRequest
		if err := decodeHostPayload(payload, &req); err != nil {
			return nil, err
		}
		return h.listModels(ctx, req)
	case hostMethodUsersGet:
		var req hostGetUserInfoRequest
		if err := decodeHostPayload(payload, &req); err != nil {
			return nil, err
		}
		return h.getUserInfo(ctx, req)
	case hostMethodAssetsStore:
		var req hostStoreAssetRequest
		if err := decodeHostPayload(payload, &req); err != nil {
			return nil, err
		}
		return h.storeAsset(ctx, req)
	case hostMethodAssetsStoreURL:
		var req hostStoreAssetFromURLRequest
		if err := decodeHostPayload(payload, &req); err != nil {
			return nil, err
		}
		return h.storeAssetFromURL(ctx, req)
	case hostMethodAssetsGetURL:
		var req hostGetAssetURLRequest
		if err := decodeHostPayload(payload, &req); err != nil {
			return nil, err
		}
		return h.getAssetURL(ctx, req)
	case hostMethodAssetsGetBytes:
		var req hostGetAssetBytesRequest
		if err := decodeHostPayload(payload, &req); err != nil {
			return nil, err
		}
		return h.getAssetBytes(ctx, req)
	case hostMethodAssetsDelete:
		var req hostDeleteAssetRequest
		if err := decodeHostPayload(payload, &req); err != nil {
			return nil, err
		}
		return h.deleteAsset(ctx, req)
	case hostMethodTasksCreate:
		var req hostCreateTaskRequest
		if err := decodeHostPayload(payload, &req); err != nil {
			return nil, err
		}
		if idempotencyKey != "" && req.IdempotencyKey == "" {
			req.IdempotencyKey = idempotencyKey
		}
		return h.createTask(ctx, pluginID, req)
	case hostMethodTasksUpdate:
		var req hostUpdateTaskRequest
		if err := decodeHostPayload(payload, &req); err != nil {
			return nil, err
		}
		return h.updateTask(ctx, pluginID, req)
	case hostMethodTasksGet:
		var req hostGetTaskRequest
		if err := decodeHostPayload(payload, &req); err != nil {
			return nil, err
		}
		return h.getTask(ctx, pluginID, req)
	case hostMethodTasksList:
		var req hostListTasksRequest
		if err := decodeHostPayload(payload, &req); err != nil {
			return nil, err
		}
		return h.listTasks(ctx, pluginID, req)
	case hostMethodTasksDelete:
		var req hostDeleteTaskRequest
		if err := decodeHostPayload(payload, &req); err != nil {
			return nil, err
		}
		return h.deleteTask(ctx, pluginID, req)
	default:
		return nil, status.Errorf(codes.Unimplemented, "unknown host method: %s", method)
	}
}

func (h *HostService) invokeStream(
	ctx context.Context,
	pluginID string,
	first *pb.HostStreamFrame,
	stream pb.CoreInvokeService_InvokeStreamServer,
) error {
	switch first.Method {
	case hostMethodGatewayForward:
		var req hostForwardRequest
		if err := decodeHostPayload(first.Payload, &req); err != nil {
			return err
		}
		req.Stream = true
		_, err := h.generate(ctx, pluginID, req, stream)
		return err
	default:
		return status.Errorf(codes.Unimplemented, "unknown host stream method: %s", first.Method)
	}
}

func decodeHostPayload(payload []byte, out interface{}) error {
	if len(payload) == 0 {
		return nil
	}
	if err := json.Unmarshal(payload, out); err != nil {
		return status.Errorf(codes.InvalidArgument, "invalid payload JSON: %v", err)
	}
	return nil
}

type hostSelectAccountRequest struct {
	Platform          string  `json:"platform"`
	GroupID           int64   `json:"group_id"`
	Model             string  `json:"model"`
	Method            string  `json:"method"`
	Path              string  `json:"path"`
	Body              any     `json:"body"`
	SessionID         string  `json:"session_id"`
	ExcludeAccountIDs []int64 `json:"exclude_account_ids"`
}

type hostReportAccountResultRequest struct {
	AccountID int64  `json:"account_id"`
	Success   bool   `json:"success"`
	ErrorMsg  string `json:"error_msg"`
}

type hostProbeForwardRequest struct {
	Platform string `json:"platform"`
	GroupID  int64  `json:"group_id"`
	Model    string `json:"model"`
}

type hostForwardRequest struct {
	UserID         int64                  `json:"user_id"`
	GroupID        int64                  `json:"group_id"`
	APIKeyID       int64                  `json:"api_key_id,omitempty"`
	TaskID         int64                  `json:"task_id,omitempty"`
	UpstreamTaskID string                 `json:"upstream_task_id,omitempty"`
	Model          string                 `json:"model"`
	Method         string                 `json:"method"`
	Path           string                 `json:"path"`
	Headers        map[string]interface{} `json:"headers"`
	Body           interface{}            `json:"body"`
	Stream         bool                   `json:"stream"`
}

type hostListModelsRequest struct {
	UserID    int64  `json:"user_id"`
	GroupID   int64  `json:"group_id"`
	Platform  string `json:"platform"`
	Operation string `json:"operation"`
}

type hostGetUserInfoRequest struct {
	UserID int64 `json:"user_id"`
}

type hostStoreAssetRequest struct {
	UserID        int64  `json:"user_id"`
	Purpose       string `json:"purpose"` // core 枚举：chat/upload/generated/task-input/temp
	ContentType   string `json:"content_type"`
	FileExtension string `json:"file_extension"`
	Data          []byte `json:"data"`
}

type hostStoreAssetFromURLRequest struct {
	UserID    int64  `json:"user_id"`
	Purpose   string `json:"purpose"` // core 枚举：chat/upload/generated/task-input/temp
	SourceURL string `json:"source_url"`
}

type hostGetAssetURLRequest struct {
	ObjectKey string `json:"object_key"`
}

type hostGetAssetBytesRequest struct {
	ObjectKey string `json:"object_key"`
}

type hostDeleteAssetRequest struct {
	ObjectKey string `json:"object_key"`
}

type hostCreateTaskRequest struct {
	PluginID       string                 `json:"plugin_id"`
	TaskType       string                 `json:"task_type"`
	UserID         int64                  `json:"user_id"`
	Input          map[string]interface{} `json:"input"`
	Attributes     map[string]interface{} `json:"attributes"`
	Execution      map[string]interface{} `json:"execution"`
	Priority       int                    `json:"priority"`
	MaxAttempts    int                    `json:"max_attempts"`
	PublicTaskID   string                 `json:"public_task_id"`
	IdempotencyKey string                 `json:"idempotency_key"`
}

type hostUpdateTaskRequest struct {
	TaskID       int64                  `json:"task_id"`
	Status       string                 `json:"status"`
	Progress     *int                   `json:"progress"`
	Stage        *string                `json:"stage"`
	Output       map[string]interface{} `json:"output"`
	Attributes   map[string]interface{} `json:"attributes"`
	Execution    map[string]interface{} `json:"execution"`
	ErrorType    string                 `json:"error_type"`
	ErrorCode    string                 `json:"error_code"`
	ErrorMessage string                 `json:"error_message"`
	UsageID      *int                   `json:"usage_id"`
}

type hostGetTaskRequest struct {
	PluginID     string `json:"plugin_id"`
	TaskID       int64  `json:"task_id"`
	PublicTaskID string `json:"public_task_id"`
	UserID       int64  `json:"user_id"`
}

type hostListTasksRequest struct {
	PluginID string `json:"plugin_id"`
	UserID   int64  `json:"user_id"`
	TaskType string `json:"task_type"`
	Status   string `json:"status"`
	Limit    int    `json:"limit"`
	Offset   int    `json:"offset"`
}

type hostDeleteTaskRequest struct {
	PluginID string `json:"plugin_id"`
	TaskID   int64  `json:"task_id"`
	UserID   int64  `json:"user_id"`
}

// Direct plugin calls use physical models, not the native bundle alias path.
// Never guess between platforms that can serve the same request.
func (h *HostService) hostPlatform(g *routegraph.GroupNode, explicit, path, model string) string {
	if platform := strings.TrimSpace(explicit); platform != "" {
		return platform
	}
	platforms := make(map[string]bool)
	for _, a := range g.AccountsForModel(model) {
		platforms[a.Platform] = true
	}
	if len(platforms) == 1 {
		for p := range platforms {
			return p
		}
	}
	var match string
	for p := range platforms {
		if path != "" && h.manager.MatchPluginByPlatformAndPath(p, path) == nil {
			continue
		}
		if path == "" && !slices.Contains(h.manager.routingRuntime.ProbeModels(p, int64(g.ID)), model) {
			continue
		}
		if match != "" {
			return ""
		}
		match = p
	}
	return match
}

// selectAccount 调度选号：走和真实用户请求完全相同的路径。
func (h *HostService) selectAccount(ctx context.Context, req hostSelectAccountRequest) (map[string]interface{}, error) {
	if req.GroupID <= 0 {
		return nil, status.Error(codes.InvalidArgument, "group_id 必须 > 0")
	}
	g := routegraph.Group(int(req.GroupID))
	if g == nil {
		return nil, status.Error(codes.NotFound, "分组不存在")
	}

	platform := h.hostPlatform(g, req.Platform, req.Path, req.Model)
	if platform == "" {
		return nil, status.Error(codes.InvalidArgument, "请指定调度平台")
	}
	model := req.Model
	if model == "" {
		if models := h.manager.routingRuntime.ProbeModels(platform, req.GroupID); len(models) > 0 {
			model = models[0]
		}
	}

	excludeIDs := make([]int, 0, len(req.ExcludeAccountIDs))
	for _, id := range req.ExcludeAccountIDs {
		excludeIDs = append(excludeIDs, int(id))
	}

	plans := dispatchresolver.ResolveDispatchPlans(
		platform,
		nil,
		hostForwardMethodFromString(req.Method),
		req.Path,
		model,
	)
	acc, plan, err := h.pickHostAccount(ctx, plans, platform, g.ID, req.SessionID, excludeIDs...)
	if err != nil {
		if cerr := hostContextError(err); cerr != nil {
			return nil, cerr
		}
		// scheduler 自身的"无可用账户"是业务可预期错误，用 NotFound 让插件区分
		if errors.Is(err, scheduler.ErrNoAvailableAccount) {
			return nil, status.Error(codes.NotFound, err.Error())
		}
		return nil, status.Error(codes.Internal, err.Error())
	}
	return map[string]interface{}{
		"account_id":   int64(acc.ID),
		"account_name": acc.Name,
		"platform":     acc.Platform,
		"model":        plan.SchedulingModel,
	}, nil
}

// probeForward 黑盒探测：自动调度 + 直接执行 + 反馈状态机。
// 内部 worker，由 pluginHostHandle.ProbeForward 在 capability 校验后调用。
//
// 与普通 forwarder 的区别：
//   - 不写 usage_log（recorder 完全不参与）
//   - 不扣用户余额
//   - 不消耗用户配额
//   - 不走 RPM/并发/window-cost 限流（探测请求不应被限流挡掉，否则失去意义）
//   - 仍然 scheduler.ReportResult，让真实流量和探测共同驱动账号状态机
//
// 失败语义：所有错误都不通过 gRPC error 返回，而是写入 response.error_kind/msg。
// 调用方（探测插件）需要把 error_kind 持久化到自己的 group_health_probes 表。
func (h *HostService) probeForward(ctx context.Context, req hostProbeForwardRequest) (map[string]interface{}, error) {
	start := time.Now()
	resp := map[string]interface{}{}

	if req.GroupID <= 0 {
		return errProbeResp("invalid_arg", "group_id 必须 > 0", start), nil
	}

	g := routegraph.Group(int(req.GroupID))
	if g == nil {
		return errProbeResp("group_not_found", "分组不存在", start), nil
	}
	platform := h.hostPlatform(g, req.Platform, "", req.Model)
	if platform == "" {
		return errProbeResp("invalid_arg", "请指定探测平台", start), nil
	}
	resp["platform"] = platform

	model := req.Model
	if model == "" {
		if models := h.manager.routingRuntime.ProbeModels(platform, req.GroupID); len(models) > 0 {
			model = models[0]
		}
	}
	if model == "" {
		return errProbeResp("no_model", fmt.Sprintf("platform %s 没有可用 model", platform), start), nil
	}
	resp["model"] = model

	plans := dispatchresolver.ResolveDispatchPlans(
		platform,
		nil,
		http.MethodPost,
		"",
		model,
	)
	// 调度选号
	acc, plan, err := h.pickHostAccount(ctx, plans, platform, g.ID, "")
	if err != nil {
		if cerr := hostContextError(err); cerr != nil {
			return nil, cerr
		}
		return errProbeResp("no_account", err.Error(), start), nil
	}
	schedulingModel := plan.SchedulingModel
	resp["account_id"] = int64(acc.ID)

	accFull := acc

	inst := h.manager.GetPluginByPlatform(acc.Platform)
	if inst == nil || inst.Gateway == nil {
		return errProbeResp("plugin_missing", "platform "+acc.Platform+" 没有可用插件", start), nil
	}

	// 探测只执行已选账号和物理模型，不参与用户路由重试。
	fwdCtx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	outcome, fwdErr := inst.RunProbe(fwdCtx, hostSDKAccount(accFull), plan.UpstreamModel(), "hi", nil)
	latency := time.Since(start)
	h.scheduler.RecordModelOutcome(acc.ID, schedulingModel, outcome)
	h.scheduler.RecordHealthProbeResult(ctx, acc.ID)
	resp["latency_ms"] = latency.Milliseconds()
	resp["status_code"] = int64(outcome.Upstream.StatusCode)

	// 插件自身故障（进程异常等）—— 不经过状态机，仅记录。
	if fwdErr != nil {
		resp["success"] = false
		resp["error_kind"] = "plugin_error"
		resp["error_msg"] = truncateProbeErr(fwdErr.Error())
		return resp, nil
	}

	// 探测成功时通知状态机，让降级账号有机会恢复；探测失败时不触发降级，
	// 避免探测模型不可用（如上游缺通道）误伤整个账号的可调度性。
	// 失败信号由 health 插件自行记录到 group_health_probes，不经过账号状态机。
	if outcome.Kind.IsSuccess() {
		h.scheduler.Apply(ctx, acc.ID, scheduler.Judgment{
			Kind:     outcome.Kind,
			Duration: latency,
			IsPool:   accFull.UpstreamIsPool,
			Family:   scheduler.ModelFamily(accFull.Platform, schedulingModel),
		})
	}

	switch outcome.Kind {
	case sdk.OutcomeSuccess:
		resp["success"] = true
	case sdk.OutcomeAccountRateLimited:
		resp["success"] = false
		resp["error_kind"] = "rate_limited"
		resp["error_msg"] = truncateProbeErr(outcome.Reason)
	case sdk.OutcomeAccountDead, sdk.OutcomeAccountQuotaExhausted:
		resp["success"] = false
		resp["error_kind"] = "account_error"
		resp["error_msg"] = truncateProbeErr(outcome.Reason)
	case sdk.OutcomeAccountUnavailable:
		resp["success"] = false
		resp["error_kind"] = "account_unavailable"
		resp["error_msg"] = truncateProbeErr(outcome.Reason)
	case sdk.OutcomeUpstreamTransient, sdk.OutcomeFamilyTransient, sdk.OutcomeStreamAborted:
		resp["success"] = false
		resp["error_kind"] = "upstream_5xx"
		resp["error_msg"] = truncateProbeErr(outcome.Reason)
	case sdk.OutcomeClientError:
		resp["success"] = false
		resp["error_kind"] = "client_error"
		resp["error_msg"] = truncateProbeErr(outcome.Reason)
	default:
		resp["success"] = false
		resp["error_kind"] = "unknown"
		resp["error_msg"] = truncateProbeErr(outcome.Reason)
	}
	return resp, nil
}

// listGroups 列出所有分组。
func (h *HostService) listGroups(ctx context.Context) (map[string]interface{}, error) {
	slog.Debug("host_service_list_groups", "module", "host")
	groups, err := h.db.Group.Query().All(ctx)
	if err != nil {
		if cerr := hostContextError(err); cerr != nil {
			return nil, cerr
		}
		return nil, status.Error(codes.Internal, err.Error())
	}
	items := make([]map[string]interface{}, 0, len(groups))
	for _, g := range groups {
		items = append(items, map[string]interface{}{
			"id":              int64(g.ID),
			"name":            g.Name,
			"is_exclusive":    g.IsExclusive,
			"rate_multiplier": g.RateMultiplier,
		})
	}
	return map[string]interface{}{"groups": items}, nil
}

// reportAccountResult 把账号调用结果反馈给 scheduler。
// 内部 worker，由 pluginHostHandle.ReportAccountResult 委托。
//
// success=true 直接走 Apply(OutcomeSuccess)；success=false 按"上游抖动"上报，
// 由状态机做临时退避降级，避免探测插件单次失败就把账号标死。
func (h *HostService) reportAccountResult(ctx context.Context, req hostReportAccountResultRequest) (map[string]interface{}, error) {
	if req.AccountID <= 0 {
		return nil, status.Error(codes.InvalidArgument, "account_id 必须 > 0")
	}
	kind := sdk.OutcomeUpstreamTransient
	if req.Success {
		kind = sdk.OutcomeSuccess
	}
	h.scheduler.Apply(ctx, int(req.AccountID), scheduler.Judgment{
		Kind:   kind,
		Reason: req.ErrorMsg,
	})
	return map[string]interface{}{"ok": true}, nil
}

// maxHostForwardAttempts 最大 failover 次数，与 Forwarder 保持一致。
const (
	maxHostForwardAttempts    = 3
	defaultHostForwardTimeout = 120 * time.Second
	imageHostForwardTimeout   = 300 * time.Second
)

func hostForwardTimeout(routes []routing.Candidate) time.Duration {
	if len(routes) > 0 && hasImageTimeoutProfile(routes[0].DispatchPlans) {
		return imageHostForwardTimeout
	}
	return defaultHostForwardTimeout
}

func (h *HostService) hostForwardSellRate(_ context.Context, req hostForwardRequest) (float64, error) {
	if req.APIKeyID <= 0 {
		return 1, nil
	}
	ak := routegraph.APIKey(int(req.APIKeyID))
	if ak == nil || ak.UserID != int(req.UserID) {
		return 0, fmt.Errorf("api key not found")
	}
	if reason := ak.InactiveReason(time.Now()); reason != routegraph.APIKeyInactiveNone {
		return 0, errors.New(apiKeyInactiveMessage(reason))
	}
	return ak.SellRate, nil
}

// listPlatforms 列出已加载的网关平台。
func (h *HostService) listPlatforms(_ context.Context) (map[string]interface{}, error) {
	metas := h.manager.GetAllPluginMeta()
	seen := make(map[string]struct{}, len(metas))
	platforms := make([]map[string]interface{}, 0, len(metas))
	for _, m := range metas {
		if m.Type != "gateway" || m.Platform == "" {
			continue
		}
		if _, ok := seen[m.Platform]; ok {
			continue
		}
		seen[m.Platform] = struct{}{}
		platforms = append(platforms, map[string]interface{}{
			"name":         m.Platform,
			"display_name": m.DisplayName,
		})
	}
	return map[string]interface{}{"platforms": platforms}, nil
}

// Only expose public aliases from live, authorized group bindings. Neither
// plugin discovery nor account diagnostics are a user-facing model catalog.
func (h *HostService) listModels(_ context.Context, req hostListModelsRequest) (map[string]interface{}, error) {
	if req.UserID <= 0 || req.GroupID < 0 {
		return nil, status.Error(codes.InvalidArgument, "invalid catalog principal")
	}
	if !routegraph.User(int(req.UserID)).Active() {
		return nil, status.Error(codes.PermissionDenied, "inactive catalog principal")
	}
	if h.manager == nil {
		return nil, status.Error(codes.Unavailable, "catalog unavailable")
	}
	models, err := h.manager.routingRuntime.RequestModels(func(id int64) bool {
		if req.GroupID != 0 && req.GroupID != id {
			return false
		}
		group := routegraph.Group(int(id))
		if group == nil {
			return false
		}
		_, allowed := group.AllowedUsers[int(req.UserID)]
		return !group.IsExclusive || allowed
	}, req.Platform, req.Operation)
	if err != nil {
		return nil, status.Error(codes.Unavailable, "catalog unavailable")
	}
	items := make([]map[string]interface{}, 0, len(models))
	for _, name := range models {
		item := map[string]interface{}{"id": name, "name": name}
		if req.Operation != "" {
			item["capabilities"] = []string{req.Operation}
		}
		items = append(items, item)
	}
	return map[string]interface{}{"models": items}, nil
}

// getUserInfo 获取用户基本信息。
func (h *HostService) getUserInfo(ctx context.Context, req hostGetUserInfoRequest) (map[string]interface{}, error) {
	if req.UserID <= 0 {
		return nil, status.Error(codes.InvalidArgument, "user_id 必须 > 0")
	}
	u, err := h.db.User.Get(ctx, int(req.UserID))
	if err != nil {
		if ent.IsNotFound(err) {
			return nil, status.Error(codes.NotFound, "用户不存在")
		}
		return nil, status.Error(codes.Internal, err.Error())
	}
	return map[string]interface{}{
		"user_id":  int64(u.ID),
		"username": u.Username,
		"email":    u.Email,
		"role":     string(u.Role),
		"balance":  u.Balance,
		"status":   string(u.Status),
	}, nil
}

func (h *HostService) storeAsset(ctx context.Context, req hostStoreAssetRequest) (map[string]interface{}, error) {
	if req.UserID <= 0 {
		return nil, status.Error(codes.InvalidArgument, "user_id 必须 > 0")
	}
	if len(req.Data) == 0 {
		return nil, status.Error(codes.InvalidArgument, "asset data is required")
	}
	purpose, ok := parseAssetPurpose(req.Purpose)
	if !ok {
		return nil, status.Errorf(codes.InvalidArgument, "invalid purpose %q (allowed: chat/upload/generated/task-input/temp)", req.Purpose)
	}
	storage, err := NewAssetStorage(ctx, h.db)
	if err != nil {
		return nil, status.Error(codes.Internal, err.Error())
	}
	asset, err := storage.Store(ctx, req.UserID, purpose, req.ContentType, req.FileExtension, req.Data)
	if err != nil {
		return nil, status.Error(codes.Internal, err.Error())
	}
	return map[string]interface{}{
		"asset_id":     asset.ID,
		"object_key":   asset.ObjectKey,
		"public_url":   asset.PublicURL,
		"size_bytes":   asset.SizeBytes,
		"content_type": asset.ContentType,
	}, nil
}

func (h *HostService) storeAssetFromURL(ctx context.Context, req hostStoreAssetFromURLRequest) (map[string]interface{}, error) {
	if req.UserID <= 0 {
		return nil, status.Error(codes.InvalidArgument, "user_id 必须 > 0")
	}
	if req.SourceURL == "" {
		return nil, status.Error(codes.InvalidArgument, "source_url is required")
	}
	purpose, ok := parseAssetPurpose(req.Purpose)
	if !ok {
		return nil, status.Errorf(codes.InvalidArgument, "invalid purpose %q (allowed: chat/upload/generated/task-input/temp)", req.Purpose)
	}
	storage, err := NewAssetStorage(ctx, h.db)
	if err != nil {
		return nil, status.Error(codes.Internal, err.Error())
	}
	asset, err := storage.StoreFromURL(ctx, req.UserID, purpose, req.SourceURL)
	if err != nil {
		return nil, status.Error(codes.Internal, err.Error())
	}
	return map[string]interface{}{
		"asset_id":     asset.ID,
		"object_key":   asset.ObjectKey,
		"public_url":   asset.PublicURL,
		"size_bytes":   asset.SizeBytes,
		"content_type": asset.ContentType,
	}, nil
}

func (h *HostService) getAssetURL(ctx context.Context, req hostGetAssetURLRequest) (map[string]interface{}, error) {
	storage, err := NewAssetStorage(ctx, h.db)
	if err != nil {
		return nil, status.Error(codes.Internal, err.Error())
	}
	publicURL, err := storage.PublicURL(ctx, req.ObjectKey)
	if err != nil {
		return nil, status.Error(codes.Internal, err.Error())
	}
	return map[string]interface{}{"public_url": publicURL}, nil
}

func (h *HostService) getAssetBytes(ctx context.Context, req hostGetAssetBytesRequest) (map[string]interface{}, error) {
	storage, err := NewAssetStorage(ctx, h.db)
	if err != nil {
		return nil, status.Error(codes.Internal, err.Error())
	}
	data, contentType, err := storage.GetBytes(ctx, req.ObjectKey)
	if err != nil {
		return nil, status.Error(codes.Internal, err.Error())
	}
	return map[string]interface{}{"data": data, "content_type": contentType}, nil
}

func (h *HostService) deleteAsset(ctx context.Context, req hostDeleteAssetRequest) (map[string]interface{}, error) {
	if req.ObjectKey == "" {
		return nil, status.Error(codes.InvalidArgument, "object_key 不能为空")
	}
	storage, err := NewAssetStorage(ctx, h.db)
	if err != nil {
		return nil, status.Error(codes.Internal, err.Error())
	}
	if err := storage.Delete(ctx, req.ObjectKey); err != nil {
		return nil, status.Error(codes.Internal, err.Error())
	}
	return map[string]interface{}{"deleted": true}, nil
}

// protoHeadersToHTTPHost / httpHeadersToProtoHost 是 host_service.go 内部的 header 转换。
// 与 grpc/gateway_server.go 的同名函数等价，但跨包引用会引入循环依赖。
func (h *HostService) hostForwardRoutes(ctx context.Context, req hostForwardRequest) ([]routing.Candidate, string, error) {
	if req.GroupID > 0 {
		u := routegraph.User(int(req.UserID))
		if u == nil {
			return nil, "", status.Error(codes.NotFound, "用户不存在")
		}
		if !u.Active() {
			return nil, "", status.Error(codes.PermissionDenied, "用户已禁用")
		}
		g := routegraph.Group(int(req.GroupID))
		if g == nil {
			return nil, "", status.Error(codes.NotFound, "分组不存在")
		}
		if g.IsExclusive {
			if _, ok := g.AllowedUsers[int(req.UserID)]; !ok {
				return nil, "", status.Error(codes.PermissionDenied, "用户无权访问该专属分组")
			}
		}
		clientModel := req.Model
		if clientModel == "" {
			return nil, "", status.Error(codes.InvalidArgument, "model required")
		}
		platform := h.hostPlatform(g, protoHeadersToHTTPHost(req.Headers).Get("X-Airgate-Platform"), req.Path, clientModel)
		if platform == "" {
			return nil, "", status.Error(codes.InvalidArgument, "请指定转发平台")
		}
		plans := dispatchresolver.ResolveDispatchPlans(
			platform,
			nil,
			hostForwardMethod(req),
			req.Path,
			clientModel,
		)
		plans = routing.FilterDispatchPlansByAccounts(g, platform, plans)
		if len(plans) == 0 {
			slog.Warn("host_forward_group_model_policy_unmatched",
				sdk.LogFieldGroupID, req.GroupID,
				sdk.LogFieldModel, req.Model,
				sdk.LogFieldPath, req.Path,
			)
			return nil, "", hostForwardGenericError()
		}
		entGroup := &ent.Group{ID: g.ID, OperationPolicies: g.OperationPolicies}
		if !routing.GroupMatchesRequirements(entGroup, routing.RequirementsFromDispatchPlans(plans)).OK {
			slog.Warn("host_forward_group_requirement_unmet",
				sdk.LogFieldGroupID, req.GroupID,
				sdk.LogFieldModel, req.Model,
				sdk.LogFieldPath, req.Path,
			)
			return nil, "", hostForwardGenericError()
		}
		return []routing.Candidate{{
			GroupID:                g.ID,
			Platform:               platform,
			EffectiveRate:          billing.ResolveBillingRateForGroup(u.GroupRates, g.ID, g.RateMultiplier),
			GroupRateMultiplier:    g.RateMultiplier,
			GroupServiceTier:       g.ServiceTier,
			GroupOperationPolicies: cloneOperationPolicies(g.OperationPolicies),
			GroupPluginSettings:    clonePluginSettings(g.PluginSettings),
			DispatchPlans:          cloneDispatchPlansHost(plans),
			Priority:               g.Priority,
		}}, u.Email, nil
	}

	platform := protoHeadersToHTTPHost(req.Headers).Get("X-Airgate-Platform")
	if platform == "" {
		return nil, "", status.Error(codes.InvalidArgument, "platform 不能为空")
	}
	clientModel := req.Model
	if clientModel == "" {
		return nil, "", status.Error(codes.InvalidArgument, "model required")
	}
	u := routegraph.User(int(req.UserID))
	if u == nil {
		return nil, "", status.Error(codes.NotFound, "用户不存在")
	}
	if !u.Active() {
		return nil, "", status.Error(codes.PermissionDenied, "用户已禁用")
	}
	routes, err := routing.ListEligibleGroups(ctx, h.db, int(req.UserID), platform, u.GroupRates, routing.RequestInput{
		Method:      hostForwardMethod(req),
		Path:        req.Path,
		ClientModel: clientModel,
	})
	if err != nil {
		if cerr := hostContextError(err); cerr != nil {
			return nil, "", cerr
		}
		slog.Error("host_forward_routes_lookup_failed",
			sdk.LogFieldPlatform, platform,
			sdk.LogFieldUserID, req.UserID,
			sdk.LogFieldError, err,
		)
		return nil, "", hostForwardGenericError()
	}
	if len(routes) == 0 {
		slog.Warn("host_forward_no_eligible_route",
			sdk.LogFieldPlatform, platform,
			sdk.LogFieldUserID, req.UserID,
		)
		return nil, "", hostForwardGenericError()
	}
	return routes, u.Email, nil
}

func hostForwardReasoningEffort(req hostForwardRequest) string {
	return parseBody(hostForwardBody(req.Body), protoHeadersToHTTPHost(req.Headers).Get("Content-Type")).ReasoningEffort
}

func (h *HostService) pickHostAccount(ctx context.Context, plans []sdk.DispatchPlan, platform string, groupID int, sessionID string, excludeIDs ...int) (*ent.Account, sdk.DispatchPlan, error) {
	chain := newDispatchChain(plans)
	acc, candidate, err := h.pickHostAccountFrom(ctx, &chain, platform, groupID, sessionID, excludeIDs...)
	return acc, candidate.Plan, err
}

func (h *HostService) pickHostAccountFrom(ctx context.Context, chain *dispatchChain, platform string, groupID int, sessionID string, excludeIDs ...int) (*ent.Account, dispatchCandidate, error) {
	plans := chain.Plans()
	if len(plans) == 0 {
		return nil, dispatchCandidate{}, scheduler.ErrNoAvailableAccount
	}
	var lastErr error
	for idx := chain.StartIndex(); idx < len(plans); idx++ {
		candidate := chain.Candidate(idx)
		if candidate.SchedulingModel == "" {
			continue
		}
		acc, err := h.scheduler.SelectAccount(ctx, platform, candidate.SchedulingModel, 0, groupID, sessionID, excludeIDs...)
		if err == nil {
			return acc, chain.Select(idx), nil
		}
		lastErr = err
		if !errors.Is(err, scheduler.ErrNoAvailableAccount) {
			return nil, dispatchCandidate{}, err
		}
	}
	if lastErr != nil {
		return nil, dispatchCandidate{}, lastErr
	}
	return nil, dispatchCandidate{}, scheduler.ErrNoAvailableAccount
}

func hostForwardHeaders(req hostForwardRequest, route routing.Candidate) http.Header {
	headers := protoHeadersToHTTPHost(req.Headers)
	stripClientControlledAirgateHeaders(headers)
	headers.Set("X-Forwarded-Path", req.Path)
	headers.Set("X-Forwarded-Method", hostForwardMethod(req))
	headers.Set("X-Airgate-Internal", "host-forward")
	if req.TaskID > 0 {
		headers.Set("X-Airgate-Task-ID", strconv.FormatInt(req.TaskID, 10))
	}
	if upstreamTaskID := strings.TrimSpace(req.UpstreamTaskID); upstreamTaskID != "" {
		headers.Set("X-Airgate-Upstream-Task-ID", upstreamTaskID)
	}
	if req.UserID > 0 {
		headers.Set("X-Airgate-User-ID", strconv.FormatInt(req.UserID, 10))
	}
	if route.GroupID > 0 {
		headers.Set("X-Airgate-Group-ID", strconv.Itoa(route.GroupID))
	}
	if headers.Get("Content-Type") == "" {
		headers.Set("Content-Type", "application/json")
	}
	if route.GroupServiceTier != "" {
		headers.Set("X-Airgate-Service-Tier", route.GroupServiceTier)
	}
	for operation, enabled := range route.GroupOperationPolicies {
		headers.Set("X-Airgate-Operation-"+canonicalHeaderToken(operation), strconv.FormatBool(enabled))
	}
	setPluginHeaders(headers, route.GroupPluginSettings)
	return headers
}

func hostForwardMethod(req hostForwardRequest) string {
	if strings.TrimSpace(req.Method) == "" {
		return http.MethodPost
	}
	return req.Method
}

func hostForwardMethodFromString(method string) string {
	if strings.TrimSpace(method) == "" {
		return http.MethodPost
	}
	return method
}

func hasImageTimeoutProfile(plans []sdk.DispatchPlan) bool {
	for _, plan := range plans {
		if strings.EqualFold(strings.TrimSpace(plan.TimeoutProfile), "image") {
			return true
		}
	}
	return false
}

func dispatchSchedulingModels(plans []sdk.DispatchPlan, fallback string) []string {
	if len(plans) == 0 {
		if fallback == "" {
			return nil
		}
		return []string{fallback}
	}
	out := make([]string, 0, len(plans))
	seen := make(map[string]struct{}, len(plans))
	for _, plan := range plans {
		model := strings.TrimSpace(plan.SchedulingModel)
		if model == "" {
			continue
		}
		key := strings.ToLower(model)
		if _, ok := seen[key]; ok {
			continue
		}
		seen[key] = struct{}{}
		out = append(out, model)
	}
	if len(out) == 0 && fallback != "" {
		return []string{fallback}
	}
	return out
}

func (h *HostService) acquireHostForwardAccountCapacity(ctx context.Context, acc *ent.Account) (func(), bool) {
	if h == nil || h.concurrency == nil || acc == nil {
		return func() {}, true
	}
	requestID := "host-forward-" + uuid.NewString()
	maxConc := hostForwardMaxConcurrency(acc)
	slotTTL := time.Duration(scheduler.ExtraInt(acc.Extra, "slot_ttl_seconds")) * time.Second
	if err := h.concurrency.AcquireSlot(ctx, acc.ID, requestID, maxConc, slotTTL); err != nil {
		return nil, false
	}
	releaseCtx := context.Background()
	return func() {
		h.concurrency.ReleaseSlot(releaseCtx, acc.ID, requestID)
	}, true
}

func hostForwardMaxConcurrency(acc *ent.Account) int {
	if acc == nil || acc.MaxConcurrency <= 0 {
		return scheduler.DefaultAccountMaxConcurrency
	}
	return acc.MaxConcurrency
}

func hostSDKAccount(acc *ent.Account) *sdk.Account {
	return &sdk.Account{
		ID:          int64(acc.ID),
		Name:        acc.Name,
		Platform:    acc.Platform,
		Type:        acc.Type,
		Credentials: cloneStringMap(acc.Credentials),
		ProxyURL:    proxyURLFromAccount(acc),
	}
}

func (h *HostService) applyHostOutcome(ctx context.Context, accountID int, accFull *ent.Account, model string, outcome sdk.ForwardOutcome, duration time.Duration) {
	reason := outcome.Reason
	if outcome.Kind.IsAccountFault() && model != "" {
		reason = "[" + model + "] " + reason
	}
	h.scheduler.Apply(ctx, accountID, scheduler.Judgment{
		Kind:           outcome.Kind,
		RetryAfter:     outcome.RetryAfter,
		Reason:         reason,
		Duration:       duration,
		IsPool:         accFull.UpstreamIsPool,
		UpstreamStatus: outcome.Upstream.StatusCode,
		Family:         scheduler.ModelFamily(accFull.Platform, model),
	})
}

func (h *HostService) checkHostForwardBalance(ctx context.Context, userID int64) error {
	_, err := forwardUsageUser(int(userID))
	return err
}
func (h *HostService) checkHostForwardAPIKey(req hostForwardRequest) error {
	if req.APIKeyID <= 0 {
		return nil
	}
	ak := routegraph.APIKey(int(req.APIKeyID))
	if ak == nil || ak.UserID != int(req.UserID) {
		return status.Error(codes.PermissionDenied, "api key not found")
	}
	if reason := ak.InactiveReason(time.Now()); reason != routegraph.APIKeyInactiveNone {
		return hostForwardAPIKeyInactiveError(reason)
	}
	return nil
}

func hostForwardAPIKeyInactiveError(reason routegraph.APIKeyInactiveReason) error {
	if reason == routegraph.APIKeyInactiveExhausted {
		return status.Error(codes.ResourceExhausted, apiKeyInactiveMessage(reason))
	}
	return status.Error(codes.PermissionDenied, apiKeyInactiveMessage(reason))
}

func apiKeyInactiveMessage(reason routegraph.APIKeyInactiveReason) string {
	switch reason {
	case routegraph.APIKeyInactiveDisabled:
		return "api key disabled"
	case routegraph.APIKeyInactiveExpired:
		return "api key expired"
	case routegraph.APIKeyInactiveExhausted:
		return "api key quota exhausted"
	default:
		return "api key not found"
	}
}

func hostForwardGenericError() error {
	return status.Error(codes.Unavailable, "请求暂时无法完成，请稍后重试")
}

func hostContextError(err error) error {
	switch {
	case errors.Is(err, context.Canceled):
		return status.Error(codes.Canceled, err.Error())
	case errors.Is(err, context.DeadlineExceeded):
		return status.Error(codes.DeadlineExceeded, err.Error())
	default:
		return nil
	}
}

func hostForwardClientError(outcome sdk.ForwardOutcome) error {
	return status.Error(codes.InvalidArgument, sanitizedClientErrorMessage(outcome))
}

func hostForwardPayload(outcome sdk.ForwardOutcome) map[string]interface{} {
	return map[string]interface{}{
		"status_code": outcome.Upstream.StatusCode,
		"headers":     httpHeadersToProtoHost(outcome.Upstream.Headers),
		"body":        string(outcome.Upstream.Body),
	}
}

func hostForwardInsufficientQuotaError() error {
	return status.Error(codes.ResourceExhausted, "余额不足")
}

func protoHeadersToHTTPHost(ph map[string]interface{}) http.Header {
	h := make(http.Header, len(ph))
	for k, v := range ph {
		switch values := v.(type) {
		case []string:
			h[k] = append([]string(nil), values...)
		case []interface{}:
			for _, item := range values {
				h.Add(k, fmt.Sprint(item))
			}
		case map[string]interface{}:
			if raw, ok := values["values"]; ok {
				switch vv := raw.(type) {
				case []interface{}:
					for _, item := range vv {
						h.Add(k, fmt.Sprint(item))
					}
				case []string:
					h[k] = append([]string(nil), vv...)
				case string:
					h.Set(k, vv)
				}
			}
		case string:
			h.Set(k, values)
		default:
			if v != nil {
				h.Set(k, fmt.Sprint(v))
			}
		}
	}
	return h
}

func httpHeadersToProtoHost(h http.Header) map[string]interface{} {
	ph := make(map[string]interface{}, len(h))
	for k, v := range h {
		ph[k] = append([]string(nil), v...)
	}
	return ph
}

func hostForwardBody(raw interface{}) []byte {
	switch v := raw.(type) {
	case nil:
		return nil
	case []byte:
		return v
	case string:
		return []byte(v)
	case json.RawMessage:
		return []byte(v)
	default:
		body, _ := json.Marshal(v)
		return body
	}
}

func mustHostPayload(payload map[string]interface{}) []byte {
	data, err := json.Marshal(payload)
	if err != nil {
		return []byte(`{"error":"payload encode failed"}`)
	}
	return data
}

// errProbeResp 构造一个失败的 probe response（不通过 gRPC error 返回，
// 让插件能拿到 latency_ms 和 error_kind 写入自己的 health 表）。
func errProbeResp(kind, msg string, start time.Time) map[string]interface{} {
	return map[string]interface{}{
		"success":    false,
		"error_kind": kind,
		"error_msg":  truncateProbeErr(msg),
		"latency_ms": time.Since(start).Milliseconds(),
	}
}

// pickProbeModel 从模型列表中选一个非图片模型用于探测。
// 图片模型探测需要实际生图（成本高），跳过；如果全是图片模型则返回空。
func pickProbeModel(models []sdk.ModelInfo) string {
	for _, m := range models {
		if !m.HasCapability(sdk.ModelCapImageGeneration) {
			return m.ID
		}
	}
	return ""
}

// truncateProbeErr 限制 error_msg 长度，避免巨型上游错误体污染探测表。
func truncateProbeErr(s string) string {
	const max = 512
	if len(s) <= max {
		return s
	}
	return s[:max] + "..."
}

// cloneStringMap / proxyURLFromAccount 是 plugin 包内部独立的小 helper。
// 与 internal/app/account/service.go 里的同名 helper 重复，但跨包引用 service 层
// 会引入循环依赖（service 层依赖 plugin 包），所以这里复制一份。

func cloneStringMap(input map[string]string) map[string]string {
	if input == nil {
		return nil
	}
	cloned := make(map[string]string, len(input))
	for k, v := range input {
		cloned[k] = v
	}
	return cloned
}

func clonePluginSettings(input map[string]map[string]string) map[string]map[string]string {
	if len(input) == 0 {
		return nil
	}
	cloned := make(map[string]map[string]string, len(input))
	for plugin, settings := range input {
		if len(settings) == 0 {
			continue
		}
		cloned[plugin] = cloneStringMap(settings)
	}
	return cloned
}

func cloneOperationPolicies(input map[string]bool) map[string]bool {
	if input == nil {
		return nil
	}
	cloned := make(map[string]bool, len(input))
	for key, value := range input {
		cloned[key] = value
	}
	return cloned
}

func cloneDispatchPlansHost(input []sdk.DispatchPlan) []sdk.DispatchPlan {
	if len(input) == 0 {
		return nil
	}
	return append([]sdk.DispatchPlan(nil), input...)
}

// proxyURLFromAccount 从 ent.Account 的 proxy edge 拼装 proxy URL。
// 与 account.buildProxyURL 等价，但接收 ent.Proxy 而非 service.Proxy。
func proxyURLFromAccount(a *ent.Account) string {
	return buildProxyURLFromEnt(a)
}
