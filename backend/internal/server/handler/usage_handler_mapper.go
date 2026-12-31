package handler

import (
	"maps"
	"strings"

	appusage "github.com/DevilGenius/airgate-core/internal/app/usage"
	"github.com/DevilGenius/airgate-core/internal/server/dto"
)

// Only admins see the registered model and provider-specific execution name.
// Keep the source record intact for admin responses and accounting.
func userVisibleUsage(record appusage.LogRecord) appusage.LogRecord {
	if requested := record.UsageMetadata["routing.requested_model"]; requested != "" {
		record.Model = requested
	}
	// Expose the initiating plugin's public display name, not the execution plugin ID.
	record.UsageMetadata = maps.Clone(record.UsageMetadata)
	maps.DeleteFunc(record.UsageMetadata, func(key, _ string) bool {
		return strings.HasPrefix(key, "routing.") && key != "routing.billing_state" && key != "routing.plugin_name"
	})
	return record
}

// toUsageLogResp 转换为 reseller / admin 视角的完整响应（包含 actual_cost、billed_cost 等所有字段）。
func toUsageLogResp(record appusage.LogRecord) dto.UsageLogResp {
	return dto.UsageLogResp{
		ID:                    record.ID,
		UserID:                record.UserID,
		UserEmail:             record.UserEmail,
		UserDeleted:           record.UserDeleted,
		APIKeyID:              record.APIKeyID,
		APIKeyName:            record.APIKeyName,
		APIKeyHint:            record.APIKeyHint,
		APIKeyDeleted:         record.APIKeyDeleted,
		AccountID:             record.AccountID,
		AccountName:           record.AccountName,
		AccountEmail:          record.AccountEmail,
		AccountType:           record.AccountType,
		AccountDeleted:        record.AccountDeleted,
		GroupID:               record.GroupID,
		Platform:              record.Platform,
		Model:                 record.Model,
		InputTokens:           record.InputTokens,
		OutputTokens:          record.OutputTokens,
		CachedInputTokens:     record.CachedInputTokens,
		CacheCreationTokens:   record.CacheCreationTokens,
		ReasoningOutputTokens: record.ReasoningOutputTokens,
		InputPrice:            record.InputPrice,
		OutputPrice:           record.OutputPrice,
		CachedInputPrice:      record.CachedInputPrice,
		CacheCreationPrice:    record.CacheCreationPrice,
		InputCost:             record.InputCost,
		OutputCost:            record.OutputCost,
		CachedInputCost:       record.CachedInputCost,
		CacheCreationCost:     record.CacheCreationCost,
		TotalCost:             record.TotalCost,
		ActualCost:            record.ActualCost,
		BilledCost:            record.BilledCost,
		AccountCost:           record.AccountCost,
		RateMultiplier:        record.RateMultiplier,
		SellRate:              record.SellRate,
		EffectiveRate:         customerAPIKeyRate(record.RateMultiplier, record.SellRate),
		AccountRateMultiplier: record.AccountRateMultiplier,
		ServiceTier:           record.ServiceTier,
		Stream:                record.Stream,
		DurationMs:            record.DurationMs,
		FirstEventMs:          record.FirstEventMs,
		FirstTokenMs:          record.FirstTokenMs,
		WSDialMs:              record.WSDialMs,
		UserAgent:             record.UserAgent,
		IPAddress:             record.IPAddress,
		Endpoint:              record.Endpoint,
		ReasoningEffort:       record.ReasoningEffort,
		UsageMetadata:         record.UsageMetadata,
		CreatedAt:             record.CreatedAt,
	}
}

