package bridge

import (
	"bytes"
	"encoding/json/jsontext"
	"encoding/json/v2"
	"errors"
	"strings"
	"testing"

	"github.com/DevilGenius/airgate-sdk/protocol"
)

func TestStableResponsesRequestRewrites(t *testing.T) {
	const tools = `[{"type":"function","name":"read","parameters":{"type":"object","properties":{"z":{"const":9007199254740993},"a":{"type":"string"}}}}]`
	raw := []byte(`{"model":"alias","reasoning_effort":"high","reasoning":{"summary":"auto"},"messages":[{"role":"user","content":"hi"}],"tools":` + tools + `}`)
	var first []byte
	for range 32 {
		var fields map[string]jsontext.Value
		if err := json.Unmarshal(raw, &fields); err != nil {
			t.Fatal(err)
		}
		body, err := Normalize("responses", raw, fields)
		if err != nil {
			t.Fatal(err)
		}
		wire, err := Convert("responses", "responses", protocol.RawRequest{Body: body}, Conversion{Effort: "medium"})
		if err != nil {
			t.Fatal(err)
		}
		if !bytes.Contains(wire.Body, []byte(tools)) || !bytes.Contains(wire.Body, []byte(`"effort":"medium"`)) {
			t.Fatalf("lost schema order or effort override: %s", wire.Body)
		}
		if first != nil && !bytes.Equal(first, wire.Body) {
			t.Fatalf("request changed between turns:\n%s\n%s", first, wire.Body)
		}
		first = wire.Body
	}
}

func generationFixtures() (map[protocol.ID]string, map[protocol.ID]string) {
	requests := map[protocol.ID]string{
		"chat":      `{"model":"alias","messages":[{"role":"system","content":"guide"},{"role":"user","content":"hello"}],"tools":[{"type":"function","function":{"name":"lookup","parameters":{"type":"object"}}}],"max_tokens":123,"temperature":0,"stream":false}`,
		"responses": `{"model":"alias","instructions":"guide","input":"hello","tools":[{"type":"function","name":"lookup","parameters":{"type":"object"}}],"max_output_tokens":123,"temperature":0,"stream":false}`,
		"messages":  `{"model":"alias","system":"guide","messages":[{"role":"user","content":[{"type":"text","text":"hello"}]}],"tools":[{"name":"lookup","input_schema":{"type":"object"}}],"max_tokens":123,"temperature":0,"stream":false}`,
		"gemini":    `{"systemInstruction":{"parts":[{"text":"guide"}]},"contents":[{"role":"user","parts":[{"text":"hello"}]}],"tools":[{"functionDeclarations":[{"name":"lookup","parameters":{"type":"OBJECT"}}]}],"generationConfig":{"maxOutputTokens":123,"temperature":0}}`,
	}
	responses := map[protocol.ID]string{
		"chat":      `{"id":"x","choices":[{"message":{"content":"answer","tool_calls":[{"id":"c1","type":"function","function":{"name":"lookup","arguments":"{}"}}]},"finish_reason":"tool_calls"}],"usage":{"prompt_tokens":10,"completion_tokens":3}}`,
		"responses": `{"id":"x","output":[{"type":"message","content":[{"type":"output_text","text":"answer"}]},{"type":"function_call","call_id":"c1","name":"lookup","arguments":"{}"}],"usage":{"input_tokens":10,"output_tokens":3}}`,
		"messages":  `{"id":"x","content":[{"type":"text","text":"answer"},{"type":"tool_use","id":"c1","name":"lookup","input":{}}],"usage":{"input_tokens":10,"output_tokens":3}}`,
		"gemini":    `{"responseId":"x","candidates":[{"content":{"role":"model","parts":[{"text":"answer"},{"functionCall":{"id":"c1","name":"lookup","args":{}}}]},"finishReason":"STOP"}],"usageMetadata":{"promptTokenCount":10,"candidatesTokenCount":3,"totalTokenCount":13}}`,
	}
	return requests, responses
}

