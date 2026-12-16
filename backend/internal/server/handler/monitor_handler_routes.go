package handler

import (
	"encoding/hex"
	"log/slog"
	"net/http"
	"strings"

	"github.com/gin-gonic/gin"

	"github.com/DevilGenius/airgate-core/internal/httpjson"

	appmonitor "github.com/DevilGenius/airgate-core/internal/app/monitor"
	"github.com/DevilGenius/airgate-core/internal/runtimefeatures"
	"github.com/DevilGenius/airgate-core/internal/server/dto"
	"github.com/DevilGenius/airgate-core/internal/server/response"
)

// GetMonitorRuntimeFeatures returns the database-backed runtime feature state.
func (h *MonitorHandler) GetMonitorRuntimeFeatures(c *gin.Context) {
	runtime := h.runtimeFeatureController()
	if runtime == nil {
		response.Error(c, http.StatusServiceUnavailable, http.StatusServiceUnavailable, "运行时功能设置不可用")
		return
	}
	response.Success(c, toMonitorRuntimeFeatureStateResp(runtime.State()))
}

// UpdateMonitorRuntimeFeatures applies and persists runtime feature changes.
func (h *MonitorHandler) UpdateMonitorRuntimeFeatures(c *gin.Context) {
	var input dto.MonitorRuntimeFeatureUpdateReq
	if err := c.ShouldBindWith(&input, httpjson.Binding{}); err != nil {
		response.BindError(c, err)
		return
	}
	if input.RequestTraceEnabled == nil && input.TextHashEnabled == nil && input.ImageHashEnabled == nil {
		response.BadRequest(c, "至少需要指定一个运行时功能开关")
		return
	}
	runtime := h.runtimeFeatureController()
	if runtime == nil {
		response.Error(c, http.StatusServiceUnavailable, http.StatusServiceUnavailable, "运行时功能设置不可用")
		return
	}
	state, err := runtime.Update(c.Request.Context(), runtimefeatures.Patch{
		RequestTraceEnabled: input.RequestTraceEnabled,
		TextHashEnabled:     input.TextHashEnabled,
		ImageHashEnabled:    input.ImageHashEnabled,
	})
	if err != nil {
		slog.Error("更新运行时功能设置失败", "error", err)
		response.Error(c, http.StatusInternalServerError, http.StatusInternalServerError, "更新运行时功能设置失败")
		return
	}
	response.Success(c, toMonitorRuntimeFeatureStateResp(state))
}

func toMonitorRuntimeFeatureStateResp(state runtimefeatures.State) dto.MonitorRuntimeFeatureStateResp {
	return dto.MonitorRuntimeFeatureStateResp{
		RequestTraceEnabled: state.RequestTraceEnabled,
		TextHashEnabled:     state.TextHashEnabled,
		ImageHashEnabled:    state.ImageHashEnabled,
	}
}

// GetMonitorRequestTrace returns one verified raw final-error trace by hash.
func (h *MonitorHandler) GetMonitorRequestTrace(c *gin.Context) {
	hash := strings.ToLower(strings.TrimSpace(c.Param("hash")))
	decoded, err := hex.DecodeString(hash)
	if err != nil || len(decoded) != 16 {
		response.BadRequest(c, "无效的请求追踪 hash")
		return
	}
	item, err := h.service.GetRequestTrace(c.Request.Context(), hash)
	if err != nil {
		httpCode, message := handleMonitorError("查询请求追踪失败", "查询失败", err)
		response.Error(c, httpCode, httpCode, message)
		return
	}
	response.Success(c, toMonitorRequestTraceResp(item))
}

// MonitorSummary returns active monitor event aggregates.
func (h *MonitorHandler) MonitorSummary(c *gin.Context) {
	result, err := h.service.Summary(c.Request.Context())
	if err != nil {
		httpCode, message := handleMonitorError("查询监控概览失败", "查询失败", err)
		response.Error(c, httpCode, httpCode, message)
		return
	}
	response.Success(c, toMonitorSummaryResp(result))
}

// MonitorRequestSummary returns request monitor event aggregates.
func (h *MonitorHandler) MonitorRequestSummary(c *gin.Context) {
	result, err := h.service.RequestSummary(c.Request.Context())
	if err != nil {
		httpCode, message := handleMonitorError("查询请求监控概览失败", "查询失败", err)
		response.Error(c, httpCode, httpCode, message)
		return
	}
	response.Success(c, result)
}