// toCustomerUsageLogResp 转换为 end customer 视角的响应。
//
// 保留普通用户页需要的基础单价与分项成本，但剥离平台扣费、账号成本和中间倍率。
func toCustomerUsageLogResp(record appusage.LogRecord) dto.CustomerUsageLogResp {
	return dto.CustomerUsageLogResp{
		ID:                    record.ID,
		APIKeyID:              record.APIKeyID,
		Platform:              record.Platform,
		Model:                 record.Model,
		InputTokens:           record.InputTokens,
		OutputTokens:          record.OutputTokens,
		CachedInputTokens:     record.CachedInputTokens,
		CacheCreationTokens:   record.CacheCreationTokens,
		ReasoningOutputTokens: record.ReasoningOutputTokens,
		InputPrice:            record.InputPrice,
		OutputPrice:           record.OutputPrice,
		CachedInputPrice:      record.CachedInputPrice,
		CacheCreationPrice:    record.CacheCreationPrice,
		InputCost:             record.InputCost,
		OutputCost:            record.OutputCost,
		CachedInputCost:       record.CachedInputCost,
		CacheCreationCost:     record.CacheCreationCost,
		TotalCost:             record.TotalCost,
		BilledCost:            record.BilledCost,
		EffectiveRate:         customerAPIKeyRate(record.RateMultiplier, record.SellRate),
		ServiceTier:           record.ServiceTier,
		Stream:                record.Stream,
		DurationMs:            record.DurationMs,
		FirstEventMs:          record.FirstEventMs,
		FirstTokenMs:          record.FirstTokenMs,
		WSDialMs:              record.WSDialMs,
		UserAgent:             record.UserAgent,
		IPAddress:             record.IPAddress,
		Endpoint:              record.Endpoint,
		ReasoningEffort:       record.ReasoningEffort,
		UsageMetadata:         record.UsageMetadata,
		CreatedAt:             record.CreatedAt,
	}
}

func toUsageStatsResp(result appusage.StatsResult) dto.UsageStatsResp {
	resp := dto.UsageStatsResp{
		TotalRequests:   result.TotalRequests,
		TotalTokens:     result.TotalTokens,
		TotalCost:       result.TotalCost,
		TotalActualCost: result.TotalActualCost,
		TotalBilledCost: result.TotalBilledCost,
	}
	for _, item := range result.ByModel {
		resp.ByModel = append(resp.ByModel, dto.ModelStats{
			Model:      item.Model,
			Requests:   item.Requests,
			Tokens:     item.Tokens,
			TotalCost:  item.TotalCost,
			ActualCost: item.ActualCost,
			BilledCost: item.BilledCost,
		})
	}
	for _, item := range result.ByUser {
		resp.ByUser = append(resp.ByUser, dto.UserStats{
			UserID:     item.UserID,
			Email:      item.Email,
			Requests:   item.Requests,
			Tokens:     item.Tokens,
			TotalCost:  item.TotalCost,
			ActualCost: item.ActualCost,
			BilledCost: item.BilledCost,
		})
	}
	for _, item := range result.ByAccount {
		resp.ByAccount = append(resp.ByAccount, dto.AccountStats{
			AccountID:  item.AccountID,
			Name:       item.Name,
			Requests:   item.Requests,
			Tokens:     item.Tokens,
			TotalCost:  item.TotalCost,
			ActualCost: item.ActualCost,
			BilledCost: item.BilledCost,
		})
	}
	for _, item := range result.ByGroup {
		resp.ByGroup = append(resp.ByGroup, dto.GroupStats{
			GroupID:    item.GroupID,
			Name:       item.Name,
			Requests:   item.Requests,
			Tokens:     item.Tokens,
			TotalCost:  item.TotalCost,
			ActualCost: item.ActualCost,
			BilledCost: item.BilledCost,
		})
	}
	return resp
}

func toUsageTrendBuckets(items []appusage.TrendBucket) []dto.UsageTrendBucket {
	result := make([]dto.UsageTrendBucket, 0, len(items))
	for _, item := range items {
		result = append(result, dto.UsageTrendBucket{
			Time:          item.Time,
			InputTokens:   item.InputTokens,
			OutputTokens:  item.OutputTokens,
			CacheCreation: item.CacheCreation,
			CacheRead:     item.CacheRead,
			ActualCost:    item.ActualCost,
			StandardCost:  item.StandardCost,
		})
	}
	return result
}
