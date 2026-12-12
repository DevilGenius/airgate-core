package plugin

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"mime"
	"mime/multipart"
	"net"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/gin-gonic/gin"

	"github.com/DevilGenius/airgate-core/ent"
	"github.com/DevilGenius/airgate-core/internal/auth"
	"github.com/DevilGenius/airgate-core/internal/dispatchresolver"
	"github.com/DevilGenius/airgate-core/internal/forwardpath"
	"github.com/DevilGenius/airgate-core/internal/httpguard"
	"github.com/DevilGenius/airgate-core/internal/routegraph"
	"github.com/DevilGenius/airgate-core/internal/routing"
	"github.com/DevilGenius/airgate-core/internal/server/middleware"
	sdk "github.com/DevilGenius/airgate-sdk/sdkgo"
)

const (
	defaultGatewayBodyLimit = 10 << 20
	// Multimodal bodies include base64 images, text and their JSON envelope.
	largeGatewayBodyLimit = 96 << 20
)

// parseRequest 从 HTTP 请求构造 forwardState。认证 / body 读取 / 插件匹配失败时
// 直接写响应并返回 false。
func (f *Forwarder) parseRequest(c *gin.Context) (*forwardState, bool) {
	startedAt := time.Now()

	keyInfo, ok := requireKeyInfo(c)
	if !ok {
		return nil, false
	}
	if f.RequestTraceEnabled() {
		if trace := requestTraceFromGinContext(c); trace != nil {
			trace.bindKeyInfo(keyInfo)
		}
	}

	path := requestPath(c)
	contentType := c.GetHeader("Content-Type")
	bodyLimit := gatewayBodyLimit(path, contentType)
	c.Request.Body = http.MaxBytesReader(c.Writer, c.Request.Body, bodyLimit)
	body, err := io.ReadAll(c.Request.Body)
	if f.RequestTraceEnabled() {
		if trace := requestTraceFromGinContext(c); trace != nil {
			trace.captureRequestBody(body, contentType, c.Request.ContentLength, err)
		}
	}
	if err != nil {
		var timeout net.Error
		if errors.As(err, &timeout) && timeout.Timeout() {
			openAIError(c, http.StatusRequestTimeout, "invalid_request_error", "request_timeout", "读取请求体超时")
			return nil, false
		}
		if errors.Is(err, httpguard.ErrBodyBudget) {
			openAIRateLimitError(c, http.StatusServiceUnavailable, "server_busy", "请求缓冲区繁忙，请稍后重试", time.Second)
			return nil, false
		}
		var maxBytesErr *http.MaxBytesError
		if errors.As(err, &maxBytesErr) {
			slog.Warn("request_body_too_large",
				sdk.LogFieldUserID, keyInfo.UserID,
				sdk.LogFieldAPIKeyID, keyInfo.KeyID,
				sdk.LogFieldPath, path,
				"limit_bytes", bodyLimit,
			)
			message := "请求体过大，请缩小后重试"
			if isImageSubmitAPIPath(path) || isMultipartContentType(contentType) {
				message = imageTooLargeMessage
			}
			openAIError(c, http.StatusRequestEntityTooLarge, "invalid_request_error", "request_too_large", message)
			return nil, false
		}
		slog.Error("request_body_read_failed",
			sdk.LogFieldUserID, keyInfo.UserID,
			sdk.LogFieldAPIKeyID, keyInfo.KeyID,
			sdk.LogFieldError, err,
		)
		openAIError(c, http.StatusBadRequest, "invalid_request_error", "invalid_request", "读取请求体失败")
		return nil, false
	}
	parsed := parseBody(body, c.GetHeader("Content-Type"))
	parsed.PreviousResponseID = firstNonEmpty(parsed.PreviousResponseID, previousResponseIDFromHeaders(c.Request.Header))
	parsed.SessionID = resolveRequestSessionID(c.Request.Header, parsed)
	if f.RequestTraceEnabled() {
		if trace := requestTraceFromGinContext(c); trace != nil {
			trace.captureParsedRequest(parsed)
		}
	}
	if !validateRequestShape(c, keyInfo, path, parsed) {
		return nil, false
	}
	requestedPlatform := requestedPlatform(c)
	inst := f.matchPlugin(c, keyInfo, requestedPlatform, path)
	if inst == nil {
		return nil, false
	}
	requestedPlatform = inst.Platform
	method := requestTransportMethod(c.Request)
	dispatchPlans := dispatchresolver.ResolveDispatchPlans(
		requestedPlatform,
		nil,
		method,
		path,
		parsed.Model,
	)
	requirements := routing.Requirements{}
	if len(dispatchPlans) > 0 {
		firstPlan := dispatchPlans[0]
		requirements = routing.Requirements{
			RequiredOperation: firstPlan.Gate.RequiredOperation,
			Status:            firstPlan.Gate.Status,
			ErrorType:         firstPlan.Gate.ErrorType,
			Code:              firstPlan.Gate.Code,
			Message:           firstPlan.Gate.Message,
		}
	}

	return &forwardState{
		startedAt:                   startedAt,
		requestPath:                 path,
		body:                        body,
		model:                       parsed.Model,
		dispatch:                    newDispatchChain(dispatchPlans),
		requirements:                requirements,
		stream:                      parsed.Stream,
		realtime:                    parsed.Stream,
		sessionID:                   parsed.SessionID,
		previousResponseID:          parsed.PreviousResponseID,
		requireContinuationAffinity: requestRequiresContinuationAffinity(parsed),
		reasoningEffort:             parsed.ReasoningEffort,
		requestedPlatform:           requestedPlatform,
		keyInfo:                     keyInfo,
		plugin:                      inst,
	}, true
}