// MonitorRuntime returns the latest runtime observability snapshot.
func (h *MonitorHandler) MonitorRuntime(c *gin.Context) {
	if h.runtimeSampler == nil {
		response.Success(c, appmonitor.RuntimeSnapshot{WindowSeconds: 300})
		return
	}
	response.Success(c, h.runtimeSampler.Snapshot())
}

// ListMonitorEvents returns cursor-paged monitor events.
func (h *MonitorHandler) ListMonitorEvents(c *gin.Context) {
	var query dto.MonitorListQuery
	if err := c.ShouldBindQuery(&query); err != nil {
		response.BindError(c, err)
		return
	}

	filter, ok := monitorListFilterFromQuery(c, query)
	if !ok {
		return
	}

	result, err := h.service.List(c.Request.Context(), filter)
	if err != nil {
		httpCode, message := handleMonitorError("查询监控事件列表失败", "查询失败", err)
		response.Error(c, httpCode, httpCode, message)
		return
	}
	response.Success(c, toMonitorListResp(result))
}

// ListMonitorRequestEvents returns cursor-paged request monitor events.
func (h *MonitorHandler) ListMonitorRequestEvents(c *gin.Context) {
	var query dto.MonitorRequestListQuery
	if err := c.ShouldBindQuery(&query); err != nil {
		response.BindError(c, err)
		return
	}

	filter, ok := monitorRequestListFilterFromQuery(c, query)
	if !ok {
		return
	}

	result, err := h.service.ListRequests(c.Request.Context(), filter)
	if err != nil {
		httpCode, message := handleMonitorError("查询请求监控事件列表失败", "查询失败", err)
		response.Error(c, httpCode, httpCode, message)
		return
	}
	response.Success(c, toMonitorRequestListResp(result))
}

// ClearMonitorEvents deletes system monitor events created before the cutoff.
// Without before all monitor events are cleared.
func (h *MonitorHandler) ClearMonitorEvents(c *gin.Context) {
	before, err := parseMonitorTime(c.Query("before"), false)
	if err != nil {
		response.BadRequest(c, "before 时间格式错误，请使用 RFC3339 或 YYYY-MM-DD")
		return
	}

	deleted, err := h.service.ClearEvents(c.Request.Context(), before)
	if err != nil {
		httpCode, message := handleMonitorError("清理监控事件失败", "清理失败", err)
		response.Error(c, httpCode, httpCode, message)
		return
	}
	response.Success(c, dto.MonitorRequestClearResp{Deleted: deleted})
}

// ClearMonitorRequestEvents deletes events created before the cutoff and trace
// payloads last seen before it. Without before both are cleared completely.
// The returned deleted count includes events only; the two deletions are not atomic.
func (h *MonitorHandler) ClearMonitorRequestEvents(c *gin.Context) {
	before, err := parseMonitorTime(c.Query("before"), false)
	if err != nil {
		response.BadRequest(c, "before 时间格式错误，请使用 RFC3339 或 YYYY-MM-DD")
		return
	}

	deleted, err := h.service.ClearRequestEvents(c.Request.Context(), before)
	if err != nil {
		httpCode, message := handleMonitorError("清理请求监控事件失败", "清理失败", err)
		response.Error(c, httpCode, httpCode, message)
		return
	}
	response.Success(c, dto.MonitorRequestClearResp{Deleted: deleted})
}

// ClearMonitorRequestTraces deletes all persisted raw request trace payloads.
func (h *MonitorHandler) ClearMonitorRequestTraces(c *gin.Context) {
	deleted, err := h.service.ClearRequestTraces(c.Request.Context())
	if err != nil {
		httpCode, message := handleMonitorError("清理请求追踪失败", "清理失败", err)
		response.Error(c, httpCode, httpCode, message)
		return
	}
	response.Success(c, dto.MonitorRequestClearResp{Deleted: deleted})
}

// GetMonitorEvent returns one monitor event.
func (h *MonitorHandler) GetMonitorEvent(c *gin.Context) {
	id, err := parseMonitorID(c.Param("id"))
	if err != nil || id <= 0 {
		response.BadRequest(c, "无效的监控事件 ID")
		return
	}

	item, err := h.service.Get(c.Request.Context(), id)
	if err != nil {
		httpCode, message := handleMonitorError("查询监控事件失败", "查询失败", err)
		response.Error(c, httpCode, httpCode, message)
		return
	}
	response.Success(c, toMonitorEventResp(item))
}

