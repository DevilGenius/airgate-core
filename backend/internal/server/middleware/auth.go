// Package middleware 提供 HTTP 中间件
package middleware

import (
	"log/slog"
	"net/http"
	"strings"

	"github.com/gin-gonic/gin"

	"github.com/DevilGenius/airgate-core/internal/httpjson"

	sdk "github.com/DevilGenius/airgate-sdk/sdkgo"

	"github.com/DevilGenius/airgate-core/ent"
	entuser "github.com/DevilGenius/airgate-core/ent/user"
	"github.com/DevilGenius/airgate-core/internal/auth"
	"github.com/DevilGenius/airgate-core/internal/server/response"
)

// Context Key 常量
const (
	CtxKeyUserID           = "user_id"
	CtxKeyRole             = "role"
	CtxKeyEmail            = "email"
	CtxKeyKeyInfo          = "api_key_info"
	CtxKeyAPIKeyID         = "jwt_api_key_id" // JWT 中的 API Key ID（API Key 登录场景）
	CtxKeyAuthKind         = "auth_kind"
	CtxKeyAuthErrorCode    = "auth_error_code"
	CtxKeyAuthErrorMessage = "auth_error_message"
)

// JWTAuth JWT 认证中间件
// 从 Authorization: Bearer <token> 头解析 JWT，将 user_id、role 设置到 Context。
// 管理员路由可传入 db，以额外支持 admin-xxx 管理员 API Key 作为替代凭证。
func JWTAuth(jwtMgr *auth.JWTManager, db ...*ent.Client) gin.HandlerFunc {
	return func(c *gin.Context) {
		tokenStr := extractBearerToken(c)
		if tokenStr == "" {
			slog.Warn("jwt_validation_failed", sdk.LogFieldReason, "missing_token", sdk.LogFieldRequestID, RequestIDFromGinContext(c))
			response.Unauthorized(c, "缺少认证 Token")
			c.Abort()
			return
		}

		// 显式管理员 API Key 认证。仅调用方传入 db 的路由启用，避免 admin-xxx 在普通用户路由中生效。
		if auth.IsAdminAPIKey(tokenStr) && len(db) > 0 && db[0] != nil {
			if err := auth.ValidateAdminAPIKey(c.Request.Context(), db[0], tokenStr); err != nil {
				slog.Warn("admin_api_key_validation_failed", sdk.LogFieldReason, "invalid_admin_key", sdk.LogFieldError, err, sdk.LogFieldRequestID, RequestIDFromGinContext(c))
				response.Unauthorized(c, "管理员 API Key 无效")
				c.Abort()
				return
			}
			c.Set(CtxKeyUserID, 0)
			c.Set(CtxKeyRole, "admin")
			c.Set(CtxKeyEmail, "")
			c.Set(CtxKeyAuthKind, "admin_key")

			ctx := c.Request.Context()
			logger := sdk.LoggerFromContext(ctx).With(sdk.LogFieldUserID, 0, "role", "admin")
			c.Request = c.Request.WithContext(sdk.WithLogger(ctx, logger))
			c.Next()
			return
		}

		claims, err := jwtMgr.ParseToken(tokenStr)
		if err != nil {
			slog.Warn("jwt_validation_failed", sdk.LogFieldReason, "invalid_or_expired", sdk.LogFieldError, err, sdk.LogFieldRequestID, RequestIDFromGinContext(c))
			response.Unauthorized(c, "Token 无效或已过期")
			c.Abort()
			return
		}
		if claims.UserID > 0 && len(db) > 0 && db[0] != nil {
			exists, err := db[0].User.Query().
				Where(entuser.IDEQ(claims.UserID), entuser.StatusEQ(entuser.StatusActive)).
				Exist(c.Request.Context())
			if err != nil || !exists {
				slog.Warn("jwt_validation_failed", sdk.LogFieldReason, "user_inactive", sdk.LogFieldError, err, sdk.LogFieldRequestID, RequestIDFromGinContext(c))
				response.Unauthorized(c, "Token 无效或已过期")
				c.Abort()
				return
			}
		}

		c.Set(CtxKeyUserID, claims.UserID)
		c.Set(CtxKeyRole, claims.Role)
		c.Set(CtxKeyEmail, claims.Email)
		c.Set(CtxKeyAuthKind, "jwt")
		if claims.APIKeyID > 0 {
			c.Set(CtxKeyAPIKeyID, claims.APIKeyID)
		}
		// 用 user_id / role / api_key_id 派生新 logger 写回 ctx
		ctx := c.Request.Context()
		logger := sdk.LoggerFromContext(ctx).With(sdk.LogFieldUserID, claims.UserID, "role", claims.Role)
		if claims.APIKeyID > 0 {
			logger = logger.With(sdk.LogFieldAPIKeyID, claims.APIKeyID)
		}
		c.Request = c.Request.WithContext(sdk.WithLogger(ctx, logger))
		c.Next()
	}
}