func gatewayBodyLimit(path, contentType string) int64 {
	if usesLargeGatewayBodyLimit(path) || isMultipartContentType(contentType) {
		return largeGatewayBodyLimit
	}
	return defaultGatewayBodyLimit
}

func isMultipartContentType(contentType string) bool {
	return strings.HasPrefix(strings.ToLower(strings.TrimSpace(contentType)), "multipart/")
}

func usesLargeGatewayBodyLimit(path string) bool {
	if isImageSubmitAPIPath(path) {
		return true
	}
	switch forwardpath.Normalize(path) {
	case "/v1/responses", "/responses",
		"/v1/chat/completions", "/chat/completions",
		"/v1/messages", "/messages",
		"/v1/messages/count_tokens", "/messages/count_tokens":
		return true
	default:
		return false
	}
}

func requireKeyInfo(c *gin.Context) (*auth.APIKeyInfo, bool) {
	raw, exists := c.Get(middleware.CtxKeyKeyInfo)
	if !exists {
		writeUnauthenticated(c)
		return nil, false
	}
	keyInfo, ok := raw.(*auth.APIKeyInfo)
	if !ok || keyInfo == nil {
		writeUnauthenticated(c)
		return nil, false
	}
	return keyInfo, true
}

func writeUnauthenticated(c *gin.Context) {
	c.JSON(http.StatusUnauthorized, gin.H{
		"error": gin.H{
			"message": "未认证",
			"type":    "authentication_error",
			"code":    "missing_api_key",
		},
	})
}

func requestPath(c *gin.Context) string {
	if c == nil {
		return ""
	}
	if p := c.Param("path"); p != "" {
		return p
	}
	if c.Request == nil || c.Request.URL == nil {
		return ""
	}
	return c.Request.URL.Path
}

func requestTransportMethod(req *http.Request) string {
	if req == nil {
		return http.MethodGet
	}
	if isWebSocketUpgrade(req) {
		return "WS"
	}
	if strings.TrimSpace(req.Method) == "" {
		return http.MethodGet
	}
	return req.Method
}

func isWebSocketUpgrade(req *http.Request) bool {
	if req == nil {
		return false
	}
	if !strings.EqualFold(strings.TrimSpace(req.Header.Get("Upgrade")), "websocket") {
		return false
	}
	return strings.Contains(strings.ToLower(req.Header.Get("Connection")), "upgrade")
}

