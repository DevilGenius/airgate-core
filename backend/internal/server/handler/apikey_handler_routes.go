package handler

import (
	"github.com/gin-gonic/gin"

	"github.com/DevilGenius/airgate-core/internal/httpjson"

	appapikey "github.com/DevilGenius/airgate-core/internal/app/apikey"
	"github.com/DevilGenius/airgate-core/internal/server/dto"
	"github.com/DevilGenius/airgate-core/internal/server/response"
)

// ListKeys 查询当前用户的 API 密钥列表。
func (h *APIKeyHandler) ListKeys(c *gin.Context) {
	userID, ok := currentUserID(c)
	if !ok {
		response.Unauthorized(c, "用户未认证")
		return
	}

	var query dto.APIKeyListQuery
	if err := c.ShouldBindQuery(&query); err != nil {
		response.BindError(c, err)
		return
	}

	result, err := h.service.ListByUser(c.Request.Context(), userID, appapikey.ListFilter{
		Page:        query.Page,
		PageSize:    query.PageSize,
		Keyword:     query.Keyword,
		SearchScope: query.SearchScope,
	}, c.Query("tz"))
	if err != nil {
		httpCode, message := h.handleError("查询密钥列表失败", "查询失败", err)
		response.Error(c, httpCode, httpCode, message)
		return
	}

	list := make([]dto.APIKeyResp, 0, len(result.List))
	for _, item := range result.List {
		list = append(list, toAPIKeyResp(item))
	}
	response.Success(c, response.PagedData(list, result.Total, result.Page, result.PageSize))
}

// AdminListKeys 查询全局 API 密钥列表。
func (h *APIKeyHandler) AdminListKeys(c *gin.Context) {
	var query dto.APIKeyListQuery
	if err := c.ShouldBindQuery(&query); err != nil {
		response.BindError(c, err)
		return
	}

	result, err := h.service.ListAdmin(c.Request.Context(), appapikey.ListFilter{
		Page:         query.Page,
		PageSize:     query.PageSize,
		UserID:       query.UserID,
		APIKeyID:     query.APIKeyID,
		Keyword:      query.Keyword,
		SearchScope:  query.SearchScope,
		IncludeUsage: query.IncludeUsage,
		TZ:           c.Query("tz"),
	})
	if err != nil {
		httpCode, message := h.handleError("管理员查询密钥列表失败", "查询失败", err)
		response.Error(c, httpCode, httpCode, message)
		return
	}

	list := make([]dto.APIKeyResp, 0, len(result.List))
	for _, item := range result.List {
		list = append(list, toAPIKeyResp(item))
	}
	response.Success(c, response.PagedData(list, result.Total, result.Page, result.PageSize))
}

// CreateKey 创建 API 密钥。
func (h *APIKeyHandler) CreateKey(c *gin.Context) {
	userID, ok := currentUserID(c)
	if !ok {
		response.Unauthorized(c, "用户未认证")
		return
	}

	var req dto.CreateAPIKeyReq
	if err := c.ShouldBindWith(&req, httpjson.Binding{}); err != nil {
		response.BindError(c, err)
		return
	}

	item, err := h.service.CreateOwned(c.Request.Context(), userID, appapikey.CreateInput{
		Name:                  req.Name,
		GroupID:               req.GroupID,
		IPWhitelist:           req.IPWhitelist,
		IPBlacklist:           req.IPBlacklist,
		QuotaUSD:              req.QuotaUSD,
		SellRate:              req.SellRate,
		MaxConcurrency:        req.MaxConcurrency,
		MaxRPM:                req.MaxRPM,
		MaxNonResponsesRPM:    req.MaxNonResponsesRPM,
		BalanceAlertEnabled:   req.BalanceAlertEnabled,
		BalanceAlertEmail:     req.BalanceAlertEmail,
		BalanceAlertThreshold: req.BalanceAlertThreshold,
		ExpiresAt:             req.ExpiresAt,
	})
	if err != nil {
		httpCode, message := h.handleError("创建 API 密钥失败", "创建失败", err)
		response.Error(c, httpCode, httpCode, message)
		return
	}
	h.refreshRouteGraphAPIKey(c.Request.Context(), item.ID)

	response.Success(c, toAPIKeyResp(item))
}

