// Package bridge translates the standard JSON/HTTP generation protocols.
// Special protocols and same-wire extensions never pass through the lossy
// subset shared by providers. Metering stays with the upstream executor.
package bridge

import (
	"bytes"
	"encoding/json/jsontext"
	"encoding/json/v2"
	"fmt"
	"strings"

	"github.com/DevilGenius/airgate-sdk/protocol"
)

type object = map[string]any

func obj(v any) object { m, _ := v.(object); return m }
func list(v any) []any { a, _ := v.([]any); return a }
func str(v any) string { s, _ := v.(string); return s }
func unsupported(field string) error {
	return fmt.Errorf("%w: %s", protocol.ErrUnsupportedSemantics, field)
}
func decode(data []byte) (object, error) {
	var m object
	if json.Unmarshal(data, &m, protocol.PreserveNumbers()) != nil || m == nil {
		return nil, unsupported("expected JSON object")
	}
	return m, nil
}
func only(m object, keys ...string) error {
	for k, v := range m {
		if v == nil {
			continue
		}
		ok := false
		for _, key := range keys {
			if key == k {
				ok = true
				break
			}
		}
		if !ok {
			return unsupported(k)
		}
	}
	return nil
}

// Normalize is also run on same-protocol requests. Reuse the ingress parse;
// keep the original bytes unless an unambiguous alias needs repair.
//
// Prompt Cache：Normalize、Convert 和 rewriteEffort 重新编码 map 时都要保留
// json.Deterministic(true)。json/v2 默认键序不稳定；嵌入 jsontext.Value 或工具参数
// 字符串后，下游无法再稳定其内部顺序。回归测试：TestStableResponsesRequestRewrites。
func Normalize(id protocol.ID, body []byte, fields map[string]jsontext.Value) ([]byte, error) {
	var limit string
	switch id {
	case "chat":
		limit = "max_completion_tokens"
	case "messages":
		limit = "max_tokens"
	case "responses":
		limit = "max_output_tokens"
	default:
		return body, nil
	}
	changed := false
	// Remove nulls before resolving aliases so they neither conflict with a
	// real limit nor turn an omitted limit into a zero-valued requirement.
	var supplied string
	for _, key := range []string{"max_tokens", "max_output_tokens", "max_completion_tokens"} {
		raw, ok := fields[key]
		if !ok {
			continue
		}
		if bytes.Equal(bytes.TrimSpace(raw), []byte("null")) {
			delete(fields, key)
			changed = true
			continue
		}
		if supplied != "" {
			return nil, unsupported("conflicting token limits")
		}
		supplied = key
	}
	// Chat accepts legacy max_tokens natively.
	if id == "chat" && supplied == "max_tokens" {
		limit = supplied
	}
	if supplied != "" && supplied != limit {
		fields[limit] = fields[supplied]
		delete(fields, supplied)
		changed = true
	}
	if id == "responses" && fields["reasoning_effort"] != nil {
		// Normalize the legacy alias before Core ranks the request. A provider
		// must not discover a different effort after admission.
		var reasoning = map[string]jsontext.Value{}
		if raw := fields["reasoning"]; raw != nil && (json.Unmarshal(raw, &reasoning) != nil || reasoning == nil) {
			return nil, unsupported("reasoning")
		}
		if existing := reasoning["effort"]; existing != nil && !bytes.Equal(existing, fields["reasoning_effort"]) {
			return nil, unsupported("conflicting reasoning effort")
		}
		reasoning["effort"] = fields["reasoning_effort"]
		fields["reasoning"], _ = json.Marshal(reasoning, json.Deterministic(true))
		delete(fields, "reasoning_effort")
		changed = true
	}
	if id == "responses" && fields["messages"] != nil {
		if fields["input"] != nil {
			return nil, unsupported("both messages and input")
		}
		// A messages alias carries Chat content blocks and tool history, not
		// just a different field name. Preserve Responses-only root options.
		var messages []any
		if json.Unmarshal(fields["messages"], &messages, protocol.PreserveNumbers()) != nil {
			return nil, unsupported("messages")
		}
		history := object{}
		if err := convertHistory(object{"messages": messages}, history, "chat", "responses"); err != nil {
			return nil, err
		}
		fields["input"], _ = json.Marshal(history["input"], json.Deterministic(true))
		if system := str(history["instructions"]); system != "" {
			var existing string
			if raw := fields["instructions"]; raw != nil && json.Unmarshal(raw, &existing) != nil {
				return nil, unsupported("instructions")
			}
			if existing != "" {
				system += "\n\n" + existing
			}
			fields["instructions"], _ = json.Marshal(system)
		}
		delete(fields, "messages")
		changed = true
	}
	if !changed {
		return body, nil
	}
	return json.Marshal(fields, json.Deterministic(true))
}

