package bridge

import (
	"strings"

	"github.com/DevilGenius/airgate-sdk/protocol"
)

// ---- OpenAI Chat Completions codec ------------------------------------------

func parseChatRequest(m object) (*irRequest, error) {
	if m["input"] != nil || m["instructions"] != nil {
		return nil, unsupported("ambiguous input")
	}
	req := &irRequest{
		Model:       str(m["model"]),
		Stream:      m["stream"],
		Temperature: m["temperature"],
		TopP:        m["top_p"],
		Stop:        parseStopField(m["stop"]),
		ServiceTier:    m["service_tier"],
		Store:          m["store"],
		User:           m["user"],
		PromptCacheKey: strings.TrimSpace(str(m["prompt_cache_key"])),
	}
	only(m, "messages", "max_tokens", "max_completion_tokens", "max_output_tokens", "tools", "tool_choice", "parallel_tool_calls", "reasoning", "reasoning_effort", "output_config", "thinking")
	req.MaxTokens = firstNonNil(m["max_completion_tokens"], m["max_tokens"], m["max_output_tokens"])
	if m["parallel_tool_calls"] != nil {
		b, ok := m["parallel_tool_calls"].(bool)
		if !ok {
			return nil, unsupported("parallel_tool_calls")
		}
		req.ParallelTools = &b
	}
	extractCommonEffort(m, req)

	// Tools
	declared, err := parseChatTools(m, req)
	if err != nil {
		return nil, err
	}
	if err := parseOpenAIToolChoice(m, req, declared); err != nil {
		return nil, err
	}

	// Messages
	rawMsgs := list(m["messages"])
	if len(rawMsgs) == 0 {
		return nil, unsupported("empty history")
	}
	req.Messages = make([]irMessage, 0, len(rawMsgs))
	var instructions []string
	for _, v := range rawMsgs {
		item := obj(v)
		only(item, "role", "content", "type", "tool_call_id", "tool_calls", "status", "id")
		role := str(item["role"])
		if role == "tool" {
			id := str(item["tool_call_id"])
			if id == "" {
				return nil, unsupported("tool result")
			}
			text, imgs, err := parseOpenAIToolResultContent(item["content"], "chat")
			if err != nil {
				return nil, err
			}
			req.Messages = append(req.Messages, irMessage{
				Role:  "user",
				Parts: []irPart{{Kind: kindToolResult, CallID: id, Text: text, Images: imgs}},
			})
			continue
		}
		if role == "system" || role == "developer" {
			if len(req.Messages) != 0 {
				return nil, unsupported("mid-conversation instructions")
			}
			text, err := extractTextOnlyContent(item["content"])
			if err != nil {
				return nil, err
			}
			instructions = append(instructions, text)
			continue
		}
		if role != "user" && role != "assistant" {
			return nil, unsupported("message role")
		}
		var parts []irPart
		if text, ok := item["content"].(string); ok {
			parts = append(parts, irPart{Kind: kindText, Text: text})
		} else if blocks := list(item["content"]); blocks != nil {
			for _, b := range blocks {
				p := obj(b)
				switch p["type"] {
				case "text", "input_text", "output_text":
					only(p, "type", "text")
					text, ok := p["text"].(string)
					if !ok {
						return nil, unsupported("text block")
					}
					parts = append(parts, irPart{Kind: kindText, Text: text})
				case "image_url":
					if role != "user" {
						return nil, unsupported("image role")
					}
					only(p, "type", "image_url")
					u := obj(p["image_url"])
					if u == nil {
						return nil, unsupported("image_url")
					}
					only(u, "url", "detail")
					img, err := parseImageURI(str(u["url"]), str(u["detail"]))
					if err != nil {
						return nil, err
					}
					parts = append(parts, img)
				default:
					return nil, unsupported("content block")
				}
			}
		} else if len(list(item["tool_calls"])) == 0 {
			return nil, unsupported("message content")
		}
		if item["tool_calls"] != nil {
			if role != "assistant" || list(item["tool_calls"]) == nil {
				return nil, unsupported("tool calls")
			}
			for _, rawCall := range list(item["tool_calls"]) {
				t := obj(rawCall)
				if t["type"] != "function" {
					return nil, unsupported("tool call type")
				}
				f := obj(t["function"])
				id, name := str(t["id"]), str(f["name"])
				if id == "" || name == "" {
					return nil, unsupported("tool identity")
				}
				parts = append(parts, irPart{Kind: kindToolCall, ID: id, Name: name, Arguments: str(f["arguments"])})
			}
		}
		if len(parts) > 0 {
			req.Messages = append(req.Messages, irMessage{Role: role, Parts: parts})
		}
	}
	if len(instructions) > 0 {
		req.System = strings.Join(instructions, "\n\n")
	}
	return req, nil
}