// ResolveMonitorEvent marks one monitor event resolved.
func (h *MonitorHandler) ResolveMonitorEvent(c *gin.Context) {
	id, err := parseMonitorID(c.Param("id"))
	if err != nil || id <= 0 {
		response.BadRequest(c, "无效的监控事件 ID")
		return
	}

	if err := h.service.Resolve(c.Request.Context(), id); err != nil {
		httpCode, message := handleMonitorError("标记监控事件已恢复失败", "操作失败", err)
		response.Error(c, httpCode, httpCode, message)
		return
	}
	response.Success(c, nil)
}

func monitorListFilterFromQuery(c *gin.Context, query dto.MonitorListQuery) (appmonitor.ListFilter, bool) {
	from, err := parseMonitorTime(query.From, false)
	if err != nil {
		response.BadRequest(c, "from 时间格式错误，请使用 RFC3339 或 YYYY-MM-DD")
		return appmonitor.ListFilter{}, false
	}
	to, err := parseMonitorTime(query.To, true)
	if err != nil {
		response.BadRequest(c, "to 时间格式错误，请使用 RFC3339 或 YYYY-MM-DD")
		return appmonitor.ListFilter{}, false
	}

	var cursor *appmonitor.ListCursor
	cursorRaw := query.CursorUpdatedAt
	if cursorRaw == "" {
		cursorRaw = query.Cursor
	}
	if cursorRaw != "" || query.CursorID > 0 {
		cursorTime, err := parseMonitorTime(cursorRaw, false)
		if err != nil || cursorTime == nil || query.CursorID <= 0 {
			response.BadRequest(c, "cursor 参数无效")
			return appmonitor.ListFilter{}, false
		}
		cursor = &appmonitor.ListCursor{
			UpdatedAt: *cursorTime,
			ID:        query.CursorID,
		}
	}

	return appmonitor.ListFilter{
		Search:      strings.TrimSpace(query.Search),
		Status:      query.Status,
		Severity:    query.Severity,
		Type:        query.Type,
		Source:      query.Source,
		SubjectType: query.SubjectType,
		AccountID:   query.AccountID,
		Platform:    query.Platform,
		PluginID:    query.PluginID,
		TaskType:    query.TaskType,
		ErrorCode:   query.ErrorCode,
		From:        from,
		To:          to,
		Limit:       query.Limit,
		Cursor:      cursor,
	}, true
}

func monitorRequestListFilterFromQuery(c *gin.Context, query dto.MonitorRequestListQuery) (appmonitor.RequestListFilter, bool) {
	from, err := parseMonitorTime(query.From, false)
	if err != nil {
		response.BadRequest(c, "from 时间格式错误，请使用 RFC3339 或 YYYY-MM-DD")
		return appmonitor.RequestListFilter{}, false
	}
	to, err := parseMonitorTime(query.To, true)
	if err != nil {
		response.BadRequest(c, "to 时间格式错误，请使用 RFC3339 或 YYYY-MM-DD")
		return appmonitor.RequestListFilter{}, false
	}

	var cursor *appmonitor.RequestListCursor
	cursorRaw := query.CursorCreatedAt
	if cursorRaw == "" {
		cursorRaw = query.Cursor
	}
	if cursorRaw != "" || query.CursorID > 0 {
		cursorTime, err := parseMonitorTime(cursorRaw, false)
		if err != nil || cursorTime == nil || query.CursorID <= 0 {
			response.BadRequest(c, "cursor 参数无效")
			return appmonitor.RequestListFilter{}, false
		}
		cursor = &appmonitor.RequestListCursor{
			CreatedAt: *cursorTime,
			ID:        query.CursorID,
		}
	}

	return appmonitor.RequestListFilter{
		ID: query.ID, Compact: query.Compact,
		EventKind: query.EventKind, Sort: query.Sort, Search: strings.TrimSpace(query.Search), Execution: query.Execution, Retried: query.Retried,
		RequestID: strings.TrimSpace(query.RequestID), Severity: query.Severity,
		Type:           query.Type,
		Source:         query.Source,
		APIKeyID:       query.APIKeyID,
		UserID:         query.UserID,
		GroupID:        query.GroupID,
		AccountID:      query.AccountID,
		Platform:       query.Platform,
		PluginID:       query.PluginID,
		Method:         query.Method,
		Endpoint:       query.Endpoint,
		Model:          query.Model,
		HTTPStatus:     query.HTTPStatus,
		UpstreamStatus: query.UpstreamStatus,
		ErrorCode:      query.ErrorCode,
		From:           from,
		To:             to,
		Limit:          query.Limit,
		Cursor:         cursor,
	}, true
}
