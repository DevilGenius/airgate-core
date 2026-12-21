package bridge

import (
	"bytes"
	"encoding/json/jsontext"
	"encoding/json/v2"
	"errors"
	"slices"

	"github.com/DevilGenius/airgate-sdk/protocol"
	"github.com/DevilGenius/airgate-sdk/protocol/generation"
)

// Inspect reads the native envelope after Normalize. Unknown extensions stay
// on the wire; unknown token counts are never estimated from request bytes.
func Inspect(fields map[string]jsontext.Value) (string, bool, protocol.Requirements, error) {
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
	add := func(feature string) {
		if !slices.Contains(r.Features, feature) {
			r.Features = append(r.Features, feature)
		}
	}
	if needsStructuredOutput(fields) {
		add("structured_output")
	}
	rawGC := fields["generationConfig"]
	if len(rawGC) == 0 {
		rawGC = fields["generation_config"]
	}
	if rawGC.Kind() == '{' {
		var gc struct {
			MaxCamel        *int64    `json:"maxOutputTokens"`
			MaxSnake        *int64    `json:"max_output_tokens"`
			Mime            string    `json:"responseMimeType"`
			MimeSnake       string    `json:"response_mime_type"`
			Schema          *struct{} `json:"responseSchema"`
			SchemaSnake     *struct{} `json:"response_schema"`
			JSONSchema      *struct{} `json:"responseJsonSchema"`
			JSONSchemaSnake *struct{} `json:"response_json_schema"`
		}
		if json.Unmarshal(rawGC, &gc) == nil {
			if gc.Mime == "application/json" || gc.MimeSnake == "application/json" || gc.Schema != nil || gc.SchemaSnake != nil || gc.JSONSchema != nil || gc.JSONSchemaSnake != nil {
				add("structured_output")
			}
			if r.MaxOutputTokens == nil && gc.MaxCamel != nil && *gc.MaxCamel > 0 {
				r.MaxOutputTokens = gc.MaxCamel
			} else if r.MaxOutputTokens == nil && gc.MaxSnake != nil && *gc.MaxSnake > 0 {
				r.MaxOutputTokens = gc.MaxSnake
			}
		}
	}
	for _, field := range []struct{ key, feature string }{{"tools", "tools"}, {"tool_choice", "tool_choice"}, {"toolConfig", "tool_choice"}, {"tool_config", "tool_choice"}, {"parallel_tool_calls", "parallel_tools"}, {"service_tier", "service_tier"}} {
		if v, ok := fields[field.key]; ok && !bytes.Equal(v, []byte("null")) {
			add(field.feature)
		}
	}
	if bytes.Equal(fields["parallel_tool_calls"], []byte("false")) {
		add("disable_parallel_tools")
	}
	if raw := fields["mcp_servers"]; len(raw) > 0 && raw.Kind() != 'n' {
		add("mcp")
	}
	if raw := fields["web_search_options"]; len(raw) > 0 && raw.Kind() != 'n' {
		add("search")
	}
	if raw := fields["tool_choice"]; len(raw) > 0 && !bytes.HasPrefix(bytes.TrimSpace(raw), []byte(`"`)) {
		var choice struct {
			toolDeclaration
			Disable *bool `json:"disable_parallel_tool_use"`
		}
		if json.Unmarshal(raw, &choice) != nil {
			return "", false, r, errors.New("invalid tool_choice")
		}
		inspectTools([]toolDeclaration{choice.toolDeclaration}, add)
		if choice.Disable != nil {
			add("parallel_tools")
			if *choice.Disable {
				add("disable_parallel_tools")
			}
		}
	}
	if choice := fields["tool_choice"]; len(choice) > 0 && choice[0] == '"' {
		var kind string
		if json.Unmarshal(choice, &kind) == nil {
			inspectTools([]toolDeclaration{{Type: kind}}, add)
		}
	}
	if raw := fields["tools"]; len(raw) > 0 {
		var tools []struct {
			toolDeclaration
			Strict   bool `json:"strict"`
			Function struct {
				Strict bool `json:"strict"`
			} `json:"function"`
			GoogleSearch   jsontext.Value `json:"googleSearch"`
			GoogleSearchSn jsontext.Value `json:"google_search"`
			CodeExec       jsontext.Value `json:"codeExecution"`
			CodeExecSn     jsontext.Value `json:"code_execution"`
		}
		if json.Unmarshal(raw, &tools) != nil {
			return "", false, r, errors.New("invalid tool definition")
		}
		for _, tool := range tools {
			inspectTools([]toolDeclaration{tool.toolDeclaration}, add)
			if tool.Strict || tool.Function.Strict {
				add("strict_tools")
			}
			if len(tool.GoogleSearch) > 0 || len(tool.GoogleSearchSn) > 0 {
				add("search")
			}
			if len(tool.CodeExec) > 0 || len(tool.CodeExecSn) > 0 {
				add("code_interpreter")
			}
		}
	}
	for _, key := range []string{"messages", "input"} {
		if err := inspectContent(fields[key], add); err != nil {
			return "", false, r, err
		}
	}
	if err := inspectGeminiContents(fields["contents"], add); err != nil {
		return "", false, r, err
	}
	if raw := fields["audio"]; len(raw) > 0 && !bytes.Equal(raw, []byte("null")) {
		add("audio")
	}
	if raw := fields["modalities"]; len(raw) > 0 {
		var types []string
		if json.Unmarshal(raw, &types) != nil {
			return "", false, r, errors.New("invalid modalities")
		}
		for _, kind := range types {
			if kind == "audio" || kind == "video" {
				add(kind)
			}
		}
	}
	return model, stream, r, nil
}

