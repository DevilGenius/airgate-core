// Package bridge translates the standard JSON/HTTP generation protocols
// (chat, responses, messages, gemini) through a shared canonical IR.
// Same-protocol requests bypass the IR to preserve raw wire bytes.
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
		reasoning := map[string]jsontext.Value{}
		if raw := fields["reasoning"]; len(raw) > 0 && !bytes.Equal(bytes.TrimSpace(raw), []byte("null")) {
			if err := json.Unmarshal(raw, &reasoning); err != nil || reasoning == nil {
				return nil, unsupported("reasoning")
			}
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
			return nil, unsupported("ambiguous input")
		}
		var msgs []object
		if err := json.Unmarshal(fields["messages"], &msgs, protocol.PreserveNumbers()); err != nil {
			return nil, unsupported("messages")
		}
		var instructions []string
		var input []any
		for _, msg := range msgs {
			role := str(msg["role"])
			if role == "system" || role == "developer" {
				if len(input) != 0 {
					return nil, unsupported("mid-conversation instructions")
				}
				if text, ok := msg["content"].(string); ok {
					instructions = append(instructions, text)
					continue
				}
				return nil, unsupported("system content")
			}
			if blocks := list(msg["content"]); blocks != nil {
				converted := make([]any, 0, len(blocks))
				for _, b := range blocks {
					p := obj(b)
					switch p["type"] {
					case "text":
						kind := "input_text"
						if role == "assistant" {
							kind = "output_text"
						}
						converted = append(converted, object{"type": kind, "text": p["text"]})
					case "file":
						file := obj(p["file"])
						if file == nil {
							return nil, unsupported("file")
						}
						file["type"] = "input_file"
						converted = append(converted, file)
					case "image_url":
						u := obj(p["image_url"])
						img := object{"type": "input_image", "image_url": u["url"]}
						if u["detail"] != nil {
							img["detail"] = u["detail"]
						}
						converted = append(converted, img)
					default:
						converted = append(converted, p)
					}
				}
				msg["content"] = converted
			}
			input = append(input, msg)
		}
		if len(instructions) > 0 {
			if raw := fields["instructions"]; len(raw) > 0 {
				var existing string
				if json.Unmarshal(raw, &existing) != nil {
					return nil, unsupported("instructions")
				}
				instructions = append(instructions, existing)
			}
			fields["instructions"], _ = json.Marshal(strings.Join(instructions, "\n\n"))
		}
		fields["input"], _ = json.Marshal(input, json.Deterministic(true))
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
// Model and Stream supply path-derived envelope metadata (such as Gemini URL
// routes) when translating to body-addressed protocols.
type Conversion struct {
	MaxOutput int64
	Effort    string
	Model     string
	Stream    *bool
}

// Convert keeps the original bytes for unchanged same-protocol requests.
// Cross-protocol requests translate through the shared canonical IR.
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
	req, err := parseRequest(in, raw.Body)
	if err != nil {
		return protocol.RawRequest{}, err
	}
	if req.Model == "" && opts.Model != "" {
		req.Model = opts.Model
	}
	if req.Stream == nil && opts.Stream != nil {
		req.Stream = *opts.Stream
	}
	if out == "messages" && req.MaxTokens == nil {
		maxOutput := opts.MaxOutput
		if maxOutput <= 0 || maxOutput > 4096 {
			maxOutput = 4096
		}
		req.MaxTokens = maxOutput
	}
	if opts.Effort != "" {
		req.Effort = normalizeEffort(opts.Effort)
		req.Mode, req.Budget = "", nil
	}
	*names, err = projectIRToolNames(req, out)
	if err != nil {
		return protocol.RawRequest{}, err
	}
	target, err := buildRequest(out, req)
	if err != nil {
		return protocol.RawRequest{}, err
	}
	if err := req.OutputFormat.apply(out, target); err != nil {
		return protocol.RawRequest{}, err
	}
	data, err := json.Marshal(target, json.Deterministic(true))
	return protocol.RawRequest{Body: data}, err
}

