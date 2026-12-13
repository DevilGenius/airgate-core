package plugin

import (
	"bytes"
	"encoding/json/jsontext"
	"encoding/json/v2"

	"fmt"
	"io"

	"mime"
	"mime/multipart"

	"net/http"
	"slices"

	"strings"
)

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

func analyzeResponsesInputSignals(raw jsontext.Value) continuationSignals {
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

func analyzeMessagesSignals(raw jsontext.Value) continuationSignals {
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