func TestGenerationMatrix(t *testing.T) {
	requests, responses := generationFixtures()
	streamFalse := false
	for in, request := range requests {
		for out, document := range responses {
			t.Run(string(in)+"-"+string(out), func(t *testing.T) {
				raw := protocol.RawRequest{Body: []byte(request), Headers: map[string]string{"anthropic-beta": "vendor"}}
				wire, err := Convert(in, out, raw, Conversion{Model: "alias", Stream: &streamFalse})
				if err != nil {
					t.Fatal(err)
				}
				if in == out {
					if &wire.Body[0] != &raw.Body[0] || wire.Headers["anthropic-beta"] != "vendor" {
						t.Fatal("native copy or header loss")
					}
					return
				}
				if len(wire.Headers) > 0 {
					t.Fatal("provider-specific headers crossed bridge")
				}
				converted := string(wire.Body)
				wantSubstrings := []string{"guide", "hello", "lookup", "123", `"temperature":0`}
				if out != "gemini" {
					wantSubstrings = append(wantSubstrings, `"stream":false`)
				}
				for _, s := range wantSubstrings {
					if !strings.Contains(converted, s) {
						t.Fatalf("missing %s in %s", s, converted)
					}
				}
				data, err := (&Response{From: out, To: in, Model: "alias"}).JSON([]byte(document))
				if err != nil {
					t.Fatal(err)
				}
				decoded := Response{From: in}
				m, err := decode(data)
				if err != nil {
					t.Fatal(err)
				}
				if err = decoded.readDocument(m); err != nil {
					t.Fatal(err)
				}
				modelField := m["model"]
				if in == "gemini" {
					modelField = m["modelVersion"]
				}
				if modelField != "alias" || decoded.text.String() != "answer" || decoded.input != 10 || decoded.output != 3 || len(decoded.calls) != 1 || decoded.calls[0].ID != "c1" {
					t.Fatal(string(data))
				}
			})
		}
	}
}

func TestFilteredChatDoesNotFinishAsSuccessfulGeneration(t *testing.T) {
	for _, target := range []protocol.ID{"responses", "messages"} {
		r := Response{From: "chat", To: target, Model: "alias"}
		if _, err := r.Frame([]byte("data: {\"choices\":[{\"delta\":{\"content\":\"partial\"}}]}\n\n")); err != nil {
			t.Fatal(err)
		}
		data, err := r.Frame([]byte("data: {\"choices\":[{\"delta\":{},\"finish_reason\":\"content_filter\"}]}\n\n"))
		if !errors.Is(err, protocol.ErrUnsupportedSemantics) || r.Finished() || len(data) != 0 {
			t.Fatalf("%s: filtered stream became a completed response: %s %v", target, data, err)
		}
	}
}

func streamFixtures() map[protocol.ID][]string {
	return map[protocol.ID][]string{
		"chat":      {`{"id":"x","choices":[{"delta":{"content":"hello"}}]}`, `{"choices":[{"delta":{"tool_calls":[{"index":0,"id":"c1","function":{"name":"lookup","arguments":"{"}}]}}]}`, `{"choices":[{"delta":{"tool_calls":[{"index":0,"function":{"arguments":"}"}}]},"finish_reason":"tool_calls"}]}`, `{"choices":[],"usage":{"prompt_tokens":12,"completion_tokens":2}}`, `[DONE]`},
		"responses": {`{"type":"response.created","response":{"id":"x"}}`, `{"type":"response.output_text.delta","delta":"hello"}`, `{"type":"response.completed","response":{"output":[{"type":"message","content":[{"type":"output_text","text":"hello"}]},{"type":"function_call","name":"lookup","call_id":"c1","arguments":"{}"}],"usage":{"input_tokens":12,"output_tokens":2}}}`},
		"messages":  {`{"type":"message_start","message":{"id":"x","usage":{"input_tokens":12}}}`, `{"type":"content_block_start","index":0,"content_block":{"type":"text","text":""}}`, `{"type":"content_block_delta","index":0,"delta":{"type":"text_delta","text":"hello"}}`, `{"type":"content_block_stop","index":0}`, `{"type":"content_block_start","index":1,"content_block":{"type":"tool_use","id":"c1","name":"lookup","input":{}}}`, `{"type":"content_block_delta","index":1,"delta":{"type":"input_json_delta","partial_json":"{}"}}`, `{"type":"content_block_stop","index":1}`, `{"type":"message_delta","delta":{"stop_reason":"tool_use"},"usage":{"output_tokens":2}}`, `{"type":"message_stop"}`},
		"gemini":    {`{"responseId":"x","candidates":[{"content":{"role":"model","parts":[{"text":"hello"}]}}]}`, `{"responseId":"x","candidates":[{"content":{"role":"model","parts":[{"functionCall":{"id":"c1","name":"lookup","args":{}}}]},"finishReason":"STOP"}],"usageMetadata":{"promptTokenCount":12,"candidatesTokenCount":2,"totalTokenCount":14}}`},
	}
}

