package generation

import (
	"bytes"
	"encoding/json"
	"errors"
	"strings"
	"time"

	"github.com/DevilGenius/airgate-sdk/protocol"
)

// Response owns one upstream stream, including transport-fragment independent
// tool indices. Only the public model name is emitted to the client.
type Response struct {
	From, To                                  protocol.ID
	Model                                     string
	id                                        string
	created                                   int64
	input, output, cached                     int64
	reason                                    string
	text                                      strings.Builder
	calls                                     []call
	started, textStarted, done                bool
	sequence                                  int
	arguments                                 [][]byte
	toolBytes                                 int
	messageStarted, blockOpen, messageStopped bool
	blockIndex                                int64
	blockType                                 string
}

func number(v any) int64 { n, _ := v.(json.Number); i, _ := n.Int64(); return i }
func (r *Response) metadata(m object) {
	if r.id == "" {
		r.id = str(m["id"])
	}
	if r.created == 0 {
		r.created = number(m["created_at"])
		if r.created == 0 {
			r.created = number(m["created"])
		}
		if r.created == 0 {
			r.created = time.Now().Unix()
		}
	}
	u := obj(m["usage"])
	if u["prompt_tokens"] != nil {
		r.input = number(u["prompt_tokens"])
		r.cached = number(obj(u["prompt_tokens_details"])["cached_tokens"])
		r.output = number(u["completion_tokens"])
	}
	if u["input_tokens"] != nil {
		r.input = number(u["input_tokens"])
		r.cached = number(obj(u["input_tokens_details"])["cached_tokens"])
		if r.From == "messages" {
			r.cached = number(u["cache_read_input_tokens"])
			r.input += r.cached + number(u["cache_creation_input_tokens"])
		}
	}
	if u["output_tokens"] != nil {
		r.output = number(u["output_tokens"])
	}
	switch str(m["stop_reason"]) {
	case "max_tokens":
		r.reason = "length"
	case "tool_use":
		r.reason = "tool_calls"
	}
	if m["status"] == "incomplete" {
		r.reason = "length"
	}
}
func (r *Response) usage() object {
	switch r.To {
	case "chat":
		return object{"prompt_tokens": r.input, "completion_tokens": r.output, "total_tokens": r.input + r.output, "prompt_tokens_details": object{"cached_tokens": r.cached}}
	case "messages":
		return object{"input_tokens": r.input - r.cached, "cache_read_input_tokens": r.cached, "output_tokens": r.output}
	default:
		return object{"input_tokens": r.input, "output_tokens": r.output, "total_tokens": r.input + r.output, "input_tokens_details": object{"cached_tokens": r.cached}}
	}
}
func (r *Response) readDocument(m object) error {
	r.metadata(m)
	switch r.From {
	case "chat":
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
		r.text.WriteString(str(msg["content"]))
		for _, v := range list(msg["tool_calls"]) {
			t := obj(v)
			f := obj(t["function"])
			r.calls = append(r.calls, call{str(t["id"]), str(f["name"]), str(f["arguments"])})
		}
	case "messages":
		if list(m["content"]) == nil {
			return unsupported("message content")
		}
		for _, v := range list(m["content"]) {
			p := obj(v)
			switch p["type"] {
			case "text":
				r.text.WriteString(str(p["text"]))
			case "tool_use":
				args, _ := json.Marshal(p["input"])
				r.calls = append(r.calls, call{str(p["id"]), str(p["name"]), string(args)})
			default:
				return unsupported("message block")
			}
		}
	case "responses":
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
			case "reasoning": // Provider-private reasoning is not assistant text.
			default:
				return unsupported("output item")
			}
		}
		if r.text.Len() == 0 {
			r.text.WriteString(str(m["output_text"]))
		}
	default:
		return unsupported("response protocol")
	}
	return nil
}
func (r *Response) document() (object, error) {
	text := r.text.String()
	reason := "stop"
	if len(r.calls) > 0 {
		reason = "tool_calls"
	}
	if r.reason == "length" {
		reason = "length"
	}
	var tools []any
	for _, c := range r.calls {
		wire, err := c.wire(r.To)
		if err != nil {
			return nil, err
		}
		tools = append(tools, wire)
	}
	m := object{"id": r.id, "model": r.Model, "usage": r.usage()}
	switch r.To {
	case "chat":
		msg := object{"role": "assistant", "content": text}
		if tools != nil {
			msg["tool_calls"] = tools
		}
		m["object"] = "chat.completion"
		m["created"] = r.created
		m["choices"] = []any{object{"index": 0, "finish_reason": reason, "message": msg}}
	case "messages":
		m["type"] = "message"
		m["role"] = "assistant"
		m["stop_sequence"] = nil
		m["stop_reason"] = map[string]string{"stop": "end_turn", "length": "max_tokens", "tool_calls": "tool_use"}[reason]
		content := []any{}
		if text != "" || tools == nil {
			content = append(content, object{"type": "text", "text": text})
		}
		m["content"] = append(content, tools...)
	case "responses":
		m["object"] = "response"
		m["created_at"] = r.created
		m["status"] = "completed"
		if reason == "length" {
			m["status"] = "incomplete"
			m["incomplete_details"] = object{"reason": "max_output_tokens"}
		}
		output := []any{}
		if text != "" || tools == nil {
			output = append(output, r.message(text, "completed"))
		}
		for _, t := range tools {
			obj(t)["status"] = "completed"
			obj(t)["id"] = "fc_" + str(obj(t)["call_id"])
		}
		m["output"] = append(output, tools...)
	default:
		return nil, unsupported("client protocol")
	}
	return m, nil
}
func (r *Response) message(text, status string) object {
	parts := []any{}
	if status == "completed" {
		parts = append(parts, object{"type": "output_text", "text": text, "annotations": []any{}})
	}
	return object{"type": "message", "id": "msg_" + r.id, "role": "assistant", "status": status, "content": parts}
}
func (r *Response) JSON(data []byte) ([]byte, error) {
	m, err := decode(data)
	if err != nil {
		return nil, err
	}
	if err = r.readDocument(m); err != nil {
		return nil, err
	}
	doc, err := r.document()
	if err != nil {
		return nil, err
	}
	return json.Marshal(doc)
}

