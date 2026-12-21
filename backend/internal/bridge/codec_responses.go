package bridge

import (
	"bytes"
	"encoding/json/jsontext"
	"encoding/json/v2"
	"io"
	"maps"
	"strings"

	"github.com/DevilGenius/airgate-sdk/protocol"
)

// ---- OpenAI Responses API codec ---------------------------------------------

// Some clients use Chat's nested image_url on Responses input_image blocks,
// including inside function_call_output. Keep the same URI validation for both.
func parseResponsesImage(p object) (irPart, error) {
	uri, detail := str(p["image_url"]), str(p["detail"])
	if ref := obj(p["image_url"]); ref != nil {
		uri = str(ref["url"])
		if inner := str(ref["detail"]); inner != "" {
			if detail != "" && detail != inner {
				return irPart{}, unsupported("conflicting image detail")
			}
			detail = inner
		}
	}
	return parseImageURI(uri, detail)
}

// Only these item fields can reach the cross-protocol IR. In particular, do
// not allocate encrypted_content, replay summaries or vendor metadata. Keep
// union-valued content/output and tool arguments on their original type path.
type responseInputItem struct {
	Type      any    `json:"type"`
	Role      any    `json:"role"`
	Content   any    `json:"content"`
	CallID    any    `json:"call_id"`
	Name      any    `json:"name"`
	Arguments any    `json:"arguments"`
	Output    any    `json:"output"`
	Namespace string `json:"namespace"`
	Input     any    `json:"input"`
	Tools     any    `json:"tools"`
	Execution string `json:"execution"`
}

func decodeResponsesEnvelope(body []byte) (object, []responseInputItem, error) {
	d := jsontext.NewDecoder(bytes.NewBuffer(body))
	if start, err := d.ReadToken(); err != nil || start.Kind() != '{' {
		return nil, nil, unsupported("expected JSON object")
	}
	fields := object{}
	var items []responseInputItem
	for d.PeekKind() != '}' {
		key, err := d.ReadToken()
		if err != nil || key.Kind() != '"' {
			return nil, nil, unsupported("invalid Responses request")
		}
		name := key.String()
		if name == "input" {
			if d.PeekKind() == '"' {
				text, err := d.ReadToken()
				if err != nil {
					return nil, nil, unsupported("input")
				}
				items = []responseInputItem{{Role: "user", Content: text.String()}}
			} else {
				// Growing a slice of wide union items repeatedly copies every
				// slot. Bound this allocation hint even for very large inputs;
				// it never decides which items are parsed or accepted.
				if len(body) >= 64<<10 && d.PeekKind() == '[' {
					const sampleSize = 32 << 10
					sample := body[:sampleSize]
					n := bytes.Count(sample, []byte(`"role"`)) + bytes.Count(sample, []byte(`"reasoning"`))
					estimate := n * (len(body)/sampleSize + 1)
					items = make([]responseInputItem, 0, min(estimate, len(body)/256, 4096))
				}
				if err := json.UnmarshalDecode(d, &items, protocol.PreserveNumbers()); err != nil {
					return nil, nil, unsupported("input items")
				}
			}
			continue
		}
		var value any
		if err := json.UnmarshalDecode(d, &value, protocol.PreserveNumbers()); err != nil {
			return nil, nil, unsupported("invalid Responses field")
		}
		fields[name] = value
	}
	if _, err := d.ReadToken(); err != nil {
		return nil, nil, unsupported("invalid Responses request")
	}
	if _, err := d.ReadToken(); err != io.EOF {
		return nil, nil, unsupported("trailing JSON")
	}
	return fields, items, nil
}