func TestStreamMatrix(t *testing.T) {
	streams := streamFixtures()
	for from, events := range streams {
		for to := range streams {
			if from == to {
				continue
			}
			t.Run(string(from)+"-"+string(to), func(t *testing.T) {
				r := Response{From: from, To: to, Model: "alias"}
				var result bytes.Buffer
				for i, e := range events {
					if r.Complete() == nil {
						t.Fatal("accepted truncated stream")
					}
					data, err := r.Frame([]byte("data: " + e + "\r\n\r\n"))
					if err != nil {
						t.Fatal(i, err)
					}
					if strings.Contains(e, "hello") && i < len(events)-1 && !bytes.Contains(data, []byte("hello")) {
						t.Fatal("text buffered until terminal")
					}
					result.Write(data)
				}
				if err := r.Complete(); err != nil {
					t.Fatal(err)
				}
				terminal := map[protocol.ID]string{"chat": "data: [DONE]", "responses": "event: response.completed", "messages": "event: message_stop", "gemini": `"finishReason":"STOP"`}[to]
				for _, s := range []string{"lookup", "hello", "alias", "12", terminal} {
					if !strings.Contains(result.String(), s) {
						t.Fatalf("missing %s: %s", s, result.String())
					}
				}
				for line := range strings.SplitSeq(result.String(), "\n") {
					if strings.HasPrefix(line, "data: ") && line != "data: [DONE]" && !jsontext.Value(line[6:]).IsValid() {
						t.Fatal(line)
					}
				}
			})
		}
	}
}

func TestNormalizeAndRejectLossyHistory(t *testing.T) {
	raw := []byte(`{"model":"m","vendor":true,"messages":[{"role":"user","content":"a"}],"max_tokens":22}`)
	var fields map[string]jsontext.Value
	if err := json.Unmarshal(raw, &fields); err != nil {
		t.Fatal(err)
	}
	data, err := Normalize("responses", raw, fields)
	if err != nil || fields["input"] == nil || fields["messages"] != nil || !bytes.Contains(data, []byte(`"vendor":true`)) || string(fields["max_output_tokens"]) != "22" {
		t.Fatal(string(data), err)
	}
	for _, body := range []string{`{"input":"a","previous_response_id":"private"}`, `{"input":[{"role":"user","content":[{"type":"input_image"}]}]}`, `{"input":"a","tools":[{"type":"web_search"}]}`} {
		if _, err := Convert("responses", "messages", protocol.RawRequest{Body: []byte(body)}, Conversion{}); !errors.Is(err, protocol.ErrUnsupportedSemantics) {
			t.Fatal(body, err)
		}
	}
}

