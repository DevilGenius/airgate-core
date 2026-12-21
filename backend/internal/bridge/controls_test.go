package bridge

import (
	"encoding/json/jsontext"
	"encoding/json/v2"
	"errors"
	"slices"
	"strings"
	"testing"

	"github.com/DevilGenius/airgate-sdk/protocol"
)

func convertControl(t *testing.T, from, to protocol.ID, body string) object {
	t.Helper()
	wire, err := Convert(from, to, protocol.RawRequest{Body: []byte(body)}, Conversion{})
	if err != nil {
		t.Fatalf("%s -> %s: %v", from, to, err)
	}
	m, err := decode(wire.Body)
	if err != nil {
		t.Fatal(err)
	}
	return m
}

func TestOutputSchemaMatrix(t *testing.T) {
	const schema = `{"type":"object","properties":{"user_id":{"type":"integer","minimum":9007199254740993}},"required":["user_id"],"additionalProperties":false}`
	const fields = `"name":"answer","description":"info","strict":true,"schema":` + schema
	inputs := map[protocol.ID]string{
		"chat":      `{"messages":[{"role":"user","content":"x"}],"reasoning_effort":"high","response_format":{"type":"json_schema","json_schema":{` + fields + `}}}`,
		"responses": `{"input":"x","reasoning":{"effort":"high"},"text":{"format":{"type":"json_schema",` + fields + `}}}`,
		"messages":  `{"messages":[{"role":"user","content":"x"}],"output_config":{"effort":"high","format":{"type":"json_schema","schema":` + schema + `}}}`,
		"gemini":    `{"contents":[{"parts":[{"text":"x"}]}],"generation_config":{"thinking_config":{"thinking_level":"HIGH"},"response_mime_type":"application/json","response_json_schema":` + schema + `}}`,
	}
	for from, body := range inputs {
		for to := range inputs {
			if from == to {
				continue
			}
			m := convertControl(t, from, to, body)
			var format object
			switch to {
			case "chat":
				format = obj(obj(m["response_format"])["json_schema"])
			case "responses":
				format = obj(obj(m["text"])["format"])
			case "messages":
				cfg := obj(m["output_config"])
				format = obj(cfg["format"])
				if cfg["effort"] != "high" || format["type"] != "json_schema" {
					t.Fatal(from, to, cfg)
				}
			case "gemini":
				gc := obj(m["generationConfig"])
				if gc["responseMimeType"] != "application/json" || gc["thinkingConfig"] == nil {
					t.Fatal(from, to, gc)
				}
				format = object{"schema": gc["responseJsonSchema"]}
			}
			if to == "chat" || to == "responses" {
				if format["strict"] != true || str(format["name"]) == "" || (from == "chat" || from == "responses") && (format["name"] != "answer" || format["description"] != "info") {
					t.Fatal(from, to, format)
				}
			}
			s := obj(format["schema"])
			if number(obj(obj(s["properties"])["user_id"])["minimum"]) != 9007199254740993 || s["additionalProperties"] != false {
				t.Fatal(from, to, s)
			}
		}
	}
}

func TestOutputFormatVariants(t *testing.T) {
	m := convertControl(t, "gemini", "responses", `{"contents":[{"parts":[{"text":"x"}]}],"generationConfig":{"responseSchema":{"type":"OBJECT","properties":{"key_name":{"type":"STRING","nullable":true}}}}}`)
	schema := obj(obj(obj(m["text"])["format"])["schema"])
	if schema["type"] != "object" || len(list(obj(obj(schema["properties"])["key_name"])["type"])) != 2 {
		t.Fatal(schema)
	}
	m = convertControl(t, "responses", "chat", `{"input":"x","text":{"format":{"type":"json_object"}}}`)
	if obj(m["response_format"])["type"] != "json_object" {
		t.Fatal(m)
	}
	for _, format := range []string{`{"type":"json_schema"}`, `{"type":"json_schema","schema":[],"strict":true}`, `{"type":"json_object"}`} {
		if _, err := Convert("responses", "messages", protocol.RawRequest{Body: []byte(`{"input":"x","text":{"format":` + format + `}}`)}, Conversion{}); !errors.Is(err, protocol.ErrUnsupportedSemantics) {
			t.Fatal(format, err)
		}
	}
}

