package bridge

import (
	"bytes"
	"encoding/json/v2"
	"errors"
	"strings"
	"time"

	"github.com/DevilGenius/airgate-sdk/protocol"
	"github.com/DevilGenius/airgate-sdk/protocol/generation"
)

type responseMode uint8

const (
	responseUnset responseMode = iota
	responseDocument
	responseStream
)

// Response owns one upstream document or stream. Streaming calls maintain
// separate argument buffers while document calls already contain arguments.
type Response struct {
	mode                                      responseMode
	From, To                                  protocol.ID
	Names                                     ToolNames
	responseTools                             responseCalls
	itemStart, partStart                      int
	Model                                     string
	id                                        string
	created                                   int64
	input, output, cached, written            int64
	reasoningTokens                           int64
	geminiCallSeq                             int
	reason                                    string
	text                                      strings.Builder
	reasoning                                 strings.Builder
	calls                                     []call
	started, textStarted, done                bool
	reasoningStarted, reasoningClosed         bool
	reasoningPartHasText, reasoningNeedsSep   bool
	outIndex, reasoningIndex, textIndex       int
	sequence                                  int
	arguments                                 [][]byte
	toolBytes                                 int
	messageStarted, blockOpen, messageStopped bool
	blockIndex                                int64
	blockType                                 string
}

func chatMessageReasoning(m object) string {
	for _, key := range []string{"reasoning_content", "reasoning", "reasoning_text"} {
		if s := str(m[key]); s != "" {
			return s
		}
	}
	return ""
}

// responsesReasoningText extracts visible reasoning text from a Responses
// reasoning item (reasoning_text if present, else summary_text joined by "\n\n").
// Never exposes encrypted_content.
func responsesReasoningText(p object) string {
	var b strings.Builder
	for _, v := range list(p["content"]) {
		part := obj(v)
		if part["type"] == "reasoning_text" {
			b.WriteString(str(part["text"]))
		}
	}
	if b.Len() > 0 {
		return b.String()
	}
	for _, v := range list(p["summary"]) {
		part := obj(v)
		t := str(part["text"])
		if t == "" {
			continue
		}
		if b.Len() > 0 {
			b.WriteString("\n\n")
		}
		b.WriteString(t)
	}
	return b.String()
}

func (r *Response) appendReasoning(text string) {
	if text == "" {
		return
	}
	if r.reasoningNeedsSep && r.reasoning.Len() > 0 {
		r.reasoning.WriteString("\n\n")
		r.reasoningNeedsSep = false
	}
	r.reasoning.WriteString(text)
}

