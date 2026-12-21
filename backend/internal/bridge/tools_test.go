package bridge

import (
	"encoding/json/jsontext"
	"encoding/json/v2"
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"

	"github.com/DevilGenius/airgate-sdk/protocol"
)

func TestToolNamesAreBijectiveAndRequestScoped(t *testing.T) {
	long := "mcp__" + strings.Repeat("project_", 10) + "read"
	convert := func(extra string) (Prepared, object, string) {
		t.Helper()
		raw := fmt.Sprintf(`{"messages":[{"role":"assistant","content":[{"type":"tool_use","name":%q,"id":"a","input":{}}]},{"role":"user","content":[{"type":"tool_result","tool_use_id":"a","content":"done"}]}],"tools":[{"name":%q,"input_schema":{"type":"object"}}%s],"tool_choice":{"type":"tool","name":%q,"disable_parallel_tool_use":true}}`, long, long, extra, long)
		p, err := Convert("messages", "responses", protocol.RawRequest{Body: []byte(raw)}, Conversion{})
		if err != nil {
			t.Fatal(err)
		}
		m, err := decode(p.Body)
		if err != nil {
			t.Fatal(err)
		}
		name := str(obj(list(m["tools"])[0])["name"])
		if name == "" || len(name) > 64 || obj(m["tool_choice"])["name"] != name || obj(list(m["input"])[0])["name"] != name || m["parallel_tool_calls"] != false {
			t.Fatal(string(p.Body))
		}
		return p, m, name
	}
	first, _, short := convert("")
	second, m, other := convert(fmt.Sprintf(`,{"name":%q,"input_schema":{"type":"object"}}`, short))
	if short == other || obj(list(m["tools"])[1])["name"] != short || first.Names.restore(short) != long || second.Names.restore(short) != short || second.Names.restore(other) != long {
		t.Fatal(m)
	}
	r := Response{From: "responses", To: "messages", Names: second.Names}
	data, err := r.JSON([]byte(fmt.Sprintf(`{"output":[{"type":"function_call","call_id":"a","name":%q,"arguments":"{}"}]}`, other)))
	if err != nil || !strings.Contains(string(data), long) {
		t.Fatal(string(data), err)
	}
}

func TestMessagesStructuredToolDiscoveryAndMedia(t *testing.T) {
	const body = `{"model":"agent","tools":[{"name":"read","defer_loading":true,"input_schema":{"type":"object"}},{"name":"hidden","custom":{"defer_loading":true},"input_schema":{"type":"object"}}],"messages":[{"role":"user","content":[{"type":"tool_result","tool_use_id":"search","content":[{"type":"tool_reference","tool_name":"read"},{"type":"text","text":"hidden"}]},{"type":"tool_result","tool_use_id":"a","is_error":true,"content":[{"type":"text","text":"failed"},{"type":"image","source":{"type":"base64","media_type":"image/png","data":"QUJD"}}]},{"type":"image","source":{"type":"url","url":"https://example.org/image.png"}}]}]}`
	var fields map[string]jsontext.Value
	if err := json.Unmarshal([]byte(body), &fields); err != nil {
		t.Fatal(err)
	}
	_, _, req, err := Inspect(fields)
	if err != nil || !slices.Contains(req.Features, "image") {
		t.Fatal(req, err)
	}
	wire, err := Convert("messages", "responses", protocol.RawRequest{Body: []byte(body)}, Conversion{})
	if err != nil {
		t.Fatal(err)
	}
	m, err := decode(wire.Body)
	tools := list(m["tools"])
	if err != nil || len(tools) != 1 || obj(tools[0])["name"] != "read" || obj(tools[0])["defer_loading"] != nil {
		t.Fatal(m, err)
	}
	for _, s := range []string{"[tool_error]", "failed", "data:image/png;base64,QUJD", "https://example.org/image.png"} {
		if !strings.Contains(string(wire.Body), s) {
			t.Fatal(s, string(wire.Body))
		}
	}
	back, err := Convert("responses", "messages", wire.RawRequest, Conversion{})
	if err != nil || !strings.Contains(string(back.Body), `"media_type":"image/png"`) {
		t.Fatal(string(back.Body), err)
	}
}

