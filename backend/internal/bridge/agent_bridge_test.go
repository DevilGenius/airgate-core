package bridge

import (
	"bytes"
	"errors"
	"strings"
	"testing"

	"github.com/DevilGenius/airgate-sdk/protocol"
)

func TestResponsesAgentTurnToMessages(t *testing.T) {
	// A stateless agent turn with a developer prompt and two tool results.
	const body = `{
		"model":"gpt-6.2-astra", "store":false, "stream":true, "max_output_tokens":32000,
		"prompt_cache_key":"local-session", "text":{"format":{"type":"text"}},
		"include":["reasoning.encrypted_content","output.encrypted_content"],
		"reasoning":{"effort":"xhigh","summary":"auto"},
		"tools":[{"type":"function","name":"read","strict":false,"parameters":{"type":"object"}}],
		"input":[
			{"role":"developer","content":"Be accurate."},
			{"role":"user","content":[{"type":"input_text","text":"Compare files"}]},
			{"role":"assistant","type":"message","id":"msg_1","status":"completed","content":[{"type":"output_text","text":"Checking.","annotations":[],"logprobs":[]}]},
			{"type":"function_call","call_id":"a","name":"read","arguments":"{}"},
			{"type":"function_call","call_id":"b","name":"read","arguments":"{}"},
			{"type":"function_call_output","call_id":"a","output":[{"type":"input_text","text":"first"}]},
			{"type":"function_call_output","call_id":"b","output":"second"},
			{"role":"user","content":"Continue"}
		]
	}`
	raw := protocol.RawRequest{Body: []byte(body)}
	wire, err := Convert("responses", "messages", raw, Conversion{Effort: "high"})
	if err != nil {
		t.Fatal(err)
	}
	got, err := decode(wire.Body)
	if err != nil {
		t.Fatal(err)
	}
	if got["system"] != "Be accurate." || got["stream"] != true || number(got["max_tokens"]) != 32000 || obj(got["output_config"])["effort"] != "high" {
		t.Fatal(string(wire.Body))
	}
	for _, key := range []string{"prompt_cache_key", "include", "reasoning", "store", "text", "input"} {
		if _, present := got[key]; present {
			t.Fatalf("forwarded %s", key)
		}
	}
	tools := list(got["tools"])
	if len(tools) != 1 || obj(tools[0])["strict"] != nil || obj(obj(tools[0])["input_schema"])["type"] != "object" {
		t.Fatal(tools)
	}
	messages := list(got["messages"])
	if len(messages) != 3 || obj(messages[1])["role"] != "assistant" || obj(messages[2])["role"] != "user" {
		t.Fatal(messages)
	}
	calls, results := list(obj(messages[1])["content"]), list(obj(messages[2])["content"])
	if len(calls) != 3 || len(results) != 3 || obj(calls[0])["text"] != "Checking." || obj(results[2])["text"] != "Continue" {
		t.Fatal(messages)
	}
	for i, id := range []string{"a", "b"} {
		if obj(calls[i+1])["id"] != id || obj(results[i])["tool_use_id"] != id || obj(results[i])["content"] != []string{"first", "second"}[i] {
			t.Fatal(messages)
		}
	}
	native, err := Convert("responses", "responses", raw, Conversion{})
	if err != nil || string(native.Body) != body {
		t.Fatal("changed native retry", err)
	}
}