func TestInspectControlRequirements(t *testing.T) {
	for _, tc := range []struct{ fields, feature string }{
		{`"response_format":{"type":"json_object"}`, "structured_output"},
		{`"text":{"format":{"type":"json_schema"}}`, "structured_output"},
		{`"output_config":{"format":{"type":"json_schema"}}`, "structured_output"},
		{`"generationConfig":{"responseMimeType":"application/json"}`, "structured_output"},
		{`"generation_config":{"response_json_schema":{"type":"object"}}`, "structured_output"},
		{`"messages":[{"role":"user","content":[{"type":"document"}]}]`, "file"},
		{`"parallel_tool_calls":false`, "disable_parallel_tools"},
		{`"tool_choice":{"type":"auto","disable_parallel_tool_use":true}`, "disable_parallel_tools"},
		{`"text":{"format":{"type":"text"}},"output_config":{"effort":"high"}`, ""},
	} {
		var fields map[string]jsontext.Value
		if err := json.Unmarshal([]byte(`{"model":"m",`+tc.fields+`}`), &fields); err != nil {
			t.Fatal(err)
		}
		_, _, req, err := Inspect(fields)
		if err != nil || tc.feature == "" && len(req.Features) != 0 || tc.feature != "" && !slices.Contains(req.Features, tc.feature) {
			t.Fatal(tc.fields, req.Features, err)
		}
	}
}

func TestGeminiRejectsSerialToolConstraint(t *testing.T) {
	raw := protocol.RawRequest{Body: []byte(`{"messages":[{"role":"user","content":"x"}],"parallel_tool_calls":false,"tools":[{"type":"function","function":{"name":"run"}}]}`)}
	if _, err := Convert("chat", "gemini", raw, Conversion{}); !errors.Is(err, protocol.ErrUnsupportedSemantics) {
		t.Fatal(err)
	}
	convertControl(t, "chat", "gemini", strings.Replace(string(raw.Body), "false", "true", 1))
}

func TestThinkingModesAndBudgets(t *testing.T) {
	const msg = `{"messages":[{"role":"user","content":"x"}],"thinking":`
	const gem = `{"contents":[{"parts":[{"text":"x"}]}],"generationConfig":{"thinkingConfig":`
	m := convertControl(t, "messages", "gemini", msg+`{"type":"enabled","budget_tokens":3123}}`)
	tc := obj(obj(m["generationConfig"])["thinkingConfig"])
	if number(tc["thinkingBudget"]) != 3123 || tc["thinkingLevel"] != nil {
		t.Fatal(tc)
	}
	m = convertControl(t, "gemini", "messages", gem+`{"thinkingBudget":3123}}}`)
	if th := obj(m["thinking"]); th["type"] != "enabled" || number(th["budget_tokens"]) != 3123 {
		t.Fatal(m)
	}
	for budget, mode := range map[string]string{"0": "disabled", "-1": "adaptive"} {
		m = convertControl(t, "gemini", "messages", gem+`{"thinkingBudget":`+budget+`}}}`)
		if obj(m["thinking"])["type"] != mode || obj(m["thinking"])["budget_tokens"] != nil {
			t.Fatal(m)
		}
	}
	m = convertControl(t, "gemini", "responses", gem+`{"thinkingLevel":"HIGH","includeThoughts":false}}}`)
	if reasoning := obj(m["reasoning"]); reasoning["summary"] != nil || reasoning["effort"] != "high" {
		t.Fatal(m)
	}
	m = convertControl(t, "messages", "chat", msg+`{"type":"adaptive"}}`)
	if m["reasoning_effort"] != "medium" {
		t.Fatal(m)
	}
	m = convertControl(t, "messages", "chat", msg+`{"type":"disabled"}}`)
	if m["reasoning_effort"] != "none" {
		t.Fatal(m)
	}
}