func TestParallelChoiceAndNonportableTools(t *testing.T) {
	for _, flag := range []bool{true, false} {
		wire, err := Convert("responses", "messages", protocol.RawRequest{Body: []byte(fmt.Sprintf(`{"model":"m","input":"hi","parallel_tool_calls":%t,"tools":[{"type":"function","name":"get"}]}`, flag))}, Conversion{})
		if err != nil {
			t.Fatal(err)
		}
		m, _ := decode(wire.Body)
		if c := obj(m["tool_choice"]); c["type"] != "auto" || c["disable_parallel_tool_use"] != !flag {
			t.Fatal(m)
		}
		var fields map[string]jsontext.Value
		if err := json.Unmarshal(wire.Body, &fields); err != nil {
			t.Fatal(err)
		}
		_, _, req, err := Inspect(fields)
		if err != nil || !slices.Contains(req.Features, "parallel_tools") {
			t.Fatal(req, err)
		}
	}
	// Extra tool fields such as allowed_callers are filtered cleanly across protocols.
	filteredWire, err := Convert("messages", "responses", protocol.RawRequest{Body: []byte(`{"messages":[{"role":"user","content":"hi"}],"tools":[{"name":"a","allowed_callers":["code_execution"],"input_schema":{"type":"object"}}]}`)}, Conversion{})
	if err != nil || strings.Contains(string(filteredWire.Body), "allowed_callers") || !strings.Contains(string(filteredWire.Body), `"name":"a"`) {
		t.Fatalf("expected allowed_callers to be filtered: %s, %v", filteredWire.Body, err)
	}
	for _, opt := range []string{
		`"tools":[{"type":"tool_search_tool_regex_20251119","name":"search"}]`,
		`"tools":[{"name":"a","input_schema":{"type":"array"}}]`,
		`"tools":[{"name":"a","input_schema":{"type":"object","properties":[]}}]`,
		`"tool_choice":{"type":"tool","name":"missing"}`,
		`"tool_choice":{"type":"auto","disable_parallel_tool_use":"yes"}`,
	} {
		if _, err := Convert("messages", "responses", protocol.RawRequest{Body: []byte(`{"messages":[{"role":"user","content":"hi"}],` + opt + `}`)}, Conversion{}); !errors.Is(err, protocol.ErrUnsupportedSemantics) {
			t.Fatal(opt, err)
		}
	}
}

func TestResponsesParallelDeltasWithPartialTerminal(t *testing.T) {
	for _, output := range []string{"", `,"output":[]`, `,"output":[{"type":"function_call","id":"f2","name":"second","call_id":"c2","arguments":"{}"}]`} {
		r := Response{From: "responses", To: "messages", Model: "visible", Names: ToolNames{original: map[string]string{"short": "restored"}}}
		var got strings.Builder
		for _, event := range []string{
			`{"type":"response.created","response":{"id":"r"}}`, `{"type":"ping"}`,
			`{"type":"response.output_text.delta","delta":"answer"}`, `{"type":"ping"}`,
			`{"type":"response.output_item.added","output_index":3,"item":{"type":"function_call","name":"second","id":"f2","call_id":"c2"}}`,
			`{"type":"response.output_item.added","output_index":1,"item":{"type":"function_call","name":"short","id":"f1","call_id":"c1"}}`,
			`{"type":"response.function_call_arguments.delta","item_id":"f1","delta":"{"}`,
			`{"type":"response.function_call_arguments.delta","output_index":3,"delta":"{}"}`,
			`{"type":"response.function_call_arguments.delta","output_index":1,"delta":"\"x\":1}"}`,
			`{"type":"response.function_call_arguments.done","item_id":"f2","arguments":"{}"}`,
			`{"type":"response.output_item.done","output_index":3,"item":{"type":"function_call","name":"second","id":"f2","call_id":"c2","arguments":"{}"}}`,
			`{"type":"response.completed","response":{"usage":{"input_tokens":100,"output_tokens":5,"input_tokens_details":{"cached_tokens":30,"cache_write_tokens":20}}` + output + `}}`,
		} {
			frame, err := r.Frame([]byte("data: " + event + "\n\n"))
			if err != nil {
				t.Fatal(event, err)
			}
			got.Write(frame)
		}
		text := got.String()
		if !r.Finished() || strings.Count(text, "event: content_block_stop") != 3 || strings.Count(text, "event: ping") != 1 || strings.Index(text, "restored") > strings.Index(text, "second") {
			t.Fatal(text)
		}
		for _, s := range []string{`"name":"restored"`, `"name":"second"`, `"partial_json":"{\"x\":1}"`, `"input_tokens":50`, `"cache_creation_input_tokens":20`, `"stop_reason":"tool_use"`, "event: message_stop"} {
			if strings.Count(text, s) != 1 {
				t.Fatal(s, text)
			}
		}
	}
}

