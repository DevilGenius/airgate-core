package bridge

import (
	"bytes"
	"encoding/json"
	"errors"

	"github.com/DevilGenius/airgate-sdk/protocol"
	"github.com/DevilGenius/airgate-sdk/protocol/generation"
)

// Inspect reads the native envelope after Normalize. Unknown extensions stay
// on the wire; unknown token counts are never estimated from request bytes.
func Inspect(fields map[string]json.RawMessage) (string, bool, protocol.Requirements, error) {
	var model string
	var stream bool
	var r protocol.Requirements
	if json.Unmarshal(fields["model"], &model) != nil || model == "" {
		return "", false, r, errors.New("request requires a model and JSON object")
	}
	if v, ok := fields["stream"]; ok && json.Unmarshal(v, &stream) != nil {
		return "", false, r, errors.New("invalid stream flag")
	}
	_, limit, err := generation.OutputLimit(fields)
	if err != nil {
		return "", false, r, err
	}
	r.MaxOutputTokens = limit
	for _, field := range []struct{ key, feature string }{{"tools", "tools"}, {"tool_choice", "tool_choice"}, {"parallel_tool_calls", "parallel_tools"}, {"service_tier", "service_tier"}} {
		if v, ok := fields[field.key]; ok && !bytes.Equal(v, []byte("null")) {
			r.Features = append(r.Features, field.feature)
		}
	}
	if raw := fields["tool_choice"]; len(raw) > 0 && !bytes.HasPrefix(bytes.TrimSpace(raw), []byte(`"`)) {
		var choice struct {
			Disable *bool `json:"disable_parallel_tool_use"`
		}
		if json.Unmarshal(raw, &choice) != nil {
			return "", false, r, errors.New("invalid tool_choice")
		}
		if choice.Disable != nil && fields["parallel_tool_calls"] == nil {
			r.Features = append(r.Features, "parallel_tools")
		}
	}
	if raw := fields["tools"]; bytes.Contains(raw, []byte("strict")) {
		var tools []struct {
			Strict   bool `json:"strict"`
			Function struct {
				Strict bool `json:"strict"`
			} `json:"function"`
		}
		if json.Unmarshal(raw, &tools) != nil {
			return "", false, r, errors.New("invalid tool definition")
		}
		for _, tool := range tools {
			if tool.Strict || tool.Function.Strict {
				r.Features = append(r.Features, "strict_tools")
				break
			}
		}
	}
	if hasImage(fields["input"]) || hasImage(fields["messages"]) {
		r.Features = append(r.Features, "image")
	}
	return model, stream, r, nil
}

// RewriteModel projects a complete upstream document to the public model.
func RewriteModel(data []byte, model string) ([]byte, error) {
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(data, &fields); err != nil || fields == nil {
		return nil, errors.New("invalid native response object")
	}
	return rewriteModelFields(fields, model)
}

func rewriteModelFields(fields map[string]json.RawMessage, model string) ([]byte, error) {
	if _, exists := fields["model"]; exists {
		fields["model"], _ = json.Marshal(model)
	}
	for _, key := range []string{"response", "message"} {
		if nested := fields[key]; len(nested) > 0 && nested[0] == '{' {
			patched, err := RewriteModel(nested, model)
			if err != nil {
				return nil, err
			}
			fields[key] = patched
		}
	}
	return json.Marshal(fields)
}

// RewriteSSE preserves event metadata and identifies the start of terminal
// output. The caller decides when to commit it to the client.
func RewriteSSE(frame []byte, model string) ([]byte, bool, error) {
	lines := bytes.Split(frame, []byte("\n"))
	var payload [][]byte
	first := -1
	for i, line := range lines {
		if bytes.HasPrefix(line, []byte("data:")) {
			if first < 0 {
				first = i
			}
			payload = append(payload, bytes.TrimSpace(line[5:]))
			lines[i] = nil
		}
	}
	if first < 0 {
		return frame, false, nil
	}
	data := bytes.Join(payload, []byte("\n"))
	if bytes.Equal(data, []byte("[DONE]")) {
		return frame, true, nil
	}
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(data, &fields); err != nil || fields == nil {
		return nil, false, errors.New("invalid native SSE event")
	}
	patched, err := rewriteModelFields(fields, model)
	if err != nil {
		return nil, false, err
	}
	var kind string
	if raw := fields["type"]; len(raw) > 0 {
		_ = json.Unmarshal(raw, &kind)
	}
	terminal := kind == "response.completed" || kind == "response.done" || kind == "response.incomplete" || kind == "message_stop"
	if choices := fields["choices"]; len(choices) > 0 && bytes.Contains(choices, []byte("finish_reason")) {
		var items []struct {
			Reason string `json:"finish_reason"`
		}
		if json.Unmarshal(choices, &items) == nil {
			for _, choice := range items {
				terminal = terminal || choice.Reason != ""
			}
		}
	}
	lines[first] = append([]byte("data: "), patched...)
	var result bytes.Buffer
	for i, line := range lines {
		if line == nil {
			continue
		}
		result.Write(line)
		if i < len(lines)-1 {
			result.WriteByte('\n')
		}
	}
	return result.Bytes(), terminal, nil
}