func validateRequestShape(c *gin.Context, keyInfo *auth.APIKeyInfo, path string, parsed parsedRequest) bool {
	if isImageSubmitAPIPath(path) {
		if c.Request.Method != http.MethodPost {
			c.Header("Allow", http.MethodPost)
			slog.Info("image_request_method_not_allowed",
				sdk.LogFieldUserID, keyInfo.UserID,
				sdk.LogFieldAPIKeyID, keyInfo.KeyID,
				sdk.LogFieldPath, path,
				"method", c.Request.Method,
			)
			openAIError(c, http.StatusMethodNotAllowed, "invalid_request_error", "method_not_allowed", "Method Not Allowed")
			return false
		}
		return validateRequestModel(c, keyInfo, path, parsed, "image_request_missing_model")
	}
	if isMetadataOnlyPath(path) {
		return true
	}
	return validateRequestModel(c, keyInfo, path, parsed, "request_missing_model")
}

func validateRequestModel(c *gin.Context, keyInfo *auth.APIKeyInfo, path string, parsed parsedRequest, logMessage string) bool {
	if strings.TrimSpace(parsed.Model) == "" {
		slog.Info(logMessage,
			sdk.LogFieldUserID, keyInfo.UserID,
			sdk.LogFieldAPIKeyID, keyInfo.KeyID,
			sdk.LogFieldPath, path,
		)
		openAIError(c, http.StatusBadRequest, "invalid_request_error", "invalid_request", "model is required")
		return false
	}
	return true
}

func requestedPlatform(c *gin.Context) string {
	return strings.TrimSpace(c.GetHeader("X-Airgate-Platform"))
}

func parseBody(body []byte, contentType string) parsedRequest {
	var fields requestFields
	if json.Unmarshal(body, &fields) == nil {
		effort := extractRequestedReasoningEffort(fields)
		signals := analyzeContinuationSignals(fields)
		return parsedRequest{
			Model:               strings.TrimSpace(fields.Model),
			Stream:              fields.Stream,
			SessionID:           strings.TrimSpace(fields.Metadata.UserID),
			ConversationID:      strings.TrimSpace(fields.ConversationID),
			PromptCacheKey:      strings.TrimSpace(fields.PromptCacheKey),
			PreviousResponseID:  strings.TrimSpace(fields.PreviousResponseID),
			HasToolOutput:       signals.hasToolOutput,
			HasToolCallContext:  signals.hasToolCallContext,
			HasEncryptedContent: signals.hasEncryptedContent,
			HasCompactionReplay: signals.hasCompactionReplay,
			ReasoningEffort:     effort,
		}
	}
	if strings.HasPrefix(contentType, "multipart/") {
		return parseMultipartFields(body, contentType)
	}
	return parsedRequest{}
}

func resolveRequestSessionID(headers http.Header, parsed parsedRequest) string {
	if parsed.SessionID != "" {
		if sid := sessionIDFromMetadataUserID(parsed.SessionID); sid != "" {
			return sid
		}
		if !looksLikeJSONObject(parsed.SessionID) {
			return parsed.SessionID
		}
	}
	if headers != nil {
		if v := firstNonEmpty(
			headers.Get("X-Session-ID"),
			headers.Get("Session-Id"),
			headers.Get("Session_id"),
		); v != "" {
			return v
		}
		if v := firstNonEmpty(
			headers.Get("Conversation-Id"),
			headers.Get("conversation_id"),
		); v != "" {
			return "conversation:" + v
		}
	}
	if parsed.ConversationID != "" {
		return "conversation:" + parsed.ConversationID
	}
	if parsed.PromptCacheKey != "" {
		return "prompt_cache:" + parsed.PromptCacheKey
	}
	return ""
}

func looksLikeJSONObject(value string) bool {
	return strings.HasPrefix(strings.TrimSpace(value), "{")
}

func sessionIDFromMetadataUserID(userID string) string {
	userID = strings.TrimSpace(userID)
	if userID == "" {
		return ""
	}
	if strings.HasPrefix(userID, "{") {
		var metadata struct {
			SessionID string `json:"session_id"`
		}
		if json.Unmarshal([]byte(userID), &metadata) == nil {
			if sid := strings.TrimSpace(metadata.SessionID); sid != "" {
				return "claude:" + sid
			}
		}
		return ""
	}
	const marker = "_session_"
	if idx := strings.LastIndex(userID, marker); idx >= 0 {
		if sid := strings.TrimSpace(userID[idx+len(marker):]); sid != "" {
			return "claude:" + sid
		}
	}
	return ""
}

func previousResponseIDFromHeaders(headers http.Header) string {
	if headers == nil {
		return ""
	}
	return firstNonEmpty(
		headers.Get("x-openai-previous-response-id"),
		headers.Get("OpenAI-Previous-Response-ID"),
		headers.Get("previous_response_id"),
	)
}