func parseRequest(in protocol.ID, body []byte) (*irRequest, error) {
	var m object
	var input []responseInputItem
	var err error
	if in == "responses" {
		m, input, err = decodeResponsesEnvelope(body)
	} else {
		m, err = decode(body)
	}
	if err != nil {
		return nil, err
	}
	if m["previous_response_id"] != nil {
		return nil, unsupported("previous_response_id")
	}
	var req *irRequest
	switch in {
	case "chat":
		req, err = parseChatRequest(m)
	case "responses":
		req, err = parseResponsesRequest(m, input)
	case "messages":
		req, err = parseMessagesRequest(m)
	case "gemini":
		req, err = parseGeminiRequest(m)
	default:
		return nil, unsupported("protocol")
	}
	if err != nil {
		return nil, err
	}
	req.OutputFormat, err = parseOutputFormat(in, m)
	return req, err
}

func buildRequest(out protocol.ID, req *irRequest) (object, error) {
	switch out {
	case "chat":
		return buildChatRequest(req)
	case "responses":
		return buildResponsesRequest(req)
	case "messages":
		return buildMessagesRequest(req)
	case "gemini":
		return buildGeminiRequest(req)
	default:
		return nil, unsupported("protocol")
	}
}

// Same-wire extensions (including reasoning.summary) survive the rewrite.
func rewriteEffort(body []byte, id protocol.ID, effort string) ([]byte, error) {
	fields, err := DecodeFields(body)
	if err != nil || fields == nil {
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
		if id == "messages" && effort == "none" {
			delete(options, "effort")
			fields["thinking"] = jsontext.Value(`{"type":"disabled"}`)
		} else {
			options["effort"] = value
			if id == "messages" {
				var thinking struct {
					Type string `json:"type"`
				}
				if json.Unmarshal(fields["thinking"], &thinking) == nil && thinking.Type == "disabled" {
					delete(fields, "thinking")
				}
			}
		}
		if len(options) == 0 {
			delete(fields, key)
		} else {
			fields[key], _ = json.Marshal(options, json.Deterministic(true))
		}
	case "chat":
		fields["reasoning_effort"] = value
	case "gemini":
		genKey, thinkingKey := "generationConfig", "thinkingConfig"
		if fields["generation_config"] != nil {
			if fields[genKey] != nil {
				return nil, unsupported("ambiguous generationConfig")
			}
			genKey = "generation_config"
		}
		gen := map[string]jsontext.Value{}
		if raw := fields[genKey]; len(raw) > 0 && !bytes.Equal(raw, []byte("null")) {
			if err := json.Unmarshal(raw, &gen); err != nil || gen == nil {
				return nil, unsupported("generationConfig")
			}
		}
		if gen["thinking_config"] != nil {
			if gen[thinkingKey] != nil {
				return nil, unsupported("ambiguous thinkingConfig")
			}
			thinkingKey = "thinking_config"
		}
		tc := map[string]jsontext.Value{}
		if raw := gen[thinkingKey]; len(raw) > 0 && !bytes.Equal(raw, []byte("null")) {
			if err := json.Unmarshal(raw, &tc); err != nil || tc == nil {
				return nil, unsupported("thinkingConfig")
			}
		}
		delete(tc, "thinking_budget")
		delete(tc, "thinking_level")
		if normalizeEffort(effort) == "none" {
			delete(tc, "thinkingLevel")
			tc["thinkingBudget"] = jsontext.Value("0")
		} else if level := geminiThinkingLevel(effort); level != "" {
			delete(tc, "thinkingBudget")
			tc["thinkingLevel"], _ = json.Marshal(level)
		}
		gen[thinkingKey], _ = json.Marshal(tc, json.Deterministic(true))
		fields[genKey], _ = json.Marshal(gen, json.Deterministic(true))
	default:
		return nil, unsupported("reasoning effort")
	}
	return json.Marshal(fields, json.Deterministic(true))
}

type call struct{ ID, Name, Arguments string }

func (c call) wire(id protocol.ID) (object, error) {
	if c.ID == "" || c.Name == "" {
		return nil, unsupported("tool identity")
	}
	switch id {
	case "messages":
		if !c.validJSONArgs() {
			return nil, unsupported("tool arguments")
		}
		return object{"type": "tool_use", "id": c.ID, "name": c.Name, "input": jsontext.Value(c.Arguments)}, nil
	case "responses":
		return object{"type": "function_call", "call_id": c.ID, "name": c.Name, "arguments": c.Arguments}, nil
	case "gemini":
		return object{"functionCall": object{"id": c.ID, "name": c.Name, "args": parseJSONObjectArgs(c.Arguments)}}, nil
	default:
		return object{"type": "function", "id": c.ID, "function": object{"name": c.Name, "arguments": c.Arguments}}, nil
	}
}