func TestAgentOptionsFilterUnsupportedFields(t *testing.T) {
	for _, body := range []string{
		`{"input":"a","reasoning":{"summary":"detailed"}}`,
		`{"input":"a","text":{"format":{"type":"json_schema"}}}`,
		`{"input":"a","prompt_cache_key":"key","prompt_cache_retention":"24h"}`,
		`{"input":"a","prompt_cache_key":false}`,
		`{"input":[{"role":"assistant","content":[{"type":"output_text","text":"x","annotations":[{"type":"url_citation"}]}]}]}`,
	} {
		wire, err := Convert("responses", "messages", protocol.RawRequest{Body: []byte(body)}, Conversion{})
		if err != nil {
			t.Fatalf("%s: unexpected error: %v", body, err)
		}
		for _, leaked := range []string{"detailed", "json_schema", "prompt_cache_retention", "prompt_cache_key", "url_citation"} {
			if bytes.Contains(wire.Body, []byte(leaked)) {
				t.Fatalf("%s: leaked %q into %s", body, leaked, wire.Body)
			}
		}
	}
	// Malformed media blocks are still rejected.
	if _, err := Convert("responses", "messages", protocol.RawRequest{Body: []byte(`{"input":[{"type":"function_call_output","call_id":"c","output":[{"type":"input_image"}]}]}`)}, Conversion{}); !errors.Is(err, protocol.ErrUnsupportedSemantics) {
		t.Fatalf("expected invalid input_image to fail, got %v", err)
	}
}

func TestMessagesReasoningForwardsVisibleTextOnly(t *testing.T) {
	const document = `{"id":"m1","content":[{"type":"thinking","thinking":"step by step","signature":"sig-secret"},{"type":"redacted_thinking","data":"redacted-secret"},{"type":"text","text":"answer"}],"usage":{"input_tokens":12,"output_tokens":6}}`
	frames := []string{
		`{"type":"message_start","message":{"id":"m1","usage":{"input_tokens":12}}}`,
		`{"type":"content_block_start","index":0,"content_block":{"type":"thinking","thinking":""}}`,
		`{"type":"content_block_delta","index":0,"delta":{"type":"thinking_delta","thinking":"step by step"}}`,
		`{"type":"content_block_delta","index":0,"delta":{"type":"signature_delta","signature":"sig-secret"}}`,
		`{"type":"content_block_stop","index":0}`,
		`{"type":"content_block_start","index":1,"content_block":{"type":"redacted_thinking","data":"redacted-secret"}}`,
		`{"type":"content_block_stop","index":1}`,
		`{"type":"content_block_start","index":2,"content_block":{"type":"text","text":""}}`,
		`{"type":"content_block_delta","index":2,"delta":{"type":"text_delta","text":"answer"}}`,
		`{"type":"content_block_stop","index":2}`,
		`{"type":"message_delta","delta":{"stop_reason":"end_turn"},"usage":{"output_tokens":6}}`,
		`{"type":"message_stop"}`,
	}
	for _, to := range []protocol.ID{"responses", "chat"} {
		doc, err := (&Response{From: "messages", To: to}).JSON([]byte(document))
		if err != nil {
			t.Fatal(err)
		}
		stream := Response{From: "messages", To: to}
		var out bytes.Buffer
		for i, frame := range frames {
			chunk, err := stream.Frame([]byte("data: " + frame + "\n\n"))
			if err != nil {
				t.Fatalf("%s frame %d: %v", to, i, err)
			}
			// Signature delta and redacted_thinking must never emit output.
			if (i == 3 || i == 5 || i == 6) && len(chunk) != 0 {
				t.Fatalf("%s frame %d emitted secret chunk: %s", to, i, chunk)
			}
			out.Write(chunk)
		}
		if err := stream.Complete(); err != nil {
			t.Fatal(err)
		}
		for _, result := range []string{string(doc), out.String()} {
			for _, secret := range []string{"sig-secret", "redacted-secret"} {
				if strings.Contains(result, secret) {
					t.Fatalf("%s leaked %s: %s", to, secret, result)
				}
			}
			if !strings.Contains(result, "step by step") || !strings.Contains(result, "answer") || !strings.Contains(result, `"total_tokens":18`) {
				t.Fatalf("%s missing visible content: %s", to, result)
			}
		}
		if to == "chat" {
			if !strings.Contains(string(doc), `"reasoning_content":"step by step"`) || !strings.Contains(out.String(), `"reasoning_content":"step by step"`) {
				t.Fatalf("chat missing reasoning_content:\ndoc=%s\nstream=%s", doc, out.String())
			}
		} else {
			if !strings.Contains(string(doc), `"type":"summary_text"`) || !strings.Contains(out.String(), "event: response.reasoning_summary_text.delta") {
				t.Fatalf("responses missing summary_text:\ndoc=%s\nstream=%s", doc, out.String())
			}
		}
	}
}