// Finished reports whether the last converted frame terminates the response.
func (r *Response) Finished() bool { return r.done }

func (r *Response) Complete() error {
	if !r.done {
		return errors.New("incomplete generation stream")
	}
	return nil
}

// Frame receives a complete SSE frame, never a gRPC transport fragment.
func (r *Response) Frame(frame []byte) ([]byte, error) {
	var lines [][]byte
	for line := range bytes.SplitSeq(frame, []byte("\n")) {
		if bytes.HasPrefix(line, []byte("data:")) {
			lines = append(lines, bytes.TrimSpace(line[5:]))
		}
	}
	if len(lines) == 0 {
		return nil, nil
	}
	data := bytes.Join(lines, []byte("\n"))
	if r.done {
		if string(data) == "[DONE]" {
			return nil, nil
		}
		return nil, unsupported("event after terminal")
	}
	before := r.text.Len()
	terminal := false
	if string(data) == "[DONE]" {
		if r.From != "chat" || r.reason == "" {
			return nil, unsupported("early stream end")
		}
		terminal = true
	} else {
		m, err := decode(data)
		if err != nil {
			return nil, err
		}
		if m["error"] != nil {
			return nil, unsupported("upstream error")
		}
		terminal, err = r.consume(m)
		if err != nil {
			return nil, err
		}
	}
	if r.text.Len() > 32<<20 {
		return nil, unsupported("stream output limit")
	}
	delta := r.text.String()[before:]
	if !terminal && delta == "" {
		return nil, nil
	}
	var buf bytes.Buffer
	emit := func(name string, m object) {
		if name != "" {
			m["type"] = name
			buf.WriteString("event: " + name + "\n")
			if r.To == "responses" {
				m["sequence_number"] = r.sequence
				r.sequence++
			}
		}
		buf.WriteString("data: ")
		_ = json.NewEncoder(&buf).Encode(m)
		buf.WriteByte('\n')
	}
	if !r.started {
		r.start(emit)
		r.started = true
	}
	if delta != "" || (terminal && !r.textStarted && len(r.calls) == 0) {
		r.emitText(emit, delta)
		r.textStarted = true
	}
	if terminal {
		for i, args := range r.arguments {
			r.calls[i].Arguments = string(args)
		}
		doc, err := r.document()
		if err != nil {
			return nil, err
		}
		r.finish(emit, doc)
		if r.To == "chat" {
			buf.WriteString("data: [DONE]\n\n")
		}
		r.done = true
	}
	return buf.Bytes(), nil
}

// Assemble fragmented calls in linear time with a per-stream aggregate cap.
func (r *Response) appendTool(index int64, id, name, args string) error {
	if index < 0 || index > int64(len(r.calls)) || index >= 128 {
		return unsupported("tool index")
	}
	if index == int64(len(r.calls)) {
		r.calls = append(r.calls, call{})
		r.arguments = append(r.arguments, nil)
	}
	r.toolBytes += len(id) + len(name) + len(args)
	tool := &r.calls[index]
	if r.toolBytes > 4<<20 || len(tool.ID)+len(id) > 1024 || len(tool.Name)+len(name) > 1024 {
		return unsupported("tool size")
	}
	tool.ID += id
	tool.Name += name
	r.arguments[index] = append(r.arguments[index], args...)
	return nil
}