func parseChatTools(m object, req *irRequest) (map[string]bool, error) {
	if m["tools"] != nil && list(m["tools"]) == nil {
		return nil, unsupported("tools")
	}
	declared := make(map[string]bool)
	for _, v := range list(m["tools"]) {
		t := obj(v)
		if t["type"] != "function" {
			return nil, unsupported("tool type")
		}
		only(t, "type", "function")
		fn := obj(t["function"])
		if fn == nil || str(fn["name"]) == "" {
			return nil, unsupported("tool definition")
		}
		only(fn, "name", "description", "parameters", "input_schema", "strict")
		if fn["input_schema"] != nil {
			return nil, unsupported("input_schema")
		}
		tool, err := parseToolDef(fn, declared)
		if err != nil {
			return nil, err
		}
		req.Tools = append(req.Tools, tool)
	}
	return declared, nil
}

func buildChatRequest(r *irRequest) (object, error) {
	dst := object{}
	if r.Model != "" {
		dst["model"] = r.Model
	}
	if r.Stream != nil {
		dst["stream"] = r.Stream
	}
	if r.Temperature != nil {
		dst["temperature"] = r.Temperature
	}
	if r.TopP != nil {
		dst["top_p"] = r.TopP
	}
	if len(r.Stop) > 0 {
		dst["stop"] = r.Stop
	}
	if r.ServiceTier != nil {
		dst["service_tier"] = r.ServiceTier
	}
	if r.Store != nil {
		dst["store"] = r.Store
	}
	if r.User != nil {
		dst["user"] = r.User
	}
	if r.PromptCacheKey != "" {
		dst["prompt_cache_key"] = r.PromptCacheKey
	}
	if r.ParallelTools != nil {
		dst["parallel_tool_calls"] = *r.ParallelTools
	}
	if r.MaxTokens != nil {
		dst["max_completion_tokens"] = r.MaxTokens
	}
	if r.Effort != "" {
		dst["reasoning_effort"] = r.Effort
	}

	// Tools
	if len(r.Tools) > 0 {
		tools := make([]any, 0, len(r.Tools))
		for _, t := range r.Tools {
			fn := object{"name": t.Name}
			if t.Description != "" {
				fn["description"] = t.Description
			}
			if t.Schema != nil {
				fn["parameters"] = t.Schema
			}
			if t.Strict != nil {
				fn["strict"] = *t.Strict
			}
			tools = append(tools, object{"type": "function", "function": fn})
		}
		dst["tools"] = tools
	}
	switch r.ToolChoice.Mode {
	case "auto", "none", "required":
		dst["tool_choice"] = r.ToolChoice.Mode
	case "tool":
		dst["tool_choice"] = object{"type": "function", "function": object{"name": r.ToolChoice.Name}}
	}

	// Messages
	history := make([]any, 0, len(r.Messages)+1)
	if r.System != "" {
		history = append(history, object{"role": "system", "content": r.System})
	}
	for _, m := range r.Messages {
		if m.Role == "assistant" {
			var textParts []string
			var calls []any
			for _, p := range m.Parts {
				switch p.Kind {
				case kindText:
					textParts = append(textParts, p.Text)
				case kindFile:
					textParts = append(textParts, attachmentText(p))
				case kindToolCall:
					wire, err := (call{ID: p.ID, Name: p.Name, Arguments: p.Arguments}).wire("chat")
					if err != nil {
						return nil, err
					}
					calls = append(calls, wire)
				case kindThinking:
					// Do not replay unsigned thinking across protocols.
				}
			}
			if len(textParts) == 0 && len(calls) == 0 {
				continue
			}
			msg := object{"role": "assistant"}
			if len(textParts) > 0 {
				msg["content"] = strings.Join(textParts, "")
			} else {
				msg["content"] = nil
			}
			if len(calls) > 0 {
				msg["tool_calls"] = calls
			}
			history = append(history, msg)
			continue
		}

		// User / tool result turn
		var userBlocks []any
		hasNonText := false
		var textOnly []string
		flushUser := func() {
			if len(userBlocks) == 0 {
				return
			}
			if !hasNonText && len(textOnly) == 1 {
				history = append(history, object{"role": "user", "content": textOnly[0]})
			} else if !hasNonText {
				history = append(history, object{"role": "user", "content": strings.Join(textOnly, "\n")})
			} else {
				history = append(history, object{"role": "user", "content": userBlocks})
			}
			userBlocks = nil
			textOnly = nil
			hasNonText = false
		}
		for _, p := range m.Parts {
			switch p.Kind {
			case kindToolResult:
				flushUser()
				if p.CallID == "" {
					return nil, unsupported("tool result")
				}
				if len(p.Images) > 0 {
					return nil, unsupported("tool result image")
				}
				out := p.Text
				if p.IsError {
					out = "[tool_error] " + out
				}
				history = append(history, object{"role": "tool", "tool_call_id": p.CallID, "content": out})
			case kindText:
				userBlocks = append(userBlocks, object{"type": "text", "text": p.Text})
				textOnly = append(textOnly, p.Text)
			case kindFile:
				t := attachmentText(p)
				userBlocks = append(userBlocks, object{"type": "text", "text": t})
				textOnly = append(textOnly, t)
			case kindImage:
				img := object{"url": p.dataURI()}
				if p.Detail != "" {
					img["detail"] = p.Detail
				}
				userBlocks = append(userBlocks, object{"type": "image_url", "image_url": img})
				hasNonText = true
			}
		}
		flushUser()
	}
	dst["messages"] = history
	return dst, nil
}