func firstNonEmpty(values ...string) string {
	for _, value := range values {
		if trimmed := strings.TrimSpace(value); trimmed != "" {
			return trimmed
		}
	}
	return ""
}

func requestRequiresContinuationAffinity(parsed parsedRequest) bool {
	if parsed.HasCompactionReplay {
		return false
	}
	// previous_response_id alone is a soft sticky hint: if the local affinity
	// cache has expired, the scheduler can still fall back to session sticky or
	// normal routing and let the upstream decide whether the anchor is usable.
	// encrypted_content is a stateless replay carrier under store=false. It must
	// be preserved, but it does not require the same upstream account by itself.
	return parsed.HasToolOutput && !parsed.HasToolCallContext
}

type continuationSignals struct {
	hasToolOutput       bool
	hasToolCallContext  bool
	hasEncryptedContent bool
	hasCompactionReplay bool
}

func analyzeContinuationSignals(fields requestFields) continuationSignals {
	signals := continuationSignals{}
	mergeSignals(&signals, analyzeResponsesInputSignals(fields.Input))
	mergeSignals(&signals, analyzeMessagesSignals(fields.Messages))
	return signals
}

func mergeSignals(dst *continuationSignals, src continuationSignals) {
	if dst == nil {
		return
	}
	dst.hasToolOutput = dst.hasToolOutput || src.hasToolOutput
	dst.hasToolCallContext = dst.hasToolCallContext || src.hasToolCallContext
	dst.hasEncryptedContent = dst.hasEncryptedContent || src.hasEncryptedContent
	dst.hasCompactionReplay = dst.hasCompactionReplay || src.hasCompactionReplay
}

func analyzeResponsesInputSignals(raw json.RawMessage) continuationSignals {
	var signals continuationSignals
	if len(raw) == 0 {
		return signals
	}

	var items []map[string]any
	if err := json.Unmarshal(raw, &items); err == nil {
		for _, item := range items {
			analyzeResponsesInputItemSignals(item, &signals)
		}
		return signals
	}

	var item map[string]any
	if err := json.Unmarshal(raw, &item); err == nil {
		analyzeResponsesInputItemSignals(item, &signals)
	}
	return signals
}

func analyzeResponsesInputItemSignals(item map[string]any, signals *continuationSignals) {
	if signals == nil {
		return
	}
	itemType, _ := item["type"].(string)
	if isCompactionReplayItemType(itemType) {
		signals.hasCompactionReplay = true
	}
	if isReasoningItemWithEncryptedContent(itemType, item) {
		signals.hasEncryptedContent = true
	}
	switch {
	case isToolOutputItemType(itemType):
		signals.hasToolOutput = true
	case isToolCallContextItemType(itemType):
		if strings.TrimSpace(asString(item["call_id"])) != "" {
			signals.hasToolCallContext = true
		}
	}
}

func analyzeMessagesSignals(raw json.RawMessage) continuationSignals {
	var signals continuationSignals
	if len(raw) == 0 {
		return signals
	}
	var messages []map[string]any
	if err := json.Unmarshal(raw, &messages); err != nil {
		return signals
	}
	for _, msg := range messages {
		role := strings.ToLower(strings.TrimSpace(asString(msg["role"])))
		if isReasoningItemWithEncryptedContent(asString(msg["type"]), msg) {
			signals.hasEncryptedContent = true
		}
		if role == "tool" {
			signals.hasToolOutput = true
		}
		if role == "assistant" {
			if _, ok := msg["tool_calls"]; ok {
				signals.hasToolCallContext = true
			}
			if _, ok := msg["function_call"]; ok {
				signals.hasToolCallContext = true
			}
		}
		analyzeMessageContentSignals(msg["content"], &signals)
	}
	return signals
}

func isReasoningItemWithEncryptedContent(itemType string, item map[string]any) bool {
	if strings.TrimSpace(itemType) != "reasoning" {
		return false
	}
	return strings.TrimSpace(asString(item["encrypted_content"])) != ""
}

