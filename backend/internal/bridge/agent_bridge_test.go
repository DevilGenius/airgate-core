package bridge

import (
	"bytes"
	"errors"
	"strings"
	"testing"

	"github.com/DevilGenius/airgate-sdk/protocol"
)

func TestResponsesAgentTurnToMessages(t *testing.T) {
	// A stateless Pi/Magpie turn with a developer prompt and two tool results.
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

func TestAgentOptionsDoNotDiscardExplicitRequirements(t *testing.T) {
	for _, body := range []string{
		`{"input":"a","reasoning":{"summary":"detailed"}}`,
		`{"input":"a","text":{"format":{"type":"json_schema"}}}`,
		`{"input":"a","prompt_cache_key":"key","prompt_cache_retention":"24h"}`,
		`{"input":"a","prompt_cache_key":false}`,
		`{"input":[{"role":"assistant","content":[{"type":"output_text","text":"x","annotations":[{"type":"url_citation"}]}]}]}`,
		`{"input":[{"type":"function_call_output","call_id":"c","output":[{"type":"input_image"}]}]}`,
	} {
		if _, err := Convert("responses", "messages", protocol.RawRequest{Body: []byte(body)}, Conversion{}); !errors.Is(err, protocol.ErrUnsupportedSemantics) {
			t.Fatal(body, err)
		}
	}
}

func TestMessagesPrivateBlocksDoNotLeakAcrossBridge(t *testing.T) {
	const document = `{"id":"m1","content":[{"type":"thinking","thinking":"private","signature":"private"},{"type":"redacted_thinking","data":"private"},{"type":"text","text":"answer"}],"usage":{"input_tokens":12,"output_tokens":6}}`
	frames := []string{
		`{"type":"message_start","message":{"id":"m1","usage":{"input_tokens":12}}}`,
		`{"type":"content_block_start","index":0,"content_block":{"type":"thinking","thinking":""}}`,
		`{"type":"content_block_delta","index":0,"delta":{"type":"thinking_delta","thinking":"private"}}`,
		`{"type":"content_block_delta","index":0,"delta":{"type":"signature_delta","signature":"private"}}`,
		`{"type":"content_block_stop","index":0}`,
		`{"type":"content_block_start","index":1,"content_block":{"type":"redacted_thinking","data":"private"}}`,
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
			if err != nil || i < 7 && len(chunk) != 0 {
				t.Fatalf("frame %d: %s %v", i, chunk, err)
			}
			out.Write(chunk)
		}
		if err := stream.Complete(); err != nil {
			t.Fatal(err)
		}
		for _, result := range []string{string(doc), out.String()} {
			if strings.Contains(result, "private") || !strings.Contains(result, "answer") || !strings.Contains(result, `"total_tokens":18`) {
				t.Fatal(result)
			}
		}
	}
}