func TestResponsesInterleavedItemsDuringToolArguments(t *testing.T) {
	const start = `{"type":"response.output_item.added","output_index":1,"item":{"type":"function_call","name":"read","id":"f","call_id":"c"}}`
	const prefix = `{"type":"response.function_call_arguments.delta","item_id":"f","delta":"{\"x\":1"}`
	const closeArgs = `{"type":"response.function_call_arguments.delta","item_id":"f","delta":"}"}`
	const reasoning = `{"type":"response.output_item.done","output_index":0,"item":{"type":"reasoning","encrypted_content":"private-token"}}`
	const search = `{"type":"response.output_item.done","output_index":0,"item":{"type":"web_search_call","status":"completed"}}`
	const done = `{"type":"response.function_call_arguments.done","item_id":"f"}`
	const terminal = `{"type":"response.completed","response":{"status":"completed"}}`
	// No final argument snapshot: a dropped closing brace cannot be repaired.
	for _, events := range [][]string{
		{start, prefix, reasoning, closeArgs, done, terminal},
		{start, prefix, closeArgs, reasoning, done, terminal},
	} {
		r := Response{From: "responses", To: "messages"}
		var wire strings.Builder
		for _, event := range events {
			out, err := r.Frame([]byte("data: " + event))
			if err != nil {
				t.Fatal(event, err)
			}
			wire.Write(out)
		}
		if !r.Finished() || strings.Contains(wire.String(), "private-token") || strings.Count(wire.String(), `"partial_json":"{\"x\":1}"`) != 1 {
			t.Fatal(wire.String())
		}
	}
	// A hosted search item has no Messages mapping. Fail without emitting
	// a truncated call or falsely marking the stream complete.
	r := Response{From: "responses", To: "messages"}
	for _, event := range []string{start, prefix} {
		if _, err := r.Frame([]byte("data: " + event)); err != nil {
			t.Fatal(err)
		}
	}
	if out, err := r.Frame([]byte("data: " + search)); !errors.Is(err, protocol.ErrUnsupportedSemantics) || len(out) != 0 || r.Finished() {
		t.Fatal(string(out), err)
	}
}

func TestResponsesTextSnapshotsOnlyEmitMissingSuffix(t *testing.T) {
	r := Response{From: "responses", To: "messages"}
	for i, tc := range []struct{ event, want string }{
		{`{"type":"response.output_text.delta","delta":"a"}`, "a"},
		{`{"type":"response.output_text.done","text":"ab"}`, "ab"},
		{`{"type":"response.output_item.done","item":{"type":"message","content":[{"type":"output_text","text":"ab"}]}}`, "ab"},
		{`{"type":"response.output_item.done","item":{"type":"message","content":[{"type":"output_text","text":"cd"}]}}`, "abcd"},
		{`{"type":"response.completed","response":{"usage":{"output_tokens":4}}}`, "abcd"},
	} {
		if _, err := r.Frame([]byte("data: " + tc.event)); err != nil || r.text.String() != tc.want {
			t.Fatal(i, r.text.String(), err)
		}
	}
}

func TestResponsesRejectConflictingOrIncompleteCalls(t *testing.T) {
	for _, bad := range []string{`{"type":"response.function_call_arguments.delta","output_index":2,"item_id":"other","delta":"{}"}`, `{"type":"response.completed","response":{}}`, `{"type":"response.failed"}`} {
		r := Response{From: "responses", To: "messages"}
		if _, err := r.Frame([]byte(`data: {"type":"response.output_item.added","output_index":2,"item":{"type":"function_call","id":"f","call_id":"a","name":"read"}}`)); err != nil {
			t.Fatal(err)
		}
		if _, err := r.Frame([]byte("data: " + bad)); err == nil || r.Finished() {
			t.Fatal(bad, err)
		}
	}
}