func number(v any) int64 { n, _ := v.(protocol.JSONNumber); i, _ := n.Int64(); return i }
func (r *Response) metadata(m object) {
	if r.id == "" {
		r.id = str(m["id"])
		if r.id == "" {
			r.id = str(m["responseId"])
		}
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
		r.written = number(obj(u["prompt_tokens_details"])["cache_write_tokens"])
		r.output = number(u["completion_tokens"])
		r.reasoningTokens = number(obj(u["completion_tokens_details"])["reasoning_tokens"])
	}
	if u["input_tokens"] != nil {
		r.input = number(u["input_tokens"])
		r.cached = number(obj(u["input_tokens_details"])["cached_tokens"])
		r.written = number(obj(u["input_tokens_details"])["cache_write_tokens"])
		if r.From == "messages" {
			r.cached = number(u["cache_read_input_tokens"])
			r.input += r.cached + number(u["cache_creation_input_tokens"])
		}
	}
	if u["output_tokens"] != nil {
		r.output = number(u["output_tokens"])
		if rt := number(obj(u["output_tokens_details"])["reasoning_tokens"]); rt > 0 {
			r.reasoningTokens = rt
		}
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
		read := min(max(r.cached, 0), max(r.input, 0))
		written := min(max(r.written, 0), max(r.input-read, 0))
		return object{"input_tokens": r.input - read - written, "cache_read_input_tokens": read, "cache_creation_input_tokens": written, "output_tokens": r.output}
	case "gemini":
		return r.geminiUsage()
	default:
		return object{"input_tokens": r.input, "output_tokens": r.output, "total_tokens": r.input + r.output, "input_tokens_details": object{"cached_tokens": r.cached}}
	}
}
func (r *Response) readDocument(m object) error {
	r.metadata(m)
	switch r.From {
	case "chat":
		return readChatDoc(r, m)
	case "messages":
		return readMessagesDoc(r, m)
	case "responses":
		return readResponsesDoc(r, m)
	case "gemini":
		return readGeminiDoc(r, m)
	default:
		return unsupported("response protocol")
	}
}
func (r *Response) document() (object, error) {
	text := r.text.String()
	reasoning := r.reasoning.String()
	if r.started && !r.reasoningStarted && r.To != "chat" && r.To != "gemini" {
		reasoning = ""
	}
	reason := "stop"
	if len(r.calls) > 0 {
		reason = "tool_calls"
	}
	if r.reason == "length" {
		reason = "length"
	}
	var tools []any
	var seen map[string]bool
	if r.Names.allowed != nil && len(r.calls) > 1 {
		seen = make(map[string]bool, len(r.calls))
	}
	for _, c := range r.calls {
		if seen != nil {
			if seen[c.ID] {
				return nil, unsupported("duplicate tool call id")
			}
			seen[c.ID] = true
		}
		wire, err := r.clientCall(c)
		if err != nil {
			return nil, err
		}
		tools = append(tools, wire)
	}
	if r.To == "gemini" {
		return buildGeminiDoc(r, text, reasoning, reason, tools), nil
	}
	m := object{"id": r.id, "model": r.Model, "usage": r.usage()}
	switch r.To {
	case "chat":
		return buildChatDoc(r, m, text, reasoning, reason, tools), nil
	case "messages":
		return buildMessagesDoc(r, m, text, reasoning, reason, tools), nil
	case "responses":
		return buildResponsesDoc(r, m, text, reasoning, reason, tools), nil
	default:
		return nil, unsupported("client protocol")
	}
}
func (r *Response) reasoningItem(text, status string) object {
	summary := []any{}
	if status == "completed" && text != "" {
		summary = append(summary, object{"type": "summary_text", "text": text})
	}
	return object{"type": "reasoning", "id": "rs_" + r.id, "status": status, "summary": summary}
}
func (r *Response) message(text, status string) object {
	parts := []any{}
	if status == "completed" {
		parts = append(parts, object{"type": "output_text", "text": text, "annotations": []any{}})
	}
	return object{"type": "message", "id": "msg_" + r.id, "role": "assistant", "status": status, "content": parts}
}
func (r *Response) JSON(data []byte) ([]byte, error) {
	if r.mode != responseUnset {
		return nil, unsupported("response already started")
	}
	m, err := decode(data)
	if err != nil {
		return nil, err
	}
	// A transport fragment may end at a nested brace. Only claim the
	// document after decoding a complete object.
	r.mode = responseDocument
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
	if r.mode == responseDocument {
		return nil, unsupported("stream after response document")
	}
	r.mode = responseStream
	data := generation.SSEData(frame)
	if len(data) == 0 {
		return nil, nil
	}
	if r.done {
		if string(data) == "[DONE]" {
			return nil, nil
		}
		return nil, unsupported("event after terminal")
	}
	before := r.text.Len()
	beforeReasoning := r.reasoning.Len()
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
		if m["type"] == "ping" && r.started {
			switch r.To {
			case "messages":
				return []byte("event: ping\ndata: {\"type\":\"ping\"}\n\n"), nil
			case "gemini":
				// Google's SDK gets stuck on SSE comments; drop keepalives.
				return nil, nil
			default:
				return []byte(": ping\n\n"), nil
			}
		}
		terminal, err = r.consume(m)
		if err != nil {
			return nil, err
		}
	}
	if r.text.Len()+r.reasoning.Len() > protocol.MaxPayloadBytes {
		return nil, unsupported("stream output limit")
	}
	delta := r.text.String()[before:]
	reasoningDelta := r.reasoning.String()[beforeReasoning:]
	if !terminal && delta == "" && reasoningDelta == "" {
		return nil, nil
	}
	var buf bytes.Buffer
	var encodeErr error
	emit := func(name string, m object) {
		if encodeErr != nil {
			return
		}
		if name != "" {
			m["type"] = name
			buf.WriteString("event: " + name + "\n")
			if r.To == "responses" {
				m["sequence_number"] = r.sequence
				r.sequence++
			}
		}
		buf.WriteString("data: ")
		encodeErr = json.MarshalWrite(&buf, m)
		buf.WriteString("\n\n")
	}
	if !r.started {
		r.start(emit)
		r.started = true
	}
	if reasoningDelta != "" {
		r.emitReasoning(emit, reasoningDelta)
	}
	if delta != "" || (terminal && !r.textStarted && !r.reasoningStarted && len(r.calls) == 0) {
		r.emitText(emit, delta)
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
	if encodeErr != nil {
		return nil, encodeErr
	}
	return buf.Bytes(), nil
}