func TestResponsesIncludeAcrossProtocols(t *testing.T) {
	for _, include := range []string{`[]`, `["reasoning.encrypted_content"]`, `null`} {
		body := `{"model":"gpt-6.2-astra","input":"hello","stream":true,"store":false,"max_output_tokens":512,"reasoning":{"effort":"high"},"include":` + include + `}`
		raw := protocol.RawRequest{Body: []byte(body)}
		for _, out := range []protocol.ID{"messages", "chat"} {
			wire, err := Convert("responses", out, raw, Conversion{})
			if err != nil || bytes.Contains(wire.Body, []byte(`"include"`)) || !bytes.Contains(wire.Body, []byte(`"hello"`)) || !bytes.Contains(wire.Body, []byte(`"high"`)) || !bytes.Contains(wire.Body, []byte(`512`)) {
				t.Fatalf("include=%s to %s: %s, %v", include, out, wire.Body, err)
			}
		}
		if string(raw.Body) != body {
			t.Fatal("cross-protocol attempt mutated original request")
		}
	}
	for _, include := range []string{`["reasoning.encrypted_content","message.output_text.logprobs"]`, `["unknown"]`, `[null]`, `[{}]`, `"reasoning.encrypted_content"`, `false`} {
		raw := protocol.RawRequest{Body: []byte(`{"input":"hello","include":` + include + `}`)}
		wire, err := Convert("responses", "messages", raw, Conversion{})
		if err != nil || bytes.Contains(wire.Body, []byte(`"include"`)) || !bytes.Contains(wire.Body, []byte(`"hello"`)) {
			t.Fatalf("include=%s should be filtered: %s, %v", include, wire.Body, err)
		}
	}
	private := protocol.RawRequest{Body: []byte(`{"input":[{"type":"reasoning","encrypted_content":"private"},{"role":"user","content":"hi"}],"include":["reasoning.encrypted_content"]}`)}
	wire, err := Convert("responses", "messages", private, Conversion{})
	if err != nil || bytes.Contains(wire.Body, []byte("private")) || bytes.Contains(wire.Body, []byte("encrypted_content")) || !bytes.Contains(wire.Body, []byte(`"hi"`)) {
		t.Fatalf("private reasoning history should be dropped cleanly: %s, %v", wire.Body, err)
	}
}

func TestNormalizeNullableLimitsBeforeConverting(t *testing.T) {
	for _, id := range []protocol.ID{"chat", "responses", "messages"} {
		body := []byte(`{"model":"m","input":"hello","max_output_tokens":null,"max_completion_tokens":17,"max_tokens":null}`)
		var fields map[string]jsontext.Value
		if err := json.Unmarshal(body, &fields); err != nil {
			t.Fatal(err)
		}
		wire, err := Normalize(id, body, fields)
		key := map[protocol.ID]string{"chat": "max_completion_tokens", "responses": "max_output_tokens", "messages": "max_tokens"}[id]
		if err != nil || string(fields[key]) != "17" || bytes.Contains(wire, []byte("null")) {
			t.Fatal(id, string(wire), err)
		}
		fields = map[string]jsontext.Value{"max_tokens": jsontext.Value(`42`), "max_completion_tokens": jsontext.Value(`17`)}
		if _, err := Normalize(id, nil, fields); err == nil {
			t.Fatal(id, "accepted ambiguous limit")
		}
	}
	for _, id := range []protocol.ID{"chat", "messages"} {
		wire, err := Convert(id, "responses", protocol.RawRequest{Body: []byte(`{"model":"m","messages":[{"role":"user","content":"hi"}],"max_tokens":32}`)}, Conversion{})
		if err != nil || !bytes.Contains(wire.Body, []byte(`"max_output_tokens":32`)) {
			t.Fatal(id, string(wire.Body), err)
		}
	}
}

