package plugin

import (
	"encoding/json/jsontext"
)

// parsedRequest 从 JSON body 提取的请求元信息。
type parsedRequest struct {
	Model               string
	Stream              bool
	SessionID           string
	ConversationID      string
	PromptCacheKey      string
	PreviousResponseID  string
	HasToolOutput       bool
	HasToolCallContext  bool
	HasEncryptedContent bool
	HasCompactionReplay bool
	ReasoningEffort     string // 归一化后的客户端推理强度；缺省或未知值为空
}

// requestFields 一次性 Unmarshal 的 JSON 字段结构。
type requestFields struct {
	Model    string `json:"model"`
	Stream   bool   `json:"stream"`
	Metadata struct {
		UserID string `json:"user_id"`
	} `json:"metadata"`
	PromptCacheKey     string         `json:"prompt_cache_key"`
	ConversationID     string         `json:"conversation_id"`
	PreviousResponseID string         `json:"previous_response_id"`
	Input              jsontext.Value `json:"input"`
	Messages           jsontext.Value `json:"messages"`
	ReasoningEffort    string         `json:"reasoning_effort"`
	Reasoning          *struct {
		Effort string `json:"effort"`
	} `json:"reasoning"`
	OutputConfig *struct {
		Effort string `json:"effort"`
	} `json:"output_config"`
}