// ---- Chat response decode / encode ------------------------------------------

func readChatDoc(r *Response, m object) error {
	choices := list(m["choices"])
	if len(choices) != 1 {
		return unsupported("choice count")
	}
	choice := obj(choices[0])
	msg := obj(choice["message"])
	if msg == nil || msg["content"] != nil && str(msg["content"]) == "" && msg["content"] != "" {
		return unsupported("chat message")
	}
	r.reason = str(choice["finish_reason"])
	if msg["refusal"] != nil || r.reason == "content_filter" {
		return unsupported("refusal")
	}
	if think := chatMessageReasoning(msg); think != "" {
		r.appendReasoning(think)
	}
	r.text.WriteString(str(msg["content"]))
	for _, v := range list(msg["tool_calls"]) {
		t := obj(v)
		f := obj(t["function"])
		r.calls = append(r.calls, call{str(t["id"]), str(f["name"]), str(f["arguments"])})
	}
	return nil
}

func consumeChatEvent(r *Response, m object) (bool, error) {
	r.metadata(m)
	for _, v := range list(m["choices"]) {
		c := obj(v)
		if number(c["index"]) != 0 {
			return false, unsupported("multiple choices")
		}
		if s := str(c["finish_reason"]); s != "" {
			if s == "content_filter" {
				return false, unsupported("refusal")
			}
			r.reason = s
		}
		d := obj(c["delta"])
		if d["refusal"] != nil {
			return false, unsupported("refusal")
		}
		if think := chatMessageReasoning(d); think != "" {
			r.appendReasoning(think)
		}
		r.text.WriteString(str(d["content"]))
		for _, part := range list(d["tool_calls"]) {
			t := obj(part)
			f := obj(t["function"])
			if err := r.appendTool(number(t["index"]), str(t["id"]), str(f["name"]), str(f["arguments"])); err != nil {
				return false, err
			}
		}
	}
	return false, nil
}

func buildChatDoc(r *Response, m object, text, reasoning, reason string, tools []any) object {
	msg := object{"role": "assistant", "content": text}
	if reasoning != "" {
		msg["reasoning_content"] = reasoning
	}
	if tools != nil {
		msg["tool_calls"] = tools
	}
	m["object"] = "chat.completion"
	m["created"] = r.created
	m["choices"] = []any{object{"index": 0, "finish_reason": reason, "message": msg}}
	return m
}

func (r *Response) finishChatStream(emit emitEvent, m object) {
	choice := obj(list(m["choices"])[0])
	tools := list(obj(choice["message"])["tool_calls"])
	for i, t := range tools {
		obj(t)["index"] = i
	}
	if len(tools) > 0 {
		emit("", r.chat(object{"tool_calls": tools}, nil))
	}
	last := r.chat(object{}, choice["finish_reason"])
	last["usage"] = r.usage()
	emit("", last)
}

// ---- Shared OpenAI/Chat helpers ---------------------------------------------

func firstNonNil(vals ...any) any {
	for _, v := range vals {
		if v != nil {
			return v
		}
	}
	return nil
}