func TestCrossProtocolReasoningHistoryAndSummaryTranslation(t *testing.T) {
	// 1. Chat history with reasoning_content + extra fields filters cleanly to responses & messages.
	chatBody := `{
		"model":"gpt-6.2-sol",
		"stream":true,
		"extra_top_field":"ignored",
		"reasoning_effort":"high",
		"messages":[
			{"role":"user","content":"1+1?"},
			{"role":"assistant","content":"2","reasoning_content":"1 plus 1 equals 2","reasoning_details":[{"type":"reasoning.text"}]},
			{"role":"user","content":"and +2?"}
		]
	}`
	for _, out := range []protocol.ID{"responses", "messages"} {
		wire, err := Convert("chat", out, protocol.RawRequest{Body: []byte(chatBody)}, Conversion{})
		if err != nil {
			t.Fatalf("chat->%s: %v", out, err)
		}
		for _, stripped := range []string{"reasoning_content", "reasoning_details", "extra_top_field", "1 plus 1 equals 2"} {
			if bytes.Contains(wire.Body, []byte(stripped)) {
				t.Fatalf("chat->%s leaked %q: %s", out, stripped, wire.Body)
			}
		}
		if out == "responses" && !bytes.Contains(wire.Body, []byte(`"reasoning":{"effort":"high","summary":"auto"}`)) {
			t.Fatalf("chat->responses missing summary auto: %s", wire.Body)
		}
	}

	// 2. Effort "none" must not request summary: "auto" on responses.
	noneWire, err := Convert("chat", "responses", protocol.RawRequest{Body: []byte(`{"model":"m","messages":[{"role":"user","content":"hi"}],"reasoning_effort":"none"}`)}, Conversion{})
	if err != nil || bytes.Contains(noneWire.Body, []byte(`"summary"`)) || !bytes.Contains(noneWire.Body, []byte(`"reasoning":{"effort":"none"}`)) {
		t.Fatalf("effort none to responses: %s %v", noneWire.Body, err)
	}

	// 3. Messages history with thinking, redacted_thinking, and cache_control filters cleanly.
	msgBody := `{
		"model":"claude",
		"system":[{"type":"text","text":"sys","cache_control":{"type":"ephemeral"}}],
		"thinking":{"type":"enabled","budget_tokens":4096},
		"messages":[
			{"role":"user","content":[{"type":"text","text":"hi","cache_control":{"type":"ephemeral"}}]},
			{"role":"assistant","content":[{"type":"thinking","thinking":"secret thought","signature":"sig-1"},{"type":"redacted_thinking","data":"enc-1"},{"type":"text","text":"hello"}]},
			{"role":"user","content":"next"}
		]
	}`
	for _, out := range []protocol.ID{"responses", "chat"} {
		wire, err := Convert("messages", out, protocol.RawRequest{Body: []byte(msgBody)}, Conversion{})
		if err != nil {
			t.Fatalf("messages->%s: %v", out, err)
		}
		for _, stripped := range []string{"cache_control", "secret thought", "sig-1", "enc-1"} {
			if bytes.Contains(wire.Body, []byte(stripped)) {
				t.Fatalf("messages->%s leaked %q: %s", out, stripped, wire.Body)
			}
		}
		if out == "responses" && !bytes.Contains(wire.Body, []byte(`"reasoning":{"summary":"auto"}`)) {
			t.Fatalf("messages->responses missing reasoning summary auto: %s", wire.Body)
		}
	}

	// 4. Responses multi-part summary stream -> chat & messages separates parts with "\n\n" and handles tool calls.
	respFrames := []string{
		`{"type":"response.created","response":{"id":"r1"}}`,
		`{"type":"response.output_item.added","output_index":0,"item":{"id":"rs_1","type":"reasoning","summary":[]}}`,
		`{"type":"response.reasoning_summary_part.added","item_id":"rs_1","output_index":0,"summary_index":0,"part":{"type":"summary_text","text":""}}`,
		`{"type":"response.reasoning_summary_text.delta","delta":"Part 1"}`,
		`{"type":"response.reasoning_summary_part.added","item_id":"rs_1","output_index":0,"summary_index":1,"part":{"type":"summary_text","text":""}}`,
		`{"type":"response.reasoning_summary_text.delta","delta":"Part 2"}`,
		`{"type":"response.output_item.done","output_index":0,"item":{"id":"rs_1","type":"reasoning","encrypted_content":"enc-secret","summary":[{"type":"summary_text","text":"Part 1"},{"type":"summary_text","text":"Part 2"}]}}`,
		`{"type":"response.output_text.delta","delta":"Answer"}`,
		`{"type":"response.output_item.added","output_index":2,"item":{"id":"fc_1","type":"function_call","call_id":"c1","name":"lookup"}}`,
		`{"type":"response.function_call_arguments.delta","output_index":2,"delta":"{}"}`,
		`{"type":"response.completed","response":{"output":[{"type":"reasoning","encrypted_content":"enc-secret","summary":[{"type":"summary_text","text":"Part 1"},{"type":"summary_text","text":"Part 2"}]},{"type":"message","content":[{"type":"output_text","text":"Answer"}]},{"type":"function_call","call_id":"c1","name":"lookup","arguments":"{}"}],"usage":{"input_tokens":10,"output_tokens":5}}}`,
	}
	for _, to := range []protocol.ID{"chat", "messages"} {
		r := Response{From: "responses", To: to, Model: "alias"}
		var out bytes.Buffer
		for i, frame := range respFrames {
			chunk, err := r.Frame([]byte("data: " + frame + "\n\n"))
			if err != nil {
				t.Fatalf("responses->%s frame %d: %v", to, i, err)
			}
			out.Write(chunk)
		}
		if err := r.Complete(); err != nil {
			t.Fatal(err)
		}
		text := out.String()
		if strings.Contains(text, "enc-secret") {
			t.Fatalf("responses->%s leaked encrypted_content: %s", to, text)
		}
		if to == "chat" {
			for _, want := range []string{`"reasoning_content":"Part 1"`, `"reasoning_content":"\n\nPart 2"`, `"content":"Answer"`, `"lookup"`, `data: [DONE]`} {
				if !strings.Contains(text, want) {
					t.Fatalf("responses->chat missing %s:\n%s", want, text)
				}
			}
		} else {
			for _, want := range []string{`"type":"thinking"`, `"thinking":"Part 1"`, `"thinking":"\n\nPart 2"`, `"type":"text"`, `"text":"Answer"`, `"type":"tool_use"`, `"index":2`} {
				if !strings.Contains(text, want) {
					t.Fatalf("responses->messages missing %s:\n%s", want, text)
				}
			}
			// Thinking (0), text (1), and tool_use (2) each get exactly one stop.
			if strings.Count(text, "event: content_block_stop") != 3 {
				t.Fatalf("responses->messages expected 3 content_block_stop:\n%s", text)
			}
		}
	}

	// 5. Non-streaming Responses with multi-part summary -> chat & messages.
	respDoc := `{"id":"r2","output":[{"type":"reasoning","encrypted_content":"enc-secret","summary":[{"type":"summary_text","text":"First"},{"type":"summary_text","text":"Second"}]},{"type":"message","content":[{"type":"output_text","text":"Done"}]}],"usage":{"input_tokens":8,"output_tokens":4}}`
	chatDoc, err := (&Response{From: "responses", To: "chat", Model: "alias"}).JSON([]byte(respDoc))
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(chatDoc), "enc-secret") || !strings.Contains(string(chatDoc), `"reasoning_content":"First\n\nSecond"`) || !strings.Contains(string(chatDoc), `"content":"Done"`) {
		t.Fatalf("non-stream responses->chat: %s", chatDoc)
	}
	msgDoc, err := (&Response{From: "responses", To: "messages", Model: "alias"}).JSON([]byte(respDoc))
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(msgDoc), "enc-secret") || !strings.Contains(string(msgDoc), `"thinking":"First\n\nSecond"`) || !strings.Contains(string(msgDoc), `"text":"Done"`) {
		t.Fatalf("non-stream responses->messages: %s", msgDoc)
	}

	// 6. Reasoning + tool_call with no text (ensures thinking block closes cleanly before tool_use).
	toolOnlyFrames := []string{
		`{"type":"response.created","response":{"id":"r3"}}`,
		`{"type":"response.reasoning_summary_text.delta","delta":"Need tool"}`,
		`{"type":"response.output_item.added","output_index":1,"item":{"id":"fc_1","type":"function_call","call_id":"c1","name":"lookup","arguments":"{}"}}`,
		`{"type":"response.completed","response":{"usage":{"input_tokens":5,"output_tokens":3}}}`,
	}
	r := Response{From: "responses", To: "messages", Model: "alias"}
	var toolOnlyOut bytes.Buffer
	for _, frame := range toolOnlyFrames {
		chunk, err := r.Frame([]byte("data: " + frame + "\n\n"))
		if err != nil {
			t.Fatal(err)
		}
		toolOnlyOut.Write(chunk)
	}
	if err := r.Complete(); err != nil {
		t.Fatal(err)
	}
	if strings.Count(toolOnlyOut.String(), "event: content_block_stop") != 2 || !strings.Contains(toolOnlyOut.String(), `"index":0`) || !strings.Contains(toolOnlyOut.String(), `"index":1`) {
		t.Fatalf("reasoning+tool_use without text:\n%s", toolOnlyOut.String())
	}
}