// CredentialKeyAuth 仅允许 cred- 凭证管理 API Key 访问明确挂载的凭证接口。
// 它不会赋予管理员角色，也不能访问通用插件 RPC 或其它管理员路由。
func CredentialKeyAuth(db *ent.Client) gin.HandlerFunc {
	return func(c *gin.Context) {
		key := extractBearerToken(c)
		if !auth.IsCredKey(key) {
			slog.Warn("credential_key_validation_failed", sdk.LogFieldReason, "missing_or_invalid_format", sdk.LogFieldRequestID, RequestIDFromGinContext(c))
			response.Unauthorized(c, "凭证管理 API Key 无效")
			c.Abort()
			return
		}
		if db == nil || auth.ValidateCredKey(c.Request.Context(), db, key) != nil {
			slog.Warn("credential_key_validation_failed", sdk.LogFieldReason, "invalid_credential_key", sdk.LogFieldRequestID, RequestIDFromGinContext(c))
			response.Unauthorized(c, "凭证管理 API Key 无效")
			c.Abort()
			return
		}

		c.Set(CtxKeyUserID, 0)
		c.Set(CtxKeyRole, "credential")
		c.Set(CtxKeyEmail, "")
		c.Set(CtxKeyAuthKind, "credential_key")
		ctx := c.Request.Context()
		logger := sdk.LoggerFromContext(ctx).With(sdk.LogFieldUserID, 0, "role", "credential")
		c.Request = c.Request.WithContext(sdk.WithLogger(ctx, logger))
		c.Next()
	}
}

// APIKeyAuth API Key 认证中间件
// 从 Authorization: Bearer sk-xxx 头解析 API Key
// 返回 OpenAI 兼容错误格式，确保 Claude Code 等客户端能正确识别
func APIKeyAuth(db *ent.Client) gin.HandlerFunc {
	return func(c *gin.Context) {
		key := extractBearerToken(c)
		if key == "" {
			slog.Warn("api_key_validation_failed", sdk.LogFieldReason, "missing_api_key", sdk.LogFieldRequestID, RequestIDFromGinContext(c))
			abortWithOpenAIError(c, http.StatusUnauthorized, "missing_api_key", "缺少 API Key")
			return
		}

		// 验证 API Key 格式
		if !auth.ValidAPIKeyFormat(key) {
			slog.Warn("api_key_validation_failed", sdk.LogFieldReason, "invalid_format", sdk.LogFieldRequestID, RequestIDFromGinContext(c))
			abortWithOpenAIError(c, http.StatusUnauthorized, "invalid_api_key", "无效的 API Key 格式")
			return
		}

		info, err := auth.ValidateAPIKey(c.Request.Context(), db, key)
		if err != nil {
			code := "invalid_api_key"
			status := http.StatusUnauthorized
			reason := "invalid_key"
			switch err {
			case auth.ErrAPIKeyLookupBusy:
				code, reason, status = "service_unavailable", "lookup_budget", http.StatusServiceUnavailable
				c.Header("Retry-After", "1")
			case auth.ErrInvalidAPIKey:
				// 维持默认 401 / invalid_api_key
			case auth.ErrAPIKeyExpired:
				code = "api_key_expired"
				reason = "expired"
			case auth.ErrAPIKeyQuota:
				code = "insufficient_quota"
				status = http.StatusPaymentRequired
				reason = "quota_exceeded"
			case auth.ErrAPIKeyGroupUnbound:
				code = "api_key_misconfigured"
				status = http.StatusForbidden
				reason = "group_unbound"
			default:
				// DB 超时 / 连接池满 / ctx 取消 等服务端侧问题：返 503 让客户端重试，
				// 绝不能误判为"凭证无效"让客户端以为 key 被吊销。
				code = "service_unavailable"
				status = http.StatusServiceUnavailable
				reason = "service_unavailable"
			}
			slog.Warn("api_key_validation_failed", sdk.LogFieldReason, reason, sdk.LogFieldError, err, sdk.LogFieldStatus, status, sdk.LogFieldRequestID, RequestIDFromGinContext(c))
			abortWithOpenAIError(c, status, code, err.Error())
			return
		}

		c.Set(CtxKeyUserID, info.UserID)
		c.Set(CtxKeyKeyInfo, info)
		// 派生带 user_id/group_id/api_key_id 的 logger 写回 ctx，给后续插件链路复用
		ctx := c.Request.Context()
		logger := sdk.LoggerFromContext(ctx).With(
			sdk.LogFieldUserID, info.UserID,
			sdk.LogFieldGroupID, info.GroupID,
			sdk.LogFieldAPIKeyID, info.KeyID,
		)
		c.Request = c.Request.WithContext(sdk.WithLogger(ctx, logger))
		c.Next()
	}
}