// Conversion describes only the selected candidate. Empty Effort preserves
// the caller's control; explicit "none" is a real override.
type Conversion struct {
	MaxOutput int64
	Effort    string
}

// Responses output projections are not input state. A translated response
// has no OpenAI ciphertext or cache identity. Never pass those hints to a
// different provider, and leave explicit retention and non-default output
// requirements for the normal validation below.
func bridgeResponsesOptions(m object) error {
	if v := m["include"]; v != nil {
		selectors, ok := v.([]any)
		if !ok {
			return unsupported("include")
		}
		for _, selector := range selectors {
			switch str(selector) {
			case "reasoning.encrypted_content", "output.encrypted_content":
			default:
				return unsupported("include")
			}
		}
		delete(m, "include")
	}
	if _, ok := m["prompt_cache_key"].(string); ok {
		delete(m, "prompt_cache_key")
	}
	if reasoning := obj(m["reasoning"]); reasoning["summary"] == "auto" {
		delete(reasoning, "summary")
	}
	if text := obj(m["text"]); text != nil && only(text, "format") == nil {
		format := obj(text["format"])
		if text["format"] == nil || format["type"] == "text" && only(format, "type") == nil {
			delete(m, "text")
		}
	}
	return nil
}

// Convert keeps the original bytes for unchanged same-protocol requests.
// Bridged requests apply the candidate effort during the existing conversion.
func Convert(in, out protocol.ID, raw protocol.RawRequest, opts Conversion) (Prepared, error) {
	var p Prepared
	var err error
	p.RawRequest, err = convert(in, out, raw, opts, &p.Names)
	return p, err
}

func convert(in, out protocol.ID, raw protocol.RawRequest, opts Conversion, names *ToolNames) (protocol.RawRequest, error) {
	if in == out {
		if opts.Effort == "" {
			return raw, nil
		}
		body, err := rewriteEffort(raw.Body, out, opts.Effort)
		if err != nil {
			return protocol.RawRequest{}, err
		}
		raw.Body = body
		return raw, nil
	}
	m, err := decode(raw.Body)
	if err != nil {
		return protocol.RawRequest{}, err
	}
	if (in == "responses" && (m["messages"] != nil || m["system"] != nil)) || (in != "responses" && (m["input"] != nil || m["instructions"] != nil)) {
		return protocol.RawRequest{}, unsupported("ambiguous input")
	}
	if (in != "chat" && m["reasoning_effort"] != nil) || (in != "responses" && m["reasoning"] != nil) || (in != "messages" && m["output_config"] != nil) {
		return protocol.RawRequest{}, unsupported("incompatible reasoning controls")
	}
	if in == "messages" && m["parallel_tool_calls"] != nil {
		return protocol.RawRequest{}, unsupported("parallel_tool_calls")
	}
	target := object{}
	for _, key := range []string{"model", "stream", "temperature", "top_p"} {
		if v, ok := m[key]; ok {
			target[key] = v
			delete(m, key)
		}
	}
	if out != "messages" {
		for _, key := range []string{"service_tier", "parallel_tool_calls", "store", "user"} {
			if v, ok := m[key]; ok {
				target[key] = v
				delete(m, key)
			}
		}
	}
	if in == "responses" {
		if err := bridgeResponsesOptions(m); err != nil {
			return protocol.RawRequest{}, err
		}
	}
	if m["store"] == false {
		delete(m, "store")
	}
	if m["n"] == protocol.JSONNumber("1") {
		delete(m, "n")
	}
	if opts := obj(m["stream_options"]); opts != nil && only(opts, "include_usage") == nil {
		delete(m, "stream_options")
	}
	if err = only(m, "messages", "instructions", "system", "input", "max_tokens", "max_completion_tokens", "max_output_tokens", "tools", "tool_choice", "parallel_tool_calls", "reasoning", "reasoning_effort", "output_config"); err != nil {
		return protocol.RawRequest{}, err
	}
	limit := map[protocol.ID]string{"chat": "max_completion_tokens", "responses": "max_output_tokens", "messages": "max_tokens"}[out]
	if limit == "" {
		return protocol.RawRequest{}, unsupported("protocol")
	}
	for _, k := range []string{"max_tokens", "max_completion_tokens", "max_output_tokens"} {
		if m[k] != nil {
			target[limit] = m[k]
		}
	}
	if out == "messages" && target[limit] == nil {
		maxOutput := opts.MaxOutput
		if maxOutput <= 0 || maxOutput > 4096 {
			maxOutput = 4096
		}
		target[limit] = maxOutput
	}
	effort := m["reasoning_effort"]
	for _, key := range []string{"reasoning", "output_config"} {
		if v := m[key]; v != nil {
			if obj(v) == nil || only(obj(v), "effort") != nil {
				return protocol.RawRequest{}, unsupported(key)
			}
			effort = obj(v)["effort"]
		}
	}
	if opts.Effort != "" {
		effort = opts.Effort
	}
	if effort != nil {
		switch out {
		case "chat":
			target["reasoning_effort"] = effort
		case "responses":
			target["reasoning"] = object{"effort": effort}
		case "messages":
			target["output_config"] = object{"effort": effort}
		}
	}
	if err = convertTools(m, target, in, out); err != nil {
		return protocol.RawRequest{}, err
	}
	if err = convertHistory(m, target, in, out); err != nil {
		return protocol.RawRequest{}, err
	}
	*names, err = projectNames(target, out)
	if err != nil {
		return protocol.RawRequest{}, err
	}
	data, err := json.Marshal(target, json.Deterministic(true))
	return protocol.RawRequest{Body: data}, err
}