func extractCommonEffort(m object, req *irRequest) {
	if s := normalizeEffort(str(m["reasoning_effort"])); s != "" {
		req.Effort = s
	}
	if th := obj(m["thinking"]); th != nil {
		switch str(th["type"]) {
		case "enabled", "adaptive":
			req.WantReasoning = true
			if req.Effort == "" && th["budget_tokens"] != nil {
				if n, ok := th["budget_tokens"].(protocol.JSONNumber); ok {
					if b, err := n.Int64(); err == nil && b > 0 {
						req.WantReasoning = true
					}
				}
			}
		case "disabled":
			req.WantReasoning = false
		}
	}
	for _, key := range []string{"reasoning", "output_config"} {
		if v := m[key]; v != nil {
			o := obj(v)
			if o == nil {
				continue
			}
			if key == "reasoning" {
				req.WantReasoning = true
			}
			only(o, "effort")
			if s := normalizeEffort(str(o["effort"])); s != "" && req.Effort == "" {
				req.Effort = s
			}
		}
	}
}

func parseToolDef(t object, declared map[string]bool) (irTool, error) {
	name := str(t["name"])
	if declared[name] {
		return irTool{}, unsupported("duplicate tool name")
	}
	declared[name] = true
	var strict *bool
	if t["strict"] != nil {
		b, ok := t["strict"].(bool)
		if !ok {
			return irTool{}, unsupported("tool strict")
		}
		strict = &b
	}
	schema, err := validateToolSchema(t["parameters"])
	if err != nil {
		return irTool{}, err
	}
	return irTool{
		Name:        name,
		Description: str(t["description"]),
		Schema:      schema,
		Strict:      strict,
	}, nil
}

func parseOpenAIToolChoice(m object, req *irRequest, declared map[string]bool) error {
	v := m["tool_choice"]
	if v == nil {
		return nil
	}
	choice, name := str(v), ""
	if t := obj(v); t != nil {
		delete(t, "disable_parallel_tool_use")
		only(t, "type", "name", "function")
		choice = str(t["type"])
		name = str(t["name"])
		if f := obj(t["function"]); f != nil {
			if name != "" {
				return unsupported("tool_choice function")
			}
			only(f, "name")
			name = str(f["name"])
		}
	}
	switch choice {
	case "any":
		choice = "required"
	case "required", "auto", "none":
	case "tool", "function":
		if name == "" {
			return unsupported("tool name")
		}
	default:
		return unsupported("tool_choice")
	}
	if choice == "required" && len(req.Tools) == 0 || name != "" && (!declared[name] || choice != "function" && choice != "tool") {
		return unsupported("unavailable tool_choice")
	}
	if name != "" {
		req.ToolChoice = irToolChoice{Mode: "tool", Name: name}
	} else {
		req.ToolChoice = irToolChoice{Mode: choice}
	}
	return nil
}

func extractTextOnlyContent(v any) (string, error) {
	if s, ok := v.(string); ok {
		return s, nil
	}
	blocks := list(v)
	if blocks == nil {
		return "", unsupported("message content")
	}
	var texts []string
	for _, b := range blocks {
		p := obj(b)
		switch p["type"] {
		case "text", "input_text", "output_text":
			only(p, "type", "text")
			t, ok := p["text"].(string)
			if !ok {
				return "", unsupported("text block")
			}
			texts = append(texts, t)
		default:
			return "", unsupported("content block")
		}
	}
	return strings.Join(texts, "\n"), nil
}

func parseOpenAIToolResultContent(result any, in protocol.ID) (string, []irPart, error) {
	if s, ok := result.(string); ok {
		return s, nil, nil
	}
	blocks := list(result)
	if blocks == nil {
		return "", nil, unsupported("tool result")
	}
	var texts []string
	var imgs []irPart
	for _, v := range blocks {
		p := obj(v)
		switch p["type"] {
		case "text", "input_text":
			only(p, "type", "text")
			text, ok := p["text"].(string)
			if !ok || (in == "responses") != (p["type"] == "input_text") {
				return "", nil, unsupported("tool result text")
			}
			texts = append(texts, text)
		case "input_image":
			if in != "responses" {
				return "", nil, unsupported("tool result block")
			}
			only(p, "type", "image_url", "detail")
			img, err := parseImageURI(str(p["image_url"]), str(p["detail"]))
			if err != nil {
				return "", nil, err
			}
			imgs = append(imgs, img)
		case "image_url":
			if in != "chat" {
				return "", nil, unsupported("tool result block")
			}
			only(p, "type", "image_url")
			u := obj(p["image_url"])
			if u == nil {
				return "", nil, unsupported("image_url")
			}
			only(u, "url", "detail")
			img, err := parseImageURI(str(u["url"]), str(u["detail"]))
			if err != nil {
				return "", nil, err
			}
			imgs = append(imgs, img)
		default:
			return "", nil, unsupported("tool result block")
		}
	}
	return strings.Join(texts, "\n"), imgs, nil
}