// abortWithOpenAIError 返回 OpenAI 兼容的错误格式并终止请求
func abortWithOpenAIError(c *gin.Context, status int, code, message string) {
	c.Set(CtxKeyAuthErrorCode, code)
	c.Set(CtxKeyAuthErrorMessage, message)
	httpjson.Abort(c, status, gin.H{
		"error": gin.H{
			"message": message,
			"type":    "authentication_error",
			"code":    code,
		},
	})
}

// AdminOnly 管理员权限中间件（需要在 JWTAuth 之后使用）
func AdminOnly() gin.HandlerFunc {
	return func(c *gin.Context) {
		role, exists := c.Get(CtxKeyRole)
		roleStr, ok := role.(string)
		if !exists || !ok || roleStr != "admin" {
			slog.Warn("admin_access_denied", sdk.LogFieldReason, "non_admin_role", sdk.LogFieldRequestID, RequestIDFromGinContext(c))
			response.Forbidden(c, "需要管理员权限")
			c.Abort()
			return
		}
		c.Next()
	}
}

// RequireRoles 要求 JWT 中的 role 属于给定集合。
func RequireRoles(roles ...string) gin.HandlerFunc {
	allowed := make(map[string]struct{}, len(roles))
	for _, role := range roles {
		allowed[role] = struct{}{}
	}
	return func(c *gin.Context) {
		role, exists := c.Get(CtxKeyRole)
		roleStr, ok := role.(string)
		if !exists || !ok {
			slog.Warn("role_access_denied", sdk.LogFieldReason, "missing_role", sdk.LogFieldRequestID, RequestIDFromGinContext(c))
			response.Forbidden(c, "权限不足")
			c.Abort()
			return
		}
		if _, ok := allowed[roleStr]; !ok {
			slog.Warn("role_access_denied", sdk.LogFieldReason, "role_not_allowed", "role", roleStr, sdk.LogFieldRequestID, RequestIDFromGinContext(c))
			response.Forbidden(c, "权限不足")
			c.Abort()
			return
		}
		c.Next()
	}
}

// extractBearerToken 从 Authorization、x-api-key、x-goog-api-key 或 ?key= 提取 API Key
// 优先使用 Authorization: Bearer <token>，依次回退到 Anthropic (x-api-key) 与 Gemini (x-goog-api-key / ?key=)
func extractBearerToken(c *gin.Context) string {
	header := c.GetHeader("Authorization")
	if header != "" {
		// 支持 "Bearer <token>" 格式
		parts := strings.SplitN(header, " ", 2)
		if len(parts) == 2 && strings.EqualFold(parts[0], "Bearer") {
			return strings.TrimSpace(parts[1])
		}
	}
	// 回退：Anthropic 标准 x-api-key 头
	if key := c.GetHeader("x-api-key"); key != "" {
		return key
	}
	// 回退：Google Gemini 标准 x-goog-api-key 头与 ?key= 查询参数
	if key := c.GetHeader("x-goog-api-key"); key != "" {
		return key
	}
	if c.Request != nil && strings.HasPrefix(c.Request.URL.Path, "/v1beta/models") {
		if key := strings.TrimSpace(c.Query("key")); key != "" {
			return key
		}
	}
	return ""
}

// HasAPIKey 检查请求是否携带网关 API Key。
// 注意：浏览器管理后台也使用 Authorization: Bearer <JWT>。NoRoute 里只应把明确
// 的 sk-* API Key 或 x-api-key / x-goog-api-key 当作网关请求，否则新/未知后台 API 会被误送进
// APIKeyAuth，返回 401 后导致前端清空登录态。
func HasAPIKey(c *gin.Context) bool {
	header := c.GetHeader("Authorization")
	if len(header) > 7 && strings.EqualFold(header[:7], "Bearer ") {
		token := strings.TrimSpace(header[7:])
		return strings.HasPrefix(token, "sk-")
	}
	if c.GetHeader("x-api-key") != "" || c.GetHeader("x-goog-api-key") != "" {
		return true
	}
	return c.Request != nil && strings.HasPrefix(c.Request.URL.Path, "/v1beta/models") && strings.TrimSpace(c.Query("key")) != ""
}
