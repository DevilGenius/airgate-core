package bridge

import (
	"encoding/json/v2"
	"strings"
)

// ---- Anthropic Messages API codec -------------------------------------------

func parseMessagesRequest(m object) (*irRequest, error) {
	if m["input"] != nil || m["instructions"] != nil {
		return nil, unsupported("ambiguous input")
	}
	req := &irRequest{
		Model:       str(m["model"]),
		Stream:      m["stream"],
		Temperature: m["temperature"],
		TopP:        m["top_p"],
		Stop:        parseStopField(m["stop_sequences"]),
	}
	only(m, "messages", "system", "max_tokens", "max_completion_tokens", "max_output_tokens", "tools", "tool_choice", "reasoning", "reasoning_effort", "output_config", "thinking")
	req.MaxTokens = firstNonNil(m["max_tokens"], m["max_completion_tokens"], m["max_output_tokens"])
	extractCommonEffort(m, req)

	// Tools (honoring Claude Code deferred tool discovery)
	if m["tools"] != nil && list(m["tools"]) == nil {
		return nil, unsupported("tools")
	}
	active := discoveredTools(m)
	declared := make(map[string]bool)
	for _, v := range list(m["tools"]) {
		t := obj(v)
		deferLoading, err := deferred(t)
		if err != nil {
			return nil, err
		}
		if deferLoading && !active[str(t["name"])] && (t["type"] == nil || t["type"] == "custom") {
			continue
		}
		if (t["type"] != nil && t["type"] != "custom") || str(t["name"]) == "" {
			return nil, unsupported("tool definition")
		}
		only(t, "type", "name", "description", "parameters", "input_schema", "strict")
		if t["parameters"] != nil || t["input_schema"] == nil {
			return nil, unsupported("input_schema")
		}
		t["parameters"] = t["input_schema"]
		delete(t, "input_schema")
		tool, err := parseToolDef(t, declared)
		if err != nil {
			return nil, err
		}
		req.Tools = append(req.Tools, tool)
	}

	// Tool choice + disable_parallel_tool_use
	if v := m["tool_choice"]; v != nil {
		choice, name := str(v), ""
		if t := obj(v); t != nil {
			if flag := t["disable_parallel_tool_use"]; flag != nil {
				disable, ok := flag.(bool)
				if !ok || t["type"] == "none" {
					return nil, unsupported("disable_parallel_tool_use")
				}
				parallel := !disable
				req.ParallelTools = &parallel
			}
			only(t, "type", "name", "function")
			choice = str(t["type"])
			name = str(t["name"])
			if f := obj(t["function"]); f != nil {
				if name != "" {
					return nil, unsupported("tool_choice function")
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
				return nil, unsupported("tool name")
			}
		default:
			return nil, unsupported("tool_choice")
		}
		if choice == "required" && len(req.Tools) == 0 || name != "" && (!declared[name] || choice != "function" && choice != "tool") {
			return nil, unsupported("unavailable tool_choice")
		}
		if name != "" {
			req.ToolChoice = irToolChoice{Mode: "tool", Name: name}
		} else {
			req.ToolChoice = irToolChoice{Mode: choice}
		}
	}

	// System prompt
	var instructions []string
	if sys := m["system"]; sys != nil {
		if s, ok := sys.(string); ok {
			instructions = append(instructions, s)
		} else if blocks := list(sys); blocks != nil {
			for _, v := range blocks {
				p := obj(v)
				if p["type"] != "text" {
					return nil, unsupported("system block")
				}
				only(p, "type", "text")
				text, ok := p["text"].(string)
				if !ok {
					return nil, unsupported("system text")
				}
				instructions = append(instructions, text)
			}
		} else {
			return nil, unsupported("system")
		}
	}

	// Messages
	rawMsgs := list(m["messages"])
	if len(rawMsgs) == 0 {
		return nil, unsupported("empty history")
	}
	req.Messages = make([]irMessage, 0, len(rawMsgs))
	for _, v := range rawMsgs {
		item := obj(v)
		only(item, "role", "content", "type", "id")
		role := str(item["role"])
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
				case "text":
					only(p, "type", "text")
					text, ok := p["text"].(string)
					if !ok {
						return nil, unsupported("text block")
					}
					parts = append(parts, irPart{Kind: kindText, Text: text})
				case "thinking", "redacted_thinking":
					// Anthropic thinking blocks cannot be replayed unsigned to other protocols.
				case "image":
					if role != "user" {
						return nil, unsupported("image role")
					}
					img, err := parseMessagesImage(p)
					if err != nil {
						return nil, err
					}
					parts = append(parts, img)
				case "tool_reference":
					if role != "user" {
						return nil, unsupported("tool reference")
					}
					text, err := referenceText(p)
					if err != nil {
						return nil, err
					}
					parts = append(parts, irPart{Kind: kindText, Text: text})
				case "tool_use":
					if role != "assistant" || obj(p["input"]) == nil {
						return nil, unsupported("tool input")
					}
					only(p, "type", "id", "name", "input")
					id, name := str(p["id"]), str(p["name"])
					if id == "" || name == "" {
						return nil, unsupported("tool identity")
					}
					args, _ := json.Marshal(p["input"], json.Deterministic(true))
					parts = append(parts, irPart{Kind: kindToolCall, ID: id, Name: name, Arguments: string(args)})
				case "tool_result":
					only(p, "type", "tool_use_id", "content", "is_error")
					failed, ok := p["is_error"].(bool)
					if role != "user" || (!ok && p["is_error"] != nil) {
						return nil, unsupported("tool_result")
					}
					id := str(p["tool_use_id"])
					if id == "" {
						return nil, unsupported("tool result")
					}
					text, imgs, err := parseMessagesToolResultContent(p["content"])
					if err != nil {
						return nil, err
					}
					parts = append(parts, irPart{Kind: kindToolResult, CallID: id, Text: text, IsError: failed, Images: imgs})
				default:
					return nil, unsupported("content block")
				}
			}
		} else {
			return nil, unsupported("message content")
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

func parseMessagesImage(p object) (irPart, error) {
	if p["type"] != "image" {
		return irPart{}, unsupported("image")
	}
	only(p, "type", "source")
	s := obj(p["source"])
	switch str(s["type"]) {
	case "url":
		only(s, "type", "url")
		uri := str(s["url"])
		if err := validateImageURL(uri); err != nil {
			return irPart{}, err
		}
		return irPart{Kind: kindImage, URL: uri}, nil
	case "base64":
		only(s, "type", "media_type", "data")
		mime, data := str(s["media_type"]), str(s["data"])
		if err := validateImageBase64(mime, data); err != nil {
			return irPart{}, err
		}
		return irPart{Kind: kindImage, MediaType: mime, Data: data}, nil
	default:
		return irPart{}, unsupported("image source")
	}
}

func parseMessagesToolResultContent(result any) (string, []irPart, error) {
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
		case "text":
			only(p, "type", "text")
			text, ok := p["text"].(string)
			if !ok {
				return "", nil, unsupported("tool result text")
			}
			texts = append(texts, text)
		case "tool_reference":
			text, err := referenceText(p)
			if err != nil {
				return "", nil, err
			}
			texts = append(texts, text)
		case "image":
			img, err := parseMessagesImage(p)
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

func buildMessagesImageBlock(p irPart) (object, error) {
	if p.Detail != "" && p.Detail != "auto" {
		return nil, unsupported("image detail")
	}
	var src object
	if p.Data != "" {
		mime := p.MediaType
		if mime == "" {
			mime = "image/png"
		}
		src = object{"type": "base64", "media_type": mime, "data": p.Data}
	} else {
		src = object{"type": "url", "url": p.URL}
	}
	return object{"type": "image", "source": src}, nil
}

func buildMessagesRequest(r *irRequest) (object, error) {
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
		dst["stop_sequences"] = r.Stop
	}
	if r.MaxTokens != nil {
		dst["max_tokens"] = r.MaxTokens
	}
	if r.System != "" {
		dst["system"] = r.System
	}
	if r.Effort != "" {
		dst["output_config"] = object{"effort": r.Effort}
	}

	// Tools
	if len(r.Tools) > 0 {
		tools := make([]any, 0, len(r.Tools))
		for _, t := range r.Tools {
			item := object{"name": t.Name}
			if t.Description != "" {
				item["description"] = t.Description
			}
			if t.Schema != nil {
				item["input_schema"] = t.Schema
			} else {
				item["input_schema"] = object{"type": "object", "properties": object{}}
			}
			if t.Strict != nil && *t.Strict {
				item["strict"] = true
			}
			tools = append(tools, item)
		}
		dst["tools"] = tools
	}
	var choice object
	switch r.ToolChoice.Mode {
	case "required":
		choice = object{"type": "any"}
	case "auto", "none":
		choice = object{"type": r.ToolChoice.Mode}
	case "tool":
		choice = object{"type": "tool", "name": r.ToolChoice.Name}
	}
	if r.ParallelTools != nil {
		if choice == nil {
			choice = object{"type": "auto"}
		}
		if choice["type"] != "none" {
			choice["disable_parallel_tool_use"] = !*r.ParallelTools
		}
	}
	if choice != nil {
		dst["tool_choice"] = choice
	}

	// Messages (merge consecutive same-role turns into block arrays, keeping block order intact)
	history := make([]any, 0, len(r.Messages))
	appendBlock := func(role string, block object) {
		if n := len(history); n > 0 {
			last := obj(history[n-1])
			if last["role"] == role {
				blocks := list(last["content"])
				if text, ok := last["content"].(string); ok {
					blocks = []any{object{"type": "text", "text": text}}
				}
				last["content"] = append(blocks, block)
				return
			}
		}
		history = append(history, object{"role": role, "content": []any{block}})
	}
	for _, m := range r.Messages {
		for _, p := range m.Parts {
			switch p.Kind {
			case kindText:
				if len(history) > 0 && obj(history[len(history)-1])["role"] == m.Role {
					appendBlock(m.Role, object{"type": "text", "text": p.Text})
				} else {
					history = append(history, object{"role": m.Role, "content": p.Text})
				}
			case kindFile:
				t := attachmentText(p)
				if len(history) > 0 && obj(history[len(history)-1])["role"] == m.Role {
					appendBlock(m.Role, object{"type": "text", "text": t})
				} else {
					history = append(history, object{"role": m.Role, "content": t})
				}
			case kindImage:
				img, err := buildMessagesImageBlock(p)
				if err != nil {
					return nil, err
				}
				appendBlock(m.Role, img)
			case kindToolCall:
				wire, err := (call{ID: p.ID, Name: p.Name, Arguments: p.Arguments}).wire("messages")
				if err != nil {
					return nil, err
				}
				appendBlock("assistant", wire)
			case kindToolResult:
				if p.CallID == "" {
					return nil, unsupported("tool result")
				}
				var content any = p.Text
				if len(p.Images) > 0 {
					var blocks []any
					if p.IsError {
						blocks = append(blocks, object{"type": "text", "text": "[tool_error]"})
					}
					if p.Text != "" {
						blocks = append(blocks, object{"type": "text", "text": p.Text})
					}
					for _, im := range p.Images {
						img, err := buildMessagesImageBlock(im)
						if err != nil {
							return nil, err
						}
						blocks = append(blocks, img)
					}
					content = blocks
				} else if p.IsError {
					content = "[tool_error] " + p.Text
				}
				block := object{"type": "tool_result", "tool_use_id": p.CallID, "content": content}
				if p.IsError {
					block["is_error"] = true
				}
				appendBlock("user", block)
			case kindThinking:
				// Never replay unsigned thinking to Messages.
			}
		}
	}
	dst["messages"] = history
	return dst, nil
}

// ---- Messages response decode / encode --------------------------------------

func readMessagesDoc(r *Response, m object) error {
	if list(m["content"]) == nil {
		return unsupported("message content")
	}
	for _, v := range list(m["content"]) {
		p := obj(v)
		switch p["type"] {
		case "text":
			r.text.WriteString(str(p["text"]))
		case "thinking":
			if t := str(p["thinking"]); t != "" {
				if r.reasoning.Len() > 0 {
					r.reasoningNeedsSep = true
				}
				r.appendReasoning(t)
			}
		case "redacted_thinking":
			// Redacted blocks are Anthropic-private; never expose their data.
		case "tool_use":
			args, _ := json.Marshal(p["input"])
			r.calls = append(r.calls, call{str(p["id"]), str(p["name"]), string(args)})
		default:
			return unsupported("message block")
		}
	}
	return nil
}

func consumeMessagesEvent(r *Response, m object) (bool, error) {
	switch m["type"] {
	case "message_start":
		if r.messageStarted || obj(m["message"]) == nil {
			return false, unsupported("message start")
		}
		r.messageStarted = true
		r.metadata(obj(m["message"]))
	case "content_block_start":
		if !r.messageStarted || r.messageStopped || r.blockOpen || number(m["index"]) != r.blockIndex {
			return false, unsupported("message block order")
		}
		p := obj(m["content_block"])
		r.blockOpen = true
		r.blockType = str(p["type"])
		switch p["type"] {
		case "text":
			r.text.WriteString(str(p["text"]))
		case "thinking":
			if r.reasoning.Len() > 0 {
				r.reasoningNeedsSep = true
			}
			r.appendReasoning(str(p["thinking"]))
		case "redacted_thinking":
			// Consume for index validation only; never expose redacted data.
		case "tool_use":
			if err := r.appendTool(int64(len(r.calls)), str(p["id"]), str(p["name"]), ""); err != nil {
				return false, err
			}
		default:
			return false, unsupported("message block")
		}
	case "content_block_delta":
		if !r.blockOpen || number(m["index"]) != r.blockIndex {
			return false, unsupported("message delta index")
		}
		d := obj(m["delta"])
		switch {
		case d["type"] == "text_delta" && r.blockType == "text":
			r.text.WriteString(str(d["text"]))
		case r.blockType == "thinking" && d["type"] == "thinking_delta":
			r.appendReasoning(str(d["thinking"]))
		case r.blockType == "thinking" && d["type"] == "signature_delta":
			// Never expose Anthropic signatures across protocols.
		case d["type"] == "input_json_delta" && r.blockType == "tool_use":
			if err := r.appendTool(int64(len(r.calls)-1), "", "", str(d["partial_json"])); err != nil {
				return false, err
			}
		default:
			return false, unsupported("message delta")
		}
	case "content_block_stop":
		if !r.blockOpen || number(m["index"]) != r.blockIndex {
			return false, unsupported("message block stop")
		}
		r.blockOpen = false
		r.blockIndex++
		if r.blockType == "tool_use" && len(r.arguments[len(r.arguments)-1]) == 0 {
			r.arguments[len(r.arguments)-1] = []byte("{}")
		}
	case "message_delta":
		if !r.messageStarted || r.blockOpen {
			return false, unsupported("message delta order")
		}
		r.messageStopped = obj(m["delta"])["stop_reason"] != nil
		r.metadata(m)
		r.metadata(obj(m["delta"]))
	case "message_stop":
		if !r.messageStopped || r.blockOpen {
			return false, unsupported("early message stop")
		}
		return true, nil
	case "ping":
	default:
		return false, unsupported("message event")
	}
	return false, nil
}

func buildMessagesDoc(r *Response, m object, text, reasoning, reason string, tools []any) object {
	m["type"] = "message"
	m["role"] = "assistant"
	m["stop_sequence"] = nil
	m["stop_reason"] = map[string]string{"stop": "end_turn", "length": "max_tokens", "tool_calls": "tool_use"}[reason]
	content := []any{}
	if reasoning != "" {
		content = append(content, object{"type": "thinking", "thinking": reasoning})
	}
	if text != "" || (tools == nil && reasoning == "") {
		content = append(content, object{"type": "text", "text": text})
	}
	m["content"] = append(content, tools...)
	return m
}

func (r *Response) finishMessagesStream(emit emitEvent, m object) {
	r.closeReasoning(emit)
	if r.textStarted {
		emit("content_block_stop", object{"index": r.textIndex})
	}
	toolIdx := 0
	for _, v := range list(m["content"]) {
		block := obj(v)
		if block["type"] != "tool_use" {
			continue
		}
		idx := r.outIndex
		r.outIndex++
		block["input"] = object{}
		emit("content_block_start", object{"index": idx, "content_block": block})
		emit("content_block_delta", object{"index": idx, "delta": object{"type": "input_json_delta", "partial_json": r.calls[toolIdx].Arguments}})
		emit("content_block_stop", object{"index": idx})
		toolIdx++
	}
	emit("message_delta", object{"delta": object{"stop_reason": m["stop_reason"], "stop_sequence": nil}, "usage": r.usage()})
	emit("message_stop", object{})
}