func TestCrossProtocolPromptCacheKeyPreservation(t *testing.T) {
	chatReq := protocol.RawRequest{Body: []byte(`{"model":"gpt-5.4","prompt_cache_key":"conv-123","messages":[{"role":"user","content":"hi"}]}`)}
	respWire, err := Convert("chat", "responses", chatReq, Conversion{})
	if err != nil {
		t.Fatalf("chat->responses: %v", err)
	}
	if !bytes.Contains(respWire.Body, []byte(`"prompt_cache_key":"conv-123"`)) {
		t.Fatalf("chat->responses lost prompt_cache_key: %s", respWire.Body)
	}

	respReq := protocol.RawRequest{Body: []byte(`{"model":"gpt-5.4","prompt_cache_key":"conv-456","input":"hi"}`)}
	chatWire, err := Convert("responses", "chat", respReq, Conversion{})
	if err != nil {
		t.Fatalf("responses->chat: %v", err)
	}
	if !bytes.Contains(chatWire.Body, []byte(`"prompt_cache_key":"conv-456"`)) {
		t.Fatalf("responses->chat lost prompt_cache_key: %s", chatWire.Body)
	}

	for _, target := range []protocol.ID{"messages", "gemini"} {
		wire, err := Convert("chat", target, chatReq, Conversion{})
		if err != nil {
			t.Fatalf("chat->%s: %v", target, err)
		}
		if bytes.Contains(wire.Body, []byte("prompt_cache_key")) {
			t.Fatalf("chat->%s leaked prompt_cache_key: %s", target, wire.Body)
		}
	}

	nonStringWire, err := Convert("chat", "responses", protocol.RawRequest{Body: []byte(`{"model":"gpt-5.4","prompt_cache_key":false,"messages":[{"role":"user","content":"hi"}]}`)}, Conversion{})
	if err != nil {
		t.Fatalf("non-string prompt_cache_key failed: %v", err)
	}
	if bytes.Contains(nonStringWire.Body, []byte("prompt_cache_key")) {
		t.Fatalf("non-string prompt_cache_key leaked: %s", nonStringWire.Body)
	}
}
