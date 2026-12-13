package plugin

import (
	"context"
	"encoding/json/v2"
	"fmt"
	"net/http"
)

type runtimeCacheStatsResponse struct {
	TextRejection    runtimeCacheStatsItem `json:"text_rejection"`
	CyberRejection   runtimeCacheStatsItem `json:"cyber_rejection"`
	PromptRejection  runtimeCacheStatsItem `json:"prompt_rejection"`
	ImageRejection   runtimeCacheStatsItem `json:"image_rejection"`
	EncryptedContent runtimeCacheStatsItem `json:"encrypted_content"`
}

type runtimeCacheStatsItem struct {
	Size              int `json:"size"`
	Capacity          int `json:"capacity"`
	CybersecurityRisk int `json:"cybersecurity_risk"`
	InvalidPrompt     int `json:"invalid_prompt"`
}

// RuntimeCacheStats reads the OpenAI gateway's in-process cache usage.
func (m *Manager) RuntimeCacheStats(ctx context.Context) (
	textRejectionSize, textRejectionCapacity,
	textRejectionCybersecurityRisk, textRejectionInvalidPrompt,
	cyberRejectionSize, cyberRejectionCapacity,
	promptRejectionSize, promptRejectionCapacity,
	imageRejectionSize, imageRejectionCapacity,
	encryptedContentSize, encryptedContentCapacity int,
	err error,
) {
	if m == nil {
		err = fmt.Errorf("plugin manager is unavailable")
		return
	}
	inst := m.GetPluginByPlatform("openai")
	if inst == nil || inst.Gateway == nil {
		err = fmt.Errorf("openai gateway is unavailable")
		return
	}
	status, _, body, err := inst.HandleHTTPRequest(ctx, http.MethodGet, runtimeHashPath, "", nil, nil)
	if err != nil {
		err = fmt.Errorf("query openai runtime cache stats: %w", err)
		return
	}
	if status != http.StatusOK {
		err = fmt.Errorf("query openai runtime cache stats: status %d", status)
		return
	}
	var stats runtimeCacheStatsResponse
	if err = json.Unmarshal(body, &stats); err != nil {
		err = fmt.Errorf("decode openai runtime cache stats: %w", err)
		return
	}
	return stats.TextRejection.Size, stats.TextRejection.Capacity,
		stats.TextRejection.CybersecurityRisk, stats.TextRejection.InvalidPrompt,
		stats.CyberRejection.Size, stats.CyberRejection.Capacity,
		stats.PromptRejection.Size, stats.PromptRejection.Capacity,
		stats.ImageRejection.Size, stats.ImageRejection.Capacity,
		stats.EncryptedContent.Size, stats.EncryptedContent.Capacity,
		nil
}