func analyzeMessageContentSignals(content any, signals *continuationSignals) {
	if signals == nil {
		return
	}
	items, ok := content.([]any)
	if !ok {
		return
	}
	for _, item := range items {
		itemMap, ok := item.(map[string]any)
		if !ok {
			continue
		}
		itemType := strings.TrimSpace(asString(itemMap["type"]))
		switch itemType {
		case "reasoning":
			if isReasoningItemWithEncryptedContent(itemType, itemMap) {
				signals.hasEncryptedContent = true
			}
		case "compaction", "compaction_summary":
			signals.hasCompactionReplay = true
		case "tool_result":
			signals.hasToolOutput = true
		case "tool_use":
			signals.hasToolCallContext = true
		}
	}
}

func isCompactionReplayItemType(itemType string) bool {
	switch strings.TrimSpace(itemType) {
	case "compaction", "compaction_summary":
		return true
	default:
		return false
	}
}

func isToolCallContextItemType(itemType string) bool {
	switch strings.TrimSpace(itemType) {
	case "tool_call", "function_call", "local_shell_call", "tool_search_call", "custom_tool_call", "mcp_tool_call":
		return true
	default:
		return false
	}
}

func isToolOutputItemType(itemType string) bool {
	switch strings.TrimSpace(itemType) {
	case "function_call_output", "tool_search_output", "custom_tool_call_output", "mcp_tool_call_output":
		return true
	default:
		return false
	}
}

func asString(value any) string {
	if value == nil {
		return ""
	}
	if s, ok := value.(string); ok {
		return s
	}
	return fmt.Sprint(value)
}

// extractRequestedReasoningEffort records the normalized client request, without
// applying provider limits or inferring an effort from a thinking budget.
func extractRequestedReasoningEffort(fields requestFields) string {
	// Match the plugin's Responses > Chat > Anthropic field precedence.
	var effort string
	if fields.Reasoning != nil {
		effort = fields.Reasoning.Effort
	}
	if strings.TrimSpace(effort) == "" {
		effort = fields.ReasoningEffort
	}

	if strings.TrimSpace(effort) == "" && fields.OutputConfig != nil {
		effort = fields.OutputConfig.Effort
	}

	return normalizeRequestedReasoningEffort(effort)
}

func normalizeRequestedReasoningEffort(effort string) string {
	normalized := strings.ToLower(strings.TrimSpace(effort))
	normalized = strings.ReplaceAll(normalized, "-", "")
	normalized = strings.ReplaceAll(normalized, "_", "")
	normalized = strings.ReplaceAll(normalized, " ", "")
	switch normalized {
	case "none", "off", "disabled":
		return "none"
	case "minimal", "min":
		return "minimal"
	case "low", "medium", "high", "max", "ultra":
		return normalized
	case "mid", "normal", "default":
		return "medium"
	case "xhigh", "extrahigh", "veryhigh":
		return "xhigh"
	case "maximum":
		return "max"
	default:
		return ""
	}
}

func isImageSubmitAPIPath(path string) bool {
	switch path {
	case "/v1/images/generations", "/images/generations",
		"/v1/images/edits", "/images/edits":
		return true
	}
	if !strings.Contains(path, "images") && !strings.Contains(path, "Images") && !strings.Contains(path, "IMAGES") {
		return false
	}
	switch forwardpath.Normalize(path) {
	case "/v1/images/generations", "/images/generations",
		"/v1/images/edits", "/images/edits":
		return true
	default:
		return false
	}
}

func parseMultipartFields(body []byte, contentType string) parsedRequest {
	_, params, err := mime.ParseMediaType(contentType)
	if err != nil || params["boundary"] == "" {
		return parsedRequest{}
	}
	reader := multipart.NewReader(bytes.NewReader(body), params["boundary"])
	var pr parsedRequest
	for {
		part, err := reader.NextPart()
		if err != nil {
			break
		}
		name := part.FormName()
		if name != "model" && name != "stream" {
			_ = part.Close()
			continue
		}
		data, _ := io.ReadAll(part)
		_ = part.Close()
		switch name {
		case "model":
			pr.Model = strings.TrimSpace(string(data))
		case "stream":
			pr.Stream = strings.TrimSpace(string(data)) == "true"
		}
	}
	return pr
}