// RewriteModel projects a complete upstream document to the public model.
func RewriteModel(data []byte, model string) ([]byte, error) {
	return (*NativeAnchor)(nil).RewriteModel(data, model)
}

func (a *NativeAnchor) RewriteModel(data []byte, model string) ([]byte, error) {
	var fields map[string]jsontext.Value
	if err := json.Unmarshal(data, &fields); err != nil || fields == nil {
		return nil, errors.New("invalid native response object")
	}
	if a != nil {
		a.observe("response.completed", fieldString(fields["id"]), fieldString(fields["status"]))
	}
	return rewriteModelFields(fields, model)
}

func rewriteModelFields(fields map[string]jsontext.Value, model string) ([]byte, error) {
	for _, key := range []string{"model", "modelVersion"} {
		if _, exists := fields[key]; exists {
			raw, err := json.Marshal(model)
			if err != nil {
				return nil, err
			}
			fields[key] = raw
		}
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
	return (*NativeAnchor)(nil).RewriteSSE(frame, model)
}

func (a *NativeAnchor) RewriteSSE(frame []byte, model string) ([]byte, bool, error) {
	data := generation.SSEData(frame)
	if data == nil {
		return frame, false, nil
	}
	if bytes.Equal(bytes.TrimSpace(data), []byte("[DONE]")) {
		return frame, true, nil
	}
	var fields map[string]jsontext.Value
	if err := json.Unmarshal(data, &fields); err != nil || fields == nil {
		return nil, false, errors.New("invalid native SSE event")
	}
	var kind string
	if raw := fields["type"]; len(raw) > 0 {
		_ = json.Unmarshal(raw, &kind)
	}
	terminal := kind == "response.completed" || kind == "response.done" || kind == "response.incomplete" || kind == "image_generation.completed" || kind == "image_edit.completed" || kind == "message_stop"
	if a != nil && (terminal || kind == "response.created" || kind == "response.failed" || kind == "error") {
		var response struct {
			ID     string `json:"id"`
			Status string `json:"status"`
		}
		if raw := fields["response"]; raw != nil && json.Unmarshal(raw, &response) != nil {
			a.invalid = true
		}
		a.observe(kind, response.ID, response.Status)
	}
	if choices := fields["choices"]; len(choices) > 0 && (bytes.Contains(choices, []byte("finish_reason")) || bytes.Contains(choices, []byte(`\u`))) {
		var items []struct {
			Reason string `json:"finish_reason"`
		}
		if json.Unmarshal(choices, &items) == nil {
			for _, choice := range items {
				terminal = terminal || choice.Reason != ""
			}
		}
	}
	if cands := fields["candidates"]; len(cands) > 0 && (bytes.Contains(cands, []byte("finishReason")) || bytes.Contains(cands, []byte(`\u`))) {
		var items []struct {
			Reason string `json:"finishReason"`
		}
		if json.Unmarshal(cands, &items) == nil {
			for _, cand := range items {
				terminal = terminal || cand.Reason != ""
			}
		}
	}
	// Most deltas carry no model. Keep their original framing and JSON bytes.
	if fields["model"] == nil && fields["modelVersion"] == nil && fields["response"] == nil && fields["message"] == nil {
		return frame, terminal, nil
	}
	patched, err := rewriteModelFields(fields, model)
	if err != nil {
		return nil, false, err
	}
	var result bytes.Buffer
	result.Grow(len(frame))
	for line := range bytes.SplitAfterSeq(frame, []byte("\n")) {
		if !bytes.HasPrefix(line, []byte("data:")) {
			result.Write(line)
			continue
		}
		if patched != nil {
			result.WriteString("data: ")
			result.Write(patched)
			result.Write(line[len(bytes.TrimRight(line, "\r\n")):])
			patched = nil
		}
	}
	return result.Bytes(), terminal, nil
}