func TestNativeReasoningOverridePreservesSchemaAndAliases(t *testing.T) {
	for _, tc := range []struct {
		id                         protocol.ID
		body, effort, want, absent string
	}{
		{"messages", `{"thinking":{"type":"enabled","budget_tokens":3072},"output_config":{"effort":"high","format":{"type":"json_schema","schema":{"type":"object"}}}}`, "none", `"type":"disabled"`, `"effort"`},
		{"messages", `{"thinking":{"type":"enabled","budget_tokens":3072},"output_config":{"format":{"type":"json_schema","schema":{"type":"object"}}}}`, "high", `"budget_tokens":3072`, `"disabled"`},
		{"gemini", `{"generation_config":{"thinking_config":{"thinking_budget":4096},"response_json_schema":{"type":"object"}}}`, "high", `"thinkingLevel":"HIGH"`, `"thinking_budget"`},
	} {
		got, err := Convert(tc.id, tc.id, protocol.RawRequest{Body: []byte(tc.body)}, Conversion{Effort: tc.effort})
		body := string(got.Body)
		if err != nil || !strings.Contains(body, tc.want) || strings.Contains(body, tc.absent) || !strings.Contains(body, `"type":"object"`) {
			t.Fatal(tc.id, body, err)
		}
	}
}

func TestThinkingBudgetLimitsAndVisibility(t *testing.T) {
	const gem = `{"contents":[{"parts":[{"text":"x"}]}],"generationConfig":{"maxOutputTokens":4096,"thinkingConfig":{"thinkingBudget":8192,"includeThoughts":false}}}`
	m := convertControl(t, "gemini", "messages", gem)
	if th := obj(m["thinking"]); number(th["budget_tokens"]) != 3072 || th["display"] != "omitted" || number(m["max_tokens"]) != 4096 {
		t.Fatal(m)
	}
	if _, err := Convert("gemini", "messages", protocol.RawRequest{Body: []byte(strings.Replace(gem, "4096", "1024", 1))}, Conversion{}); !errors.Is(err, protocol.ErrUnsupportedSemantics) {
		t.Fatal(err)
	}
	for _, tc := range []struct{ thinking, want string }{
		{`{"type":"enabled","budget_tokens":4096}`, "medium"},
		{`{"type":"disabled"}`, "none"},
		{`{"type":"adaptive"}`, ""},
	} {
		effort, err := ReadEffort("messages", map[string]jsontext.Value{"thinking": jsontext.Value(tc.thinking)})
		if err != nil || effort != tc.want {
			t.Fatal(tc.thinking, effort, err)
		}
	}
}

func TestPDFConversionMatrix(t *testing.T) {
	const data = "JVBERi0xLjQ="
	inputs := map[protocol.ID]string{
		"chat":      `{"messages":[{"role":"user","content":[{"type":"file","file":{"filename":"a.pdf","file_data":"data:application/pdf;base64,` + data + `"}}]}]}`,
		"responses": `{"input":[{"role":"user","content":[{"type":"input_file","filename":"a.pdf","file_data":"` + data + `"}]}]}`,
		"messages":  `{"messages":[{"role":"user","content":[{"type":"document","source":{"type":"base64","media_type":"application/pdf","data":"` + data + `"}}]}]}`,
		"gemini":    `{"contents":[{"parts":[{"inlineData":{"mimeType":"application/pdf","data":"` + data + `"}}]}]}`,
	}
	for from, body := range inputs {
		for to := range inputs {
			if from == to {
				continue
			}
			wire, err := Convert(from, to, protocol.RawRequest{Body: []byte(body)}, Conversion{})
			if err != nil {
				t.Fatal(from, to, err)
			}
			req, err := parseRequest(to, wire.Body)
			if err != nil || len(req.Messages) != 1 || len(req.Messages[0].Parts) != 1 {
				t.Fatal(from, to, string(wire.Body), err)
			}
			if p := req.Messages[0].Parts[0]; p.Kind != kindFile || p.MediaType != pdfMIME || p.Data != data {
				t.Fatal(from, to, p)
			}
		}
	}
	url := `{"contents":[{"parts":[{"fileData":{"mimeType":"application/pdf","fileUri":"https://example.org/a.pdf"}}]}]}`
	m := convertControl(t, "gemini", "responses", url)
	if obj(list(obj(list(m["input"])[0])["content"])[0])["file_url"] != "https://example.org/a.pdf" {
		t.Fatal(m)
	}
	other := strings.Replace(inputs["gemini"], "application/pdf", "audio/wav", 1)
	if got := convertControl(t, "gemini", "messages", other); obj(list(got["messages"])[0])["content"] != "[attachment audio/wav]" {
		t.Fatal(got)
	}
}