func TestEffortOverrideAcrossWireFormats(t *testing.T) {
	bodies := map[protocol.ID]string{
		"chat":      `{"model":"alias","messages":[{"role":"user","content":"hi"}],"reasoning_effort":"ultra"}`,
		"responses": `{"model":"alias","input":"hi","reasoning":{"effort":"ultra"}}`,
		"messages":  `{"model":"alias","messages":[{"role":"user","content":"hi"}],"max_tokens":128,"output_config":{"effort":"ultra"}}`,
		"gemini":    `{"contents":[{"role":"user","parts":[{"text":"hi"}]}],"generationConfig":{"thinkingConfig":{"thinkingLevel":"LOW"}}}`,
	}
	for in, body := range bodies {
		for out, field := range map[protocol.ID]string{
			"chat":      `"reasoning_effort":"high"`,
			"responses": `"reasoning":{"effort":"high","summary":"auto"}`,
			"messages":  `"output_config":{"effort":"high"}`,
			"gemini":    `"thinkingLevel":"HIGH"`,
		} {
			if in == "responses" && out == "responses" {
				field = `"reasoning":{"effort":"high"}`
			}
			wire, err := Convert(in, out, protocol.RawRequest{Body: []byte(body)}, Conversion{Effort: "high"})
			if err != nil || !bytes.Contains(wire.Body, []byte(field)) || bytes.Contains(wire.Body, []byte("ultra")) {
				t.Fatal(in, out, string(wire.Body), err)
			}
		}
	}
}

func TestMessagesRequiredCeiling(t *testing.T) {
	raw, err := Convert("responses", "messages", protocol.RawRequest{Body: []byte(`{"model":"m","input":"hi"}`)}, Conversion{MaxOutput: 512})
	if err != nil || !bytes.Contains(raw.Body, []byte(`"max_tokens":512`)) {
		t.Fatal(string(raw.Body), err)
	}
}

func TestToolHistoryRoundTrip(t *testing.T) {
	raw := protocol.RawRequest{Body: []byte(`{"model":"m","messages":[{"role":"user","content":"hello"},{"role":"assistant","tool_calls":[{"type":"function","id":"c1","function":{"name":"lookup","arguments":"{}"}}]},{"role":"tool","tool_call_id":"c1","content":"result"}]}`)}
	for _, pair := range [][2]protocol.ID{{"chat", "responses"}, {"responses", "messages"}, {"messages", "gemini"}, {"gemini", "chat"}} {
		wire, err := Convert(pair[0], pair[1], raw, Conversion{Model: "m"})
		raw = wire.RawRequest
		if err != nil {
			t.Fatal(pair, err)
		}
	}
	if !bytes.Contains(raw.Body, []byte(`"tool_call_id":"c1"`)) || !bytes.Contains(raw.Body, []byte(`"content":"result"`)) {
		t.Fatal(string(raw.Body))
	}
}