// matchPlugin 按 (platform, path) 路由到具体插件。
// 插件未运行返回 503；路由不匹配返回 404。
func (f *Forwarder) matchPlugin(c *gin.Context, keyInfo *auth.APIKeyInfo, platform, path string) *PluginInstance {
	if platform != "" {
		inst := f.manager.MatchPluginByPlatformAndPath(platform, path)
		if inst != nil {
			return inst
		}
		if f.manager.GetPluginByPlatform(platform) == nil {
			slog.Error("plugin_not_loaded_for_platform",
				sdk.LogFieldPlatform, platform,
				"available", availablePlatforms(f.manager),
				sdk.LogFieldUserID, keyInfo.UserID,
				sdk.LogFieldGroupID, keyInfo.GroupID,
				sdk.LogFieldPath, path,
			)
			f.recordPluginRouteError(c, keyInfo, platform, path, "plugin_unavailable", "plugin is not loaded")
			openAIError(c, http.StatusServiceUnavailable, "server_error", "plugin_unavailable", "插件不可用，请联系管理员")
		} else {
			slog.Warn("plugin_route_not_found",
				sdk.LogFieldPlatform, platform,
				sdk.LogFieldPath, path,
				sdk.LogFieldGroupID, keyInfo.GroupID,
				sdk.LogFieldUserID, keyInfo.UserID,
			)
			f.recordAPIRequestErrorForKey(c, keyInfo, platform, path, "", http.StatusNotFound, "route_not_found", "platform does not support path")
			openAIError(c, http.StatusNotFound, "invalid_request_error", "route_not_found", "当前平台不支持该 API 路径")
		}
		return nil
	}

	inst, ambiguous := f.manager.matchPluginByPathPrefix(path, routegraph.Group(keyInfo.GroupID))
	if ambiguous {
		openAIError(c, http.StatusBadRequest, "invalid_request_error", "ambiguous_platform", "多个平台支持该路径，请指定 X-Airgate-Platform")
		return nil
	}
	if inst == nil {
		slog.Warn("plugin_route_not_found",
			sdk.LogFieldPath, path,
			sdk.LogFieldUserID, keyInfo.UserID,
		)
		f.recordAPIRequestErrorForKey(c, keyInfo, platform, path, "", http.StatusNotFound, "route_not_found", "no matching plugin route")
		openAIError(c, http.StatusNotFound, "invalid_request_error", "route_not_found", "未找到匹配的插件")
	}
	return inst
}

// buildPluginRequest 组装给插件的 sdk.ForwardRequest。流式场景会带上 Writer。
func buildPluginRequest(c *gin.Context, state *forwardState) *sdk.ForwardRequest {
	headers := buildHeaders(c.Request.Header, state.keyInfo)
	if state.continuationRecoveryApplied {
		removePreviousResponseIDHeaders(headers)
		headers.Set("X-Airgate-Continuation-Recovery", "drop_previous_response_id")
	}
	// 路径和方法显式塞进 header：sdk.ForwardRequest 里没有这两字段，
	// 插件侧 extractForwardedPath 会优先读取这对 header。
	headers.Set("X-Forwarded-Path", state.requestPath)
	headers.Set("X-Forwarded-Method", requestTransportMethod(c.Request))
	if qs := c.Request.URL.RawQuery; qs != "" {
		headers.Set("X-Forwarded-Query", qs)
	}

	req := &sdk.ForwardRequest{
		Account:         buildSDKAccount(state.account),
		Body:            state.body,
		Headers:         headers,
		Model:           state.model,
		DispatchPlan:    state.dispatchPlan,
		Stream:          state.stream,
		TraceFinalError: state.trace != nil,
	}
	if state.realtime {
		req.Writer = c.Writer
	}
	return req
}

func removePreviousResponseIDHeaders(headers http.Header) {
	headers.Del("x-openai-previous-response-id")
	headers.Del("OpenAI-Previous-Response-ID")
	headers.Del("previous_response_id")
}