// Same-wire extensions (including reasoning.summary) survive the rewrite.
func rewriteEffort(body []byte, id protocol.ID, effort string) ([]byte, error) {
	var fields map[string]jsontext.Value
	if err := json.Unmarshal(body, &fields); err != nil || fields == nil {
		return nil, unsupported("expected JSON object")
	}
	value, _ := json.Marshal(effort)
	switch id {
	case "responses", "messages":
		key := "reasoning"
		if id == "messages" {
			key = "output_config"
		}
		options := map[string]jsontext.Value{}
		if raw := fields[key]; len(raw) > 0 && !bytes.Equal(raw, []byte("null")) {
			if err := json.Unmarshal(raw, &options); err != nil || options == nil {
				return nil, unsupported(key)
			}
		}
		options["effort"] = value
		fields[key], _ = json.Marshal(options, json.Deterministic(true))
	case "chat":
		fields["reasoning_effort"] = value
	default:
		return nil, unsupported("reasoning effort")
	}
	return json.Marshal(fields, json.Deterministic(true))
}

func convertTools(m, dst object, in, out protocol.ID) error {
	if m["tools"] != nil && list(m["tools"]) == nil {
		return unsupported("tools")
	}
	var tools []any
	var active map[string]bool
	if in == "messages" {
		active = discoveredTools(m)
	}
	declared := make(map[string]bool)
	for _, v := range list(m["tools"]) {
		t := obj(v)
		if in == "messages" {
			deferLoading, err := deferred(t)
			if err != nil {
				return err
			}
			if deferLoading && !active[str(t["name"])] && (t["type"] == nil || t["type"] == "custom") {
				continue
			}
		}
		if in == "chat" {
			if t["type"] != "function" || only(t, "type", "function") != nil {
				return unsupported("tool type")
			}
			t = obj(t["function"])
		}
		if in == "responses" && t["type"] != "function" || in == "messages" && t["type"] != nil && t["type"] != "custom" || str(t["name"]) == "" || only(t, "type", "name", "description", "parameters", "input_schema", "strict") != nil {
			return unsupported("tool definition")
		}
		if _, ok := t["strict"].(bool); !ok && t["strict"] != nil {
			return unsupported("tool strict")
		}
		name := str(t["name"])
		if declared[name] {
			return unsupported("duplicate tool name")
		}
		declared[name] = true
		delete(t, "type")
		if in == "messages" {
			if t["parameters"] != nil || t["input_schema"] == nil {
				return unsupported("input_schema")
			}
			t["parameters"] = t["input_schema"]
			delete(t, "input_schema")
		} else if t["input_schema"] != nil {
			return unsupported("input_schema")
		}
		if schema := obj(t["parameters"]); t["parameters"] != nil {
			if schema == nil || schema["type"] != "object" || schema["properties"] != nil && obj(schema["properties"]) == nil {
				return unsupported("tool parameters")
			}
		} else if out == "messages" {
			t["parameters"] = object{"type": "object", "properties": object{}}
		}
		switch out {
		case "messages":
			if t["strict"] == false {
				delete(t, "strict")
			}
			t["input_schema"] = t["parameters"]
			delete(t, "parameters")
		case "chat":
			t = object{"type": "function", "function": t}
		case "responses":
			t["type"] = "function"
			// Responses otherwise normalizes schemas to strict mode by default.
			if t["strict"] == nil {
				t["strict"] = false
			}
		}
		tools = append(tools, t)
	}
	if tools != nil {
		dst["tools"] = tools
	}
	if v := m["tool_choice"]; v != nil {
		choice, name := str(v), ""
		if t := obj(v); t != nil {
			if only(t, "type", "name", "function", "disable_parallel_tool_use") != nil || in != "messages" && t["disable_parallel_tool_use"] != nil {
				return unsupported("tool_choice options")
			}
			choice = str(t["type"])
			name = str(t["name"])
			if f := obj(t["function"]); f != nil {
				if only(f, "name") != nil || name != "" {
					return unsupported("tool_choice function")
				}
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
		if choice == "required" && len(tools) == 0 || name != "" && (!declared[name] || choice != "function" && choice != "tool") {
			return unsupported("unavailable tool_choice")
		}
		if name != "" {
			switch out {
			case "messages":
				dst["tool_choice"] = object{"type": "tool", "name": name}
			case "chat":
				dst["tool_choice"] = object{"type": "function", "function": object{"name": name}}
			case "responses":
				dst["tool_choice"] = object{"type": "function", "name": name}
			}
		} else if out == "messages" {
			if choice == "required" {
				choice = "any"
			}
			dst["tool_choice"] = object{"type": choice}
		} else {
			dst["tool_choice"] = choice
		}
	}
	return parallelTools(m, dst, in, out)
}

type call struct{ ID, Name, Arguments string }

func (c call) wire(id protocol.ID) (object, error) {
	if c.ID == "" || c.Name == "" {
		return nil, unsupported("tool identity")
	}
	switch id {
	case "messages":
		if !jsontext.Value(c.Arguments).IsValid() || !strings.HasPrefix(strings.TrimSpace(c.Arguments), "{") {
			return nil, unsupported("tool arguments")
		}
		return object{"type": "tool_use", "id": c.ID, "name": c.Name, "input": jsontext.Value(c.Arguments)}, nil
	case "responses":
		return object{"type": "function_call", "call_id": c.ID, "name": c.Name, "arguments": c.Arguments}, nil
	default:
		return object{"type": "function", "id": c.ID, "function": object{"name": c.Name, "arguments": c.Arguments}}, nil
	}
}

func convertHistory(m, dst object, in, out protocol.ID) error {
	input, system := m["messages"], m["system"]
	if in == "responses" {
		input, system = m["input"], m["instructions"]
	}
	if s, ok := input.(string); ok {
		input = []any{object{"role": "user", "content": s}}
	}
	if len(list(input)) == 0 {
		return unsupported("empty history")
	}
	var history []any
	// Messages groups the text and parallel calls of an assistant turn,
	// then all results in the following user turn. Keep block order intact.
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
	var instructions []string
	appendText := func(role, text string) error {
		switch role {
		case "system", "developer":
			if len(history) != 0 {
				return unsupported("mid-conversation instructions")
			}
			instructions = append(instructions, text)
		case "assistant", "user":
			if out == "messages" && len(history) > 0 && obj(history[len(history)-1])["role"] == role {
				appendBlock(role, object{"type": "text", "text": text})
				return nil
			}
			message := object{"role": role, "content": text}
			if out == "responses" {
				kind := "input_text"
				if role == "assistant" {
					kind = "output_text"
				}
				message["content"] = []any{object{"type": kind, "text": text}}
			}
			history = append(history, message)
		default:
			return unsupported("message role")
		}
		return nil
	}
	if system != nil {
		if s, ok := system.(string); ok {
			instructions = append(instructions, s)
		} else if list(system) != nil {
			for _, v := range list(system) {
				p := obj(v)
				if p["type"] != "text" || only(p, "type", "text") != nil {
					return unsupported("system block")
				}
				text, ok := p["text"].(string)
				if !ok {
					return unsupported("system text")
				}
				instructions = append(instructions, text)
			}
		} else {
			return unsupported("system")
		}
	}
	appendCall := func(c call) error {
		wire, err := c.wire(out)
		if err != nil {
			return err
		}
		switch out {
		case "messages":
			appendBlock("assistant", wire)
		case "chat":
			if len(history) == 0 || obj(history[len(history)-1])["role"] != "assistant" {
				history = append(history, object{"role": "assistant", "content": nil})
			}
			last := obj(history[len(history)-1])
			last["tool_calls"] = append(list(last["tool_calls"]), wire)
		default:
			history = append(history, wire)
		}
		return nil
	}
	appendResult := func(id string, result any, failed bool) error {
		text, err := resultContent(result, failed, in, out)
		if err != nil {
			return err
		}
		if id == "" {
			return unsupported("tool result")
		}
		var item object
		switch out {
		case "messages":
			appendBlock("user", object{"type": "tool_result", "tool_use_id": id, "content": text})
			return nil
		case "responses":
			item = object{"type": "function_call_output", "call_id": id, "output": text}
		default:
			item = object{"role": "tool", "tool_call_id": id, "content": text}
		}
		history = append(history, item)
		return nil
	}
	for _, v := range list(input) {
		item := obj(v)
		role := str(item["role"])
		switch str(item["type"]) {
		case "function_call":
			if err := appendCall(call{str(item["call_id"]), str(item["name"]), str(item["arguments"])}); err != nil {
				return err
			}
			continue
		case "function_call_output":
			if err := appendResult(str(item["call_id"]), item["output"], false); err != nil {
				return err
			}
			continue
		case "message", "":
		default:
			return unsupported("input item")
		}
		if err := only(item, "role", "content", "type", "tool_call_id", "tool_calls", "status", "id"); err != nil {
			return err
		}
		if role == "tool" {
			if err := appendResult(str(item["tool_call_id"]), item["content"], false); err != nil {
				return err
			}
			continue
		}
		if text, ok := item["content"].(string); ok {
			if err := appendText(role, text); err != nil {
				return err
			}
		} else if blocks := list(item["content"]); blocks != nil {
			for _, b := range blocks {
				p := obj(b)
				switch p["type"] {
				case "input_text", "output_text", "text":
					if in == "responses" && p["type"] == "output_text" {
						for _, k := range []string{"annotations", "logprobs"} {
							if entries, ok := p[k].([]any); ok && len(entries) == 0 {
								delete(p, k)
							}
						}
					}
					if err := only(p, "type", "text"); err != nil {
						return err
					}
					text, ok := p["text"].(string)
					if !ok {
						return unsupported("text block")
					}
					if err := appendText(role, text); err != nil {
						return err
					}
				case "image", "image_url", "input_image":
					if role != "user" {
						return unsupported("image role")
					}
					img, err := imageBlock(p, in, out)
					if err != nil {
						return err
					}
					appendBlock(role, img)
				case "tool_reference":
					if in != "messages" || role != "user" {
						return unsupported("tool reference")
					}
					text, err := referenceText(p)
					if err != nil {
						return err
					}
					if err = appendText(role, text); err != nil {
						return err
					}
				case "tool_use":
					if role != "assistant" || obj(p["input"]) == nil {
						return unsupported("tool input")
					}
					if err := only(p, "type", "id", "name", "input"); err != nil {
						return err
					}
					args, _ := json.Marshal(p["input"], json.Deterministic(true))
					if err := appendCall(call{str(p["id"]), str(p["name"]), string(args)}); err != nil {
						return err
					}
				case "tool_result":
					if err := only(p, "type", "tool_use_id", "content", "is_error"); err != nil {
						return err
					}
					failed, ok := p["is_error"].(bool)
					if in != "messages" || role != "user" || !ok && p["is_error"] != nil {
						return unsupported("tool_result")
					}
					if err := appendResult(str(p["tool_use_id"]), p["content"], failed); err != nil {
						return err
					}
				default:
					return unsupported("content block")
				}
			}
		} else if len(list(item["tool_calls"])) == 0 {
			return unsupported("message content")
		}
		if item["tool_calls"] != nil && (role != "assistant" || list(item["tool_calls"]) == nil) {
			return unsupported("tool calls")
		}
		for _, v := range list(item["tool_calls"]) {
			t := obj(v)
			if t["type"] != "function" {
				return unsupported("tool call type")
			}
			f := obj(t["function"])
			if err := appendCall(call{str(t["id"]), str(f["name"]), str(f["arguments"])}); err != nil {
				return err
			}
		}
	}
	if instructions != nil {
		s := strings.Join(instructions, "\n\n")
		switch out {
		case "messages":
			dst["system"] = s
		case "responses":
			dst["instructions"] = s
		case "chat":
			history = append([]any{object{"role": "system", "content": s}}, history...)
		}
	}
	if out == "responses" {
		dst["input"] = history
	} else {
		dst["messages"] = history
	}
	return nil
}