func TestGeminiCodecFeatures(t *testing.T) {
	// 1. Path resolution
	canon, id, model, stream, ok := ResolveStandardPath("/v1beta/models/gemini-2.5-pro:streamGenerateContent")
	if !ok || canon != "/v1beta/models/:streamGenerateContent" || id != "gemini" || model != "gemini-2.5-pro" || !stream {
		t.Fatalf("ResolveStandardPath stream: %q %q %q %v %v", canon, id, model, stream, ok)
	}
	canon, id, model, stream, ok = ResolveStandardPath("/v1beta/models/gemini-2.5-pro:generateContent")
	if !ok || canon != "/v1beta/models/:generateContent" || id != "gemini" || model != "gemini-2.5-pro" || stream {
		t.Fatalf("ResolveStandardPath unary: %q %q %q %v %v", canon, id, model, stream, ok)
	}
	if _, _, _, _, ok := ResolveStandardPath("/v1beta/models/a/b:generateContent"); ok {
		t.Fatal("accepted nested slash in gemini model path")
	}

	// 2. Snake-case Gemini request + OpenAPI schema + nameless functionResponse matching + path Model/Stream folding
	snakeGemini := `{
		"system_instruction":{"parts":[{"text":"be concise"}]},
		"contents":[
			{"role":"user","parts":[{"text":"read it"},{"inline_data":{"mime_type":"image/png","data":"QUJD"}}]},
			{"role":"model","parts":[{"thought":true,"text":"hidden","thought_signature":"sig-1"},{"function_call":{"name":"read_file","args":{"file_path":"a.go"}}}]},
			{"role":"user","parts":[{"function_response":{"name":"read_file","response":{"output":"ok"}}}]}
		],
		"tools":[{"function_declarations":[{"name":"read_file","parameters":{"type":"OBJECT","properties":{"file_path":{"type":"STRING","nullable":true}},"propertyOrdering":["file_path"]}}]}],
		"generation_config":{"max_output_tokens":500,"thinking_config":{"thinking_level":"MEDIUM","include_thoughts":true}}
	}`
	streamTrue := true
	wire, err := Convert("gemini", "responses", protocol.RawRequest{Body: []byte(snakeGemini)}, Conversion{Model: "gemini-2.5-pro", Stream: &streamTrue})
	if err != nil {
		t.Fatal(err)
	}
	out := string(wire.Body)
	for _, want := range []string{`"model":"gemini-2.5-pro"`, `"stream":true`, `"instructions":"be concise"`, `"file_path"`, `"type":["string","null"]`, `"data:image/png;base64,QUJD"`, `"effort":"medium"`, `"summary":"auto"`, `"call_id":"call_1"`, `"output":"ok"`} {
		if !strings.Contains(out, want) {
			t.Fatalf("gemini->responses missing %s:\n%s", want, out)
		}
	}
	for _, forbidden := range []string{"sig-1", "hidden", "propertyOrdering"} {
		if strings.Contains(out, forbidden) {
			t.Fatalf("gemini->responses leaked %s:\n%s", forbidden, out)
		}
	}

	// 3. Gemini thought + signature + Code Assist wrapper -> chat / responses / messages
	wrappedResp := `{"response":{"responseId":"g1","candidates":[{"content":{"role":"model","parts":[{"text":"thinking deeply","thought":true,"thoughtSignature":"sig-secret"},{"text":"final answer"}]},"finishReason":"STOP"}],"usageMetadata":{"promptTokenCount":20,"candidatesTokenCount":4,"thoughtsTokenCount":6,"cachedContentTokenCount":5,"totalTokenCount":30}}}`
	for _, to := range []protocol.ID{"chat", "responses", "messages"} {
		doc, err := (&Response{From: "gemini", To: to, Model: "alias"}).JSON([]byte(wrappedResp))
		if err != nil {
			t.Fatalf("gemini->%s doc: %v", to, err)
		}
		if strings.Contains(string(doc), "sig-secret") || !strings.Contains(string(doc), "thinking deeply") || !strings.Contains(string(doc), "final answer") {
			t.Fatalf("gemini->%s unexpected doc: %s", to, doc)
		}
	}

	// 4. Gemini error format + Inspect + RewriteSSE
	errJSON := EncodeError("gemini", 429, "rate limited", false)
	if !strings.Contains(string(errJSON), `"RESOURCE_EXHAUSTED"`) || !strings.Contains(string(errJSON), `"code":429`) {
		t.Fatalf("unexpected gemini error: %s", errJSON)
	}
	var fields map[string]jsontext.Value
	if err := json.Unmarshal([]byte(`{"model":"gemini-2.5-pro","contents":[{"role":"user","parts":[{"inlineData":{"mimeType":"image/png","data":"QUJD"}}]}],"tools":[{"googleSearch":{}}],"generationConfig":{"maxOutputTokens":256}}`), &fields); err != nil {
		t.Fatal(err)
	}
	_, _, req, err := Inspect(fields)
	if err != nil || req.MaxOutputTokens == nil || *req.MaxOutputTokens != 256 || !strings.Contains(strings.Join(req.Features, ","), "image") || !strings.Contains(strings.Join(req.Features, ","), "search") {
		t.Fatalf("gemini Inspect: %+v %v", req, err)
	}
	rewritten, terminal, err := RewriteSSE([]byte(`data: {"modelVersion":"internal","candidates":[{"finishReason":"STOP"}]}`+"\n\n"), "public")
	if err != nil || !terminal || !strings.Contains(string(rewritten), `"modelVersion":"public"`) {
		t.Fatalf("gemini RewriteSSE: %s terminal=%v err=%v", rewritten, terminal, err)
	}
}