// UpdateKey 更新 API 密钥。
func (h *APIKeyHandler) UpdateKey(c *gin.Context) {
	userID, ok := currentUserID(c)
	if !ok {
		response.Unauthorized(c, "用户未认证")
		return
	}

	id, err := parseKeyID(c.Param("id"))
	if err != nil {
		response.BadRequest(c, "无效的密钥 ID")
		return
	}

	var req dto.UpdateAPIKeyReq
	if err := c.ShouldBindWith(&req, httpjson.Binding{}); err != nil {
		response.BindError(c, err)
		return
	}

	item, err := h.service.UpdateOwned(c.Request.Context(), userID, id, appapikey.UpdateInput{
		Name:                  req.Name,
		GroupID:               req.GroupID,
		IPWhitelist:           req.IPWhitelist,
		HasIPWhitelist:        req.IPWhitelist != nil,
		IPBlacklist:           req.IPBlacklist,
		HasIPBlacklist:        req.IPBlacklist != nil,
		QuotaUSD:              req.QuotaUSD,
		SellRate:              req.SellRate,
		MaxConcurrency:        req.MaxConcurrency,
		MaxRPM:                req.MaxRPM,
		MaxNonResponsesRPM:    req.MaxNonResponsesRPM,
		BalanceAlertEnabled:   req.BalanceAlertEnabled,
		BalanceAlertEmail:     req.BalanceAlertEmail,
		BalanceAlertThreshold: req.BalanceAlertThreshold,
		ExpiresAt:             req.ExpiresAt,
		Status:                req.Status,
	})
	if err != nil {
		httpCode, message := h.handleError("更新 API 密钥失败", "更新失败", err)
		response.Error(c, httpCode, httpCode, message)
		return
	}
	h.refreshRouteGraphAPIKey(c.Request.Context(), item.ID)

	response.Success(c, toAPIKeyResp(item))
}

// DeleteKey 删除 API 密钥。
func (h *APIKeyHandler) DeleteKey(c *gin.Context) {
	userID, ok := currentUserID(c)
	if !ok {
		response.Unauthorized(c, "用户未认证")
		return
	}

	id, err := parseKeyID(c.Param("id"))
	if err != nil {
		response.BadRequest(c, "无效的密钥 ID")
		return
	}

	if err := h.service.DeleteOwned(c.Request.Context(), userID, id); err != nil {
		httpCode, message := h.handleError("删除 API 密钥失败", "删除失败", err)
		response.Error(c, httpCode, httpCode, message)
		return
	}
	h.removeRouteGraphAPIKey(id)

	response.Success(c, nil)
}

// AdminUpdateKey 管理员更新 API Key。
func (h *APIKeyHandler) AdminUpdateKey(c *gin.Context) {
	id, err := parseKeyID(c.Param("id"))
	if err != nil {
		response.BadRequest(c, "无效的密钥 ID")
		return
	}

	var req dto.AdminUpdateAPIKeyReq
	if err := c.ShouldBindWith(&req, httpjson.Binding{}); err != nil {
		response.BindError(c, err)
		return
	}

	item, err := h.service.UpdateAdmin(c.Request.Context(), id, appapikey.AdminUpdateInput{
		CustomKey: req.Key,
		UpdateInput: appapikey.UpdateInput{
			Name:                  req.Name,
			GroupID:               req.GroupID,
			IPWhitelist:           req.IPWhitelist,
			HasIPWhitelist:        req.IPWhitelist != nil,
			IPBlacklist:           req.IPBlacklist,
			HasIPBlacklist:        req.IPBlacklist != nil,
			QuotaUSD:              req.QuotaUSD,
			SellRate:              req.SellRate,
			MaxConcurrency:        req.MaxConcurrency,
			MaxRPM:                req.MaxRPM,
			MaxNonResponsesRPM:    req.MaxNonResponsesRPM,
			BalanceAlertEnabled:   req.BalanceAlertEnabled,
			BalanceAlertEmail:     req.BalanceAlertEmail,
			BalanceAlertThreshold: req.BalanceAlertThreshold,
			ExpiresAt:             req.ExpiresAt,
			Status:                req.Status,
		},
	})
	if err != nil {
		httpCode, message := h.handleError("管理员更新 API 密钥失败", "更新失败", err)
		response.Error(c, httpCode, httpCode, message)
		return
	}
	h.refreshRouteGraphAPIKey(c.Request.Context(), item.ID)

	response.Success(c, toAPIKeyResp(item))
}

// AdminResetKeyUsage 管理员重置 API Key 累计用量。
func (h *APIKeyHandler) AdminResetKeyUsage(c *gin.Context) {
	id, err := parseKeyID(c.Param("id"))
	if err != nil {
		response.BadRequest(c, "无效的密钥 ID")
		return
	}

	item, err := h.service.ResetUsageAdmin(c.Request.Context(), id)
	if err != nil {
		httpCode, message := h.handleError("管理员重置 API 密钥用量失败", "重置失败", err)
		response.Error(c, httpCode, httpCode, message)
		return
	}
	h.refreshRouteGraphAPIKey(c.Request.Context(), item.ID)

	response.Success(c, toAPIKeyResp(item))
}

// RevealKey 查看 API 密钥原文。
func (h *APIKeyHandler) RevealKey(c *gin.Context) {
	userID, ok := currentUserID(c)
	if !ok {
		response.Unauthorized(c, "用户未认证")
		return
	}

	id, err := parseKeyID(c.Param("id"))
	if err != nil {
		response.BadRequest(c, "无效的密钥 ID")
		return
	}

	item, err := h.service.RevealOwned(c.Request.Context(), userID, id)
	if err != nil {
		httpCode, message := h.handleError("查看 API 密钥原文失败", "查询失败", err)
		response.Error(c, httpCode, httpCode, message)
		return
	}

	response.Success(c, toAPIKeyResp(item))
}