func parseResponsesRequest(m object, rawItems []responseInputItem) (*irRequest, error) {
	if m["messages"] != nil || m["system"] != nil {
		return nil, unsupported("ambiguous input")
	}
	req := &irRequest{
		Model:          str(m["model"]),
		Stream:         m["stream"],
		Temperature:    m["temperature"],
		TopP:           m["top_p"],
		ServiceTier:    m["service_tier"],
		Store:          m["store"],
		User:           m["user"],
		PromptCacheKey: strings.TrimSpace(str(m["prompt_cache_key"])),
	}
	req.MaxTokens = firstNonNil(m["max_output_tokens"], m["max_completion_tokens"], m["max_tokens"])
	if m["parallel_tool_calls"] != nil {
		b, ok := m["parallel_tool_calls"].(bool)
		if !ok {
			return nil, unsupported("parallel_tool_calls")
		}
		req.ParallelTools = &b
	}
	extractCommonEffort(m, req)

	// Tools
	tools, err := readOpenAITools(m, rawItems, req, false)
	if err != nil {
		return nil, err
	}

	// Instructions & Input
	var instructions []string
	if m["instructions"] != nil {
		if s, ok := m["instructions"].(string); ok {
			instructions = append(instructions, s)
		} else {
			return nil, unsupported("system")
		}
	}
	if len(rawItems) == 0 {
		return nil, unsupported("empty history")
	}
	req.Messages = make([]irMessage, 0, len(rawItems))
	var callTypes map[string]string
	for i := range rawItems {
		item := &rawItems[i]
		switch str(item.Type) {
		case "additional_tools":
			// A non-message item may be interleaved with the history; its
			// declarations are collected before resolving tool_choice.
			continue
		case "function_call", "custom_tool_call", "tool_search_call":
			part, err := tools.responsesHistoryCall(item)
			if err != nil {
				return nil, err
			}
			if item.Type != "function_call" || part.Namespace != "" {
				// Past calls can outlive a declaration (including a stripped
				// tool). History never authorizes a new call to that alias.
				req.ToolChoice.Restricted = true
			}
			if callTypes == nil {
				callTypes = make(map[string]string)
			}
			if callTypes[part.ID] != "" {
				return nil, unsupported("conflicting tool call id")
			}
			callTypes[part.ID] = str(item.Type)
			// Chat requires parallel calls in one assistant message before any results.
			if n := len(req.Messages); n > 0 && req.Messages[n-1].Role == "assistant" {
				last := &req.Messages[n-1]
				last.Parts = append(last.Parts, part)
			} else {
				req.Messages = append(req.Messages, irMessage{Role: "assistant", Parts: []irPart{part}})
			}
			continue
		case "tool_search_output":
			if item.Execution == "server" {
				continue // discovery only; no client call to answer
			}
			id := str(item.CallID)
			if id == "" || callTypes[id] != "tool_search_call" {
				return nil, unsupported("tool search result")
			}
			delete(callTypes, id)
			if req.searchResults == nil {
				req.searchResults = make(map[int][]toolRef)
			}
			req.searchResults[len(req.Messages)] = tools.found[i]
			req.Messages = append(req.Messages, irMessage{Role: "user", Parts: []irPart{{Kind: kindToolResult, CallID: id, Text: "No matching tools."}}})
			continue
		case "function_call_output", "custom_tool_call_output":
			id := str(item.CallID)
			prior := callTypes[id]
			if id == "" || (prior != "" && prior+"_output" != item.Type) || (item.Type == "custom_tool_call_output" && prior == "") {
				return nil, unsupported("tool result")
			}
			delete(callTypes, id)
			text, imgs, err := parseOpenAIToolResultContent(item.Output, "responses")
			if err != nil {
				return nil, err
			}
			req.Messages = append(req.Messages, irMessage{
				Role:  "user",
				Parts: []irPart{{Kind: kindToolResult, CallID: id, Text: text, Images: imgs}},
			})
			continue
		case "reasoning":
			// Responses reasoning items (encrypted_content / summary) are dropped across protocols.
			continue
		case "message", "":
		default:
			return nil, unsupported("input item")
		}
		role := str(item.Role)
		if role == "system" || role == "developer" {
			if len(req.Messages) != 0 {
				return nil, unsupported("mid-conversation instructions")
			}
			text, err := extractTextOnlyContent(item.Content)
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
		if text, ok := item.Content.(string); ok {
			parts = append(parts, irPart{Kind: kindText, Text: text})
		} else if blocks := list(item.Content); blocks != nil {
			for _, b := range blocks {
				p := obj(b)
				switch p["type"] {
				case "input_text", "output_text", "text":
					text, ok := p["text"].(string)
					if !ok {
						return nil, unsupported("text block")
					}
					parts = append(parts, irPart{Kind: kindText, Text: text})
				case "input_file":
					file, err := parsePDF(p, role)
					if err != nil {
						return nil, err
					}
					parts = append(parts, file)
				case "input_image":
					if role != "user" {
						return nil, unsupported("image role")
					}
					img, err := parseResponsesImage(p)
					if err != nil {
						return nil, err
					}
					parts = append(parts, img)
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

func (s *openAITools) responsesHistoryCall(item *responseInputItem) (irPart, error) {
	p := irPart{Kind: kindToolCall, ID: str(item.CallID), Name: str(item.Name), Namespace: item.Namespace, Arguments: str(item.Arguments)}
	var err error
	switch item.Type {
	case "custom_tool_call":
		p.Arguments, err = wrapCustomInput(item.Input)
	case "tool_search_call":
		if item.Execution == "server" || item.Namespace != "" {
			return irPart{}, unsupported("hosted tool search")
		}
		p.Name = clientSearch
		if args := obj(item.Arguments); args != nil {
			data, marshalErr := json.Marshal(args, json.Deterministic(true))
			p.Arguments, err = string(data), marshalErr
		}
		if !(call{Arguments: p.Arguments}).validJSONArgs() {
			return irPart{}, unsupported("search arguments")
		}
	}
	if p.ID == "" || !portableName(p.Name) {
		return irPart{}, unsupported("tool identity")
	}
	if def, ok := s.defs[toolRef{p.Namespace, p.Name}]; ok && ((def.Kind == customTool) != (item.Type == "custom_tool_call") || (def.Kind == clientSearch) != (item.Type == "tool_search_call")) {
		return irPart{}, unsupported("conflicting tool call kind")
	}
	return p, err
}

func buildResponsesRequest(r *irRequest) (object, error) {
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
		dst["max_output_tokens"] = r.MaxTokens
	}
	if r.System != "" {
		dst["instructions"] = r.System
	}
	if effort := r.openAIEffort(); effort != "" || r.WantReasoning {
		reasoning := object{}
		if effort != "" {
			reasoning["effort"] = effort
		}
		if effort != "none" && (r.IncludeThoughts == nil || *r.IncludeThoughts) {
			reasoning["summary"] = "auto"
		}
		if len(reasoning) > 0 {
			dst["reasoning"] = reasoning
		}
	}

	// Tools
	if len(r.Tools) > 0 {
		tools := make([]any, 0, len(r.Tools))
		for _, t := range r.Tools {
			item := object{"type": "function", "name": t.Name}
			if t.Description != "" {
				item["description"] = t.Description
			}
			if t.Schema != nil {
				item["parameters"] = t.Schema
			}
			// Responses otherwise normalizes schemas to strict mode by default.
			if t.Strict != nil {
				item["strict"] = *t.Strict
			} else {
				item["strict"] = false
			}
			tools = append(tools, item)
		}
		dst["tools"] = tools
	}
	switch r.ToolChoice.Mode {
	case "auto", "none", "required":
		dst["tool_choice"] = r.ToolChoice.Mode
	case "tool":
		dst["tool_choice"] = object{"type": "function", "name": r.ToolChoice.Name}
	}

	// Input items
	history := make([]any, 0, len(r.Messages))
	for _, m := range r.Messages {
		textKind := "input_text"
		if m.Role == "assistant" {
			textKind = "output_text"
		}
		var content []any
		flushMsg := func() {
			if len(content) == 0 {
				return
			}
			history = append(history, object{"role": m.Role, "content": content})
			content = nil
		}
		for _, p := range m.Parts {
			switch p.Kind {
			case kindText:
				content = append(content, object{"type": textKind, "text": p.Text})
			case kindFile:
				if file := p.pdfBlock("responses"); file != nil && m.Role == "user" {
					content = append(content, file)
				} else {
					content = append(content, object{"type": textKind, "text": attachmentText(p)})
				}
			case kindImage:
				img := object{"type": "input_image", "image_url": p.dataURI()}
				if p.Detail != "" {
					img["detail"] = p.Detail
				}
				content = append(content, img)
			case kindToolCall:
				flushMsg()
				wire, err := (call{ID: p.ID, Name: p.Name, Arguments: p.Arguments}).wire("responses")
				if err != nil {
					return nil, err
				}
				history = append(history, wire)
			case kindToolResult:
				flushMsg()
				if p.CallID == "" {
					return nil, unsupported("tool result")
				}
				var out any
				if len(p.Images) > 0 {
					var parts []any
					if p.IsError {
						parts = append(parts, object{"type": "input_text", "text": "[tool_error]"})
					}
					if p.Text != "" {
						parts = append(parts, object{"type": "input_text", "text": p.Text})
					}
					for _, im := range p.Images {
						img := object{"type": "input_image", "image_url": im.dataURI()}
						if im.Detail != "" {
							img["detail"] = im.Detail
						}
						parts = append(parts, img)
					}
					out = parts
				} else {
					s := p.Text
					if p.IsError {
						s = "[tool_error] " + s
					}
					out = s
				}
				history = append(history, object{"type": "function_call_output", "call_id": p.CallID, "output": out})
			case kindThinking:
				// Never replay unsigned thinking to Responses.
			}
		}
		flushMsg()
	}
	dst["input"] = history
	return dst, nil
}

// ---- Responses response decode / encode -------------------------------------

func readResponsesDoc(r *Response, m object) error {
	if m["error"] != nil || m["status"] == "failed" {
		return unsupported("response failed")
	}
	if list(m["output"]) == nil && m["output_text"] == nil {
		return unsupported("response output")
	}
	for _, v := range list(m["output"]) {
		p := obj(v)
		switch p["type"] {
		case "message":
			for _, v := range list(p["content"]) {
				part := obj(v)
				if part["type"] != "output_text" {
					return unsupported("output block")
				}
				r.text.WriteString(str(part["text"]))
			}
		case "function_call":
			r.calls = append(r.calls, call{str(p["call_id"]), str(p["name"]), str(p["arguments"])})
		case "reasoning":
			if t := responsesReasoningText(p); t != "" {
				if r.reasoning.Len() > 0 {
					r.reasoningNeedsSep = true
				}
				r.appendReasoning(t)
			}
		default:
			return unsupported("output item")
		}
	}
	if r.text.Len() == 0 {
		r.text.WriteString(str(m["output_text"]))
	}
	return nil
}

func consumeResponsesEvent(r *Response, m object) (bool, error) {
	switch m["type"] {
	case "response.created", "response.in_progress":
		r.metadata(obj(m["response"]))
	case "response.output_text.delta":
		delta, ok := m["delta"].(string)
		if !ok {
			return false, unsupported("response text delta")
		}
		r.text.WriteString(delta)
	case "response.output_text.done":
		text, ok := m["text"].(string)
		if !ok {
			return false, unsupported("response text")
		}
		if err := r.mergeText(r.partStart, text); err != nil {
			return false, err
		}
		r.partStart = r.text.Len()
	case "response.reasoning_summary_part.added":
		if r.reasoningPartHasText {
			r.reasoningNeedsSep = true
			r.reasoningPartHasText = false
		}
	case "response.reasoning_summary_text.delta", "response.reasoning_text.delta":
		delta, ok := m["delta"].(string)
		if !ok {
			return false, unsupported("response reasoning delta")
		}
		if delta != "" {
			r.appendReasoning(delta)
			if m["type"] == "response.reasoning_summary_text.delta" {
				r.reasoningPartHasText = true
			}
		}
	case "response.output_item.added", "response.output_item.done":
		item := obj(m["item"])
		switch item["type"] {
		case "function_call":
			return false, r.responseTools.observe(m, item, false)
		case "message":
			if m["type"] == "response.output_item.done" {
				var text strings.Builder
				for _, v := range list(item["content"]) {
					part := obj(v)
					if part["type"] != "output_text" {
						return false, unsupported("output block")
					}
					text.WriteString(str(part["text"]))
				}
				if err := r.mergeText(r.itemStart, text.String()); err != nil {
					return false, err
				}
				r.itemStart, r.partStart = r.text.Len(), r.text.Len()
			}
		case "reasoning":
			if m["type"] == "response.output_item.added" {
				if r.reasoning.Len() > 0 {
					r.reasoningNeedsSep = true
				}
				r.reasoningPartHasText = false
			} else if r.reasoning.Len() == 0 {
				r.appendReasoning(responsesReasoningText(item))
			}
		default:
			return false, unsupported("response output item")
		}
	case "response.function_call_arguments.delta", "response.function_call_arguments.done":
		return false, r.responseTools.observe(m, nil, false)
	case "response.completed", "response.done", "response.incomplete":
		if m["type"] == "response.incomplete" {
			r.reason = "length"
		}
		return true, r.finishResponses(obj(m["response"]))
	case "response.failed", "error", "response.refusal.delta", "response.refusal.done":
		return false, unsupported("response failed or refused")
	}
	return false, nil
}

func buildResponsesDoc(r *Response, m object, text, reasoning, reason string, tools []any) object {
	m["object"] = "response"
	m["created_at"] = r.created
	m["status"] = "completed"
	if reason == "length" {
		m["status"] = "incomplete"
		m["incomplete_details"] = object{"reason": "max_output_tokens"}
	}
	output := []any{}
	if reasoning != "" {
		output = append(output, r.reasoningItem(reasoning, "completed"))
	}
	if text != "" || (tools == nil && reasoning == "") {
		output = append(output, r.message(text, "completed"))
	}
	for _, t := range tools {
		item := obj(t)
		prefix := "fc_"
		switch item["type"] {
		case "custom_tool_call":
			prefix = "ctc_"
		case "tool_search_call":
			prefix = "tsc_"
		}
		item["status"] = "completed"
		item["id"] = prefix + str(item["call_id"])
	}
	m["output"] = append(output, tools...)
	return m
}

func (r *Response) finishResponsesStream(emit emitEvent, m object) {
	r.closeReasoning(emit)
	for _, v := range list(m["output"]) {
		item := obj(v)
		id := item["id"]
		switch item["type"] {
		case "reasoning":
			continue
		case "message":
			emit("response.output_text.done", object{"output_index": r.textIndex, "content_index": 0, "item_id": id, "text": r.text.String()})
			emit("response.content_part.done", object{"output_index": r.textIndex, "content_index": 0, "item_id": id, "part": list(item["content"])[0]})
			emit("response.output_item.done", object{"output_index": r.textIndex, "item": item})
		default:
			idx := r.outIndex
			r.outIndex++
			start := maps.Clone(item)
			start["status"] = "in_progress"
			switch item["type"] {
			case "custom_tool_call":
				start["input"] = ""
			case "tool_search_call":
				start["arguments"] = object{}
			default:
				start["arguments"] = ""
			}
			emit("response.output_item.added", object{"output_index": idx, "item": start})
			switch item["type"] {
			case "custom_tool_call":
				emit("response.custom_tool_call_input.delta", object{"output_index": idx, "item_id": id, "delta": item["input"]})
				emit("response.custom_tool_call_input.done", object{"output_index": idx, "item_id": id, "input": item["input"]})
			case "function_call":
				emit("response.function_call_arguments.delta", object{"output_index": idx, "item_id": id, "delta": item["arguments"]})
				emit("response.function_call_arguments.done", object{"output_index": idx, "item_id": id, "arguments": item["arguments"]})
			}
			emit("response.output_item.done", object{"output_index": idx, "item": item})
		}
	}
	emit("response."+str(m["status"]), object{"response": m})
}