// buildHeaders 克隆请求头并附加 Core 可信签发的 X-Airgate-* 控制头。
func buildHeaders(source http.Header, keyInfo *auth.APIKeyInfo) http.Header {
	headers := source.Clone()
	stripClientControlledAirgateHeaders(headers)
	if keyInfo.UserID > 0 {
		headers.Set("X-Airgate-User-ID", strconv.Itoa(keyInfo.UserID))
	}
	if keyInfo.KeyID > 0 {
		headers.Set("X-Airgate-API-Key-ID", strconv.Itoa(keyInfo.KeyID))
	}
	if keyInfo.GroupID > 0 {
		headers.Set("X-Airgate-Group-ID", strconv.Itoa(keyInfo.GroupID))
	}
	if keyInfo.GroupServiceTier != "" {
		headers.Set("X-Airgate-Service-Tier", keyInfo.GroupServiceTier)
	}
	// 分组级操作开关：X-Airgate-Operation-{operation} 约定。
	for operation, enabled := range keyInfo.GroupOperationPolicies {
		headers.Set("X-Airgate-Operation-"+canonicalHeaderToken(operation), strconv.FormatBool(enabled))
	}
	setPluginHeaders(headers, keyInfo.GroupPluginSettings)
	return headers
}

// Settings are transport controls only. Check the final canonicalized header
// so casing, field delimiters and plugin namespace cannot bypass the boundary.
func setPluginHeaders(headers http.Header, settings map[string]map[string]string) {
	for plugin, kv := range settings {
		for k, v := range kv {
			name := "X-Airgate-Plugin-" + canonicalHeaderToken(plugin) + "-" + canonicalHeaderToken(k)
			if v == "" || strings.ContainsAny(name, "\r\n") || strings.ContainsAny(v, "\r\n") {
				continue
			}
			if strings.EqualFold(name, "X-Airgate-Plugin-Openai-Basispoints") {
				continue
			}
			switches := strings.Split(strings.ToLower(name), "-")
			if slices.Contains(switches, "price") || slices.Contains(switches, "billing") || slices.Contains(switches, "cost") {
				continue
			}
			headers.Set(name, v)
		}
	}
}

func stripClientControlledAirgateHeaders(headers http.Header) {
	for key := range headers {
		if isClientControlledAirgateHeader(key) {
			delete(headers, key)
		}
	}
}

func isClientControlledAirgateHeader(name string) bool {
	const prefix = "x-airgate-"
	if !asciiHasPrefixFold(name, prefix) {
		return false
	}
	suffix := name[len(prefix):]
	return !asciiEqualFoldLower(suffix, "task-execution")
}

func asciiHasPrefixFold(s, prefix string) bool {
	if len(s) < len(prefix) {
		return false
	}
	return asciiEqualFoldLower(s[:len(prefix)], prefix)
}

func asciiEqualFoldLower(s, lower string) bool {
	if len(s) != len(lower) {
		return false
	}
	for i := 0; i < len(s); i++ {
		if asciiLower(s[i]) != lower[i] {
			return false
		}
	}
	return true
}

func asciiLower(c byte) byte {
	if c >= 'A' && c <= 'Z' {
		return c + ('a' - 'A')
	}
	return c
}

// canonicalHeaderToken 把 snake_case / kebab-case 规范化为 HTTP header token 风格（首字母大写、下划线变连字符）。
func canonicalHeaderToken(s string) string {
	out := make([]byte, 0, len(s))
	upNext := true
	for i := 0; i < len(s); i++ {
		c := s[i]
		if c == '_' || c == '-' || c == '.' {
			out = append(out, '-')
			upNext = true
			continue
		}
		if upNext && c >= 'a' && c <= 'z' {
			c -= 'a' - 'A'
		}
		out = append(out, c)
		upNext = false
	}
	return string(out)
}

func buildSDKAccount(account *ent.Account) *sdk.Account {
	return &sdk.Account{
		ID:          int64(account.ID),
		Name:        account.Name,
		Platform:    account.Platform,
		Type:        account.Type,
		Credentials: account.Credentials,
		ProxyURL:    buildProxyURL(account),
	}
}

func buildProxyURL(account *ent.Account) string {
	return buildProxyURLFromEnt(account)
}

// availablePlatforms 列出当前已加载的网关平台，用于 plugin_not_loaded_for_platform 日志诊断。
func availablePlatforms(m *Manager) []string {
	metas := m.GetAllPluginMeta()
	seen := make(map[string]struct{}, len(metas))
	out := make([]string, 0, len(metas))
	for _, mt := range metas {
		if mt.Platform == "" {
			continue
		}
		if _, ok := seen[mt.Platform]; ok {
			continue
		}
		seen[mt.Platform] = struct{}{}
		out = append(out, mt.Platform)
	}
	return out
}