// Assemble fragmented calls in linear time with a per-stream aggregate cap.
func (r *Response) appendTool(index int64, id, name, args string) error {
	if len(r.arguments) != len(r.calls) || index < 0 || index > int64(len(r.calls)) || index >= 128 {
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
		return consumeChatEvent(r, m)
	case "messages":
		return consumeMessagesEvent(r, m)
	case "responses":
		return consumeResponsesEvent(r, m)
	case "gemini":
		return consumeGeminiEvent(r, m)
	default:
		return false, unsupported("stream protocol")
	}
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
		usage := r.usage()
		usage["output_tokens"] = 0
		emit("message_start", object{"message": object{"id": r.id, "type": "message", "role": "assistant", "model": r.Model, "content": []any{}, "stop_reason": nil, "stop_sequence": nil, "usage": usage}})
	case "responses":
		emit("response.created", object{"response": object{"object": "response", "status": "in_progress", "id": r.id, "created_at": r.created, "model": r.Model, "output": []any{}}})
	case "gemini":
		// Gemini streams candidate chunks directly without an empty start frame.
	}
}
func (r *Response) emitReasoning(emit emitEvent, text string) {
	if text == "" {
		return
	}
	switch r.To {
	case "chat":
		emit("", r.chat(object{"reasoning_content": text}, nil))
		r.reasoningStarted = true
	case "gemini":
		emit("", r.geminiChunk([]any{object{"text": text, "thought": true}}, "", nil))
		r.reasoningStarted = true
	case "messages":
		if r.textStarted || r.reasoningClosed {
			return
		}
		if !r.reasoningStarted {
			r.reasoningIndex = r.outIndex
			r.outIndex++
			emit("content_block_start", object{"index": r.reasoningIndex, "content_block": object{"type": "thinking", "thinking": ""}})
			r.reasoningStarted = true
		}
		emit("content_block_delta", object{"index": r.reasoningIndex, "delta": object{"type": "thinking_delta", "thinking": text}})
	case "responses":
		if r.textStarted || r.reasoningClosed {
			return
		}
		if !r.reasoningStarted {
			r.reasoningIndex = r.outIndex
			r.outIndex++
			emit("response.output_item.added", object{"output_index": r.reasoningIndex, "item": r.reasoningItem("", "in_progress")})
			emit("response.reasoning_summary_part.added", object{"item_id": "rs_" + r.id, "output_index": r.reasoningIndex, "summary_index": 0, "part": object{"type": "summary_text", "text": ""}})
			r.reasoningStarted = true
		}
		emit("response.reasoning_summary_text.delta", object{"item_id": "rs_" + r.id, "output_index": r.reasoningIndex, "summary_index": 0, "delta": text})
	}
}
func (r *Response) closeReasoning(emit emitEvent) {
	if !r.reasoningStarted || r.reasoningClosed {
		return
	}
	r.reasoningClosed = true
	switch r.To {
	case "messages":
		emit("content_block_stop", object{"index": r.reasoningIndex})
	case "responses":
		t := r.reasoning.String()
		id := "rs_" + r.id
		part := object{"type": "summary_text", "text": t}
		emit("response.reasoning_summary_text.done", object{"item_id": id, "output_index": r.reasoningIndex, "summary_index": 0, "text": t})
		emit("response.reasoning_summary_part.done", object{"item_id": id, "output_index": r.reasoningIndex, "summary_index": 0, "part": part})
		emit("response.output_item.done", object{"output_index": r.reasoningIndex, "item": r.reasoningItem(t, "completed")})
	}
}
func (r *Response) emitText(emit emitEvent, text string) {
	r.closeReasoning(emit)
	switch r.To {
	case "chat":
		emit("", r.chat(object{"content": text}, nil))
		r.textStarted = true
	case "gemini":
		emit("", r.geminiChunk([]any{object{"text": text}}, "", nil))
		r.textStarted = true
	case "messages":
		if !r.textStarted {
			r.textIndex = r.outIndex
			r.outIndex++
			emit("content_block_start", object{"index": r.textIndex, "content_block": object{"type": "text", "text": ""}})
			r.textStarted = true
		}
		emit("content_block_delta", object{"index": r.textIndex, "delta": object{"type": "text_delta", "text": text}})
	case "responses":
		if !r.textStarted {
			r.textIndex = r.outIndex
			r.outIndex++
			emit("response.output_item.added", object{"output_index": r.textIndex, "item": r.message("", "in_progress")})
			emit("response.content_part.added", object{"item_id": "msg_" + r.id, "output_index": r.textIndex, "content_index": 0, "part": object{"type": "output_text", "text": "", "annotations": []any{}}})
			r.textStarted = true
		}
		emit("response.output_text.delta", object{"item_id": "msg_" + r.id, "output_index": r.textIndex, "content_index": 0, "delta": text})
	}
}
func (r *Response) finish(emit emitEvent, m object) {
	switch r.To {
	case "chat":
		r.finishChatStream(emit, m)
	case "messages":
		r.finishMessagesStream(emit, m)
	case "responses":
		r.finishResponsesStream(emit, m)
	case "gemini":
		r.finishGeminiStream(emit, m)
	}
}