func (r *Response) consume(m object) (bool, error) {
	switch r.From {
	case "chat":
		r.metadata(m)
		for _, v := range list(m["choices"]) {
			c := obj(v)
			if number(c["index"]) != 0 {
				return false, unsupported("multiple choices")
			}
			if s := str(c["finish_reason"]); s != "" {
				r.reason = s
			}
			d := obj(c["delta"])
			if d["refusal"] != nil {
				return false, unsupported("refusal")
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
	case "messages":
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
	case "responses":
		switch m["type"] {
		case "response.created", "response.in_progress":
			r.metadata(obj(m["response"]))
		case "response.output_text.delta":
			r.text.WriteString(str(m["delta"]))
		case "response.completed", "response.incomplete":
			final := obj(m["response"])
			if final == nil || final["output"] == nil && final["output_text"] == nil && r.text.Len() == 0 {
				return false, unsupported("empty response terminal")
			}
			r.metadata(final)
			// Responses includes authoritative function calls in the terminal object.
			if final["output"] != nil || final["output_text"] != nil {
				full := Response{From: r.From}
				if err := full.readDocument(final); err != nil {
					return false, err
				}
				if r.text.Len() == 0 {
					r.text.WriteString(full.text.String())
				} else if full.text.Len() > 0 && full.text.String() != r.text.String() {
					return false, unsupported("inconsistent response deltas")
				}
				r.calls = full.calls
			}
			return true, nil
		case "response.failed", "error", "response.refusal.delta":
			return false, unsupported("response failed or refused")
		}
	default:
		return false, unsupported("stream protocol")
	}
	return false, nil
}

type emitEvent func(string, object)

func (r *Response) chat(delta object, reason any) object {
	return object{"id": r.id, "object": "chat.completion.chunk", "created": r.created, "model": r.Model, "choices": []any{object{"index": 0, "delta": delta, "finish_reason": reason}}}
}
func (r *Response) start(emit emitEvent) {
	switch r.To {
	case "chat":
		emit("", r.chat(object{"role": "assistant"}, nil))
	case "messages":
		emit("message_start", object{"message": object{"id": r.id, "type": "message", "role": "assistant", "model": r.Model, "content": []any{}, "stop_reason": nil, "usage": object{"input_tokens": r.input, "output_tokens": 0}}})
	case "responses":
		emit("response.created", object{"response": object{"object": "response", "status": "in_progress", "id": r.id, "created_at": r.created, "model": r.Model, "output": []any{}}})
	}
}
func (r *Response) emitText(emit emitEvent, text string) {
	switch r.To {
	case "chat":
		emit("", r.chat(object{"content": text}, nil))
	case "messages":
		if !r.textStarted {
			emit("content_block_start", object{"index": 0, "content_block": object{"type": "text", "text": ""}})
		}
		emit("content_block_delta", object{"index": 0, "delta": object{"type": "text_delta", "text": text}})
	case "responses":
		if !r.textStarted {
			emit("response.output_item.added", object{"output_index": 0, "item": r.message("", "in_progress")})
			emit("response.content_part.added", object{"item_id": "msg_" + r.id, "output_index": 0, "content_index": 0, "part": object{"type": "output_text", "text": "", "annotations": []any{}}})
		}
		emit("response.output_text.delta", object{"item_id": "msg_" + r.id, "output_index": 0, "content_index": 0, "delta": text})
	}
}
func (r *Response) finish(emit emitEvent, m object) {
	switch r.To {
	case "chat":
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
	case "messages":
		for i, v := range list(m["content"]) {
			block := obj(v)
			if block["type"] == "tool_use" {
				block["input"] = object{}
				emit("content_block_start", object{"index": i, "content_block": block})
				idx := i
				if r.textStarted {
					idx--
				}
				emit("content_block_delta", object{"index": i, "delta": object{"type": "input_json_delta", "partial_json": r.calls[idx].Arguments}})
			}
			emit("content_block_stop", object{"index": i})
		}
		emit("message_delta", object{"delta": object{"stop_reason": m["stop_reason"], "stop_sequence": nil}, "usage": r.usage()})
		emit("message_stop", object{})
	case "responses":
		for i, v := range list(m["output"]) {
			item := obj(v)
			id := item["id"]
			if item["type"] == "message" {
				emit("response.output_text.done", object{"output_index": i, "content_index": 0, "item_id": id, "text": r.text.String()})
				emit("response.content_part.done", object{"output_index": i, "content_index": 0, "item_id": id, "part": list(item["content"])[0]})
			} else {
				emit("response.output_item.added", object{"output_index": i, "item": object{"id": id, "type": "function_call", "status": "in_progress", "name": item["name"], "call_id": item["call_id"], "arguments": ""}})
				emit("response.function_call_arguments.delta", object{"output_index": i, "item_id": id, "delta": item["arguments"]})
				emit("response.function_call_arguments.done", object{"output_index": i, "item_id": id, "arguments": item["arguments"]})
			}
			emit("response.output_item.done", object{"output_index": i, "item": item})
		}
		emit("response."+str(m["status"]), object{"response": m})
	}
}
