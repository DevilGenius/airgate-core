package bridge

import (
	"bytes"
	"encoding/json/v2"
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"

	"github.com/DevilGenius/airgate-sdk/protocol"
)

const liteToolTurn = `{"model":"alias","input":[
 {"type":"additional_tools","role":"developer","tools":[
  {"type":"namespace","name":"functions","tools":[{"type":"custom","name":"exec","description":"Run code","format":{"type":"grammar","syntax":"lark","definition":"start: CODE"}},{"type":"function","name":"wait","parameters":{"type":"object"}}]},
  {"type":"namespace","name":"agents","tools":[{"type":"function","name":"wait","parameters":{"type":"object"}}]}]},
 {"role":"developer","content":"guide"},{"role":"user","content":"start"},
 {"type":"custom_tool_call","namespace":"functions","name":"exec","call_id":"call_1","input":"print(\"hello\")\n"},
 {"type":"custom_tool_call_output","call_id":"call_1","output":"hello"},
 {"type":"function_call","namespace":"agents","name":"wait","call_id":"call_2","arguments":"{}"},
 {"type":"function_call_output","call_id":"call_2","output":"done"}],
 "tool_choice":{"type":"custom","namespace":"functions","name":"exec"}}`

func toolRequest(t *testing.T, from, to protocol.ID, body string) Prepared {
	t.Helper()
	p, err := Convert(from, to, protocol.RawRequest{Body: []byte(body)}, Conversion{})
	if err != nil {
		t.Fatalf("%s->%s: %v", from, to, err)
	}
	return p
}

func toolDocument(t *testing.T, r *Response, upstream string) object {
	t.Helper()
	wire, err := r.JSON([]byte(upstream))
	if err != nil {
		t.Fatal(err)
	}
	doc, err := decode(wire)
	if err != nil {
		t.Fatal(err)
	}
	return doc
}

func TestCodexLiteToolsRoundTrip(t *testing.T) {
	const text = "  patch\n\"a\"\\b\t中文🙂\r\n"
	args, _ := json.Marshal(object{"input": text})
	quoted, _ := json.Marshal(string(args))
	for target, upstream := range map[protocol.ID]string{
		"chat":     `{"choices":[{"message":{"tool_calls":[{"type":"function","id":"next","function":{"name":"functions__exec","arguments":` + string(quoted) + `}}]},"finish_reason":"tool_calls"}]}`,
		"messages": `{"content":[{"type":"tool_use","id":"next","name":"functions__exec","input":` + string(args) + `}],"stop_reason":"tool_use"}`,
		"gemini":   `{"candidates":[{"content":{"parts":[{"functionCall":{"id":"next","name":"functions__exec","args":` + string(args) + `}}]},"finishReason":"STOP"}]}`,
	} {
		t.Run(string(target), func(t *testing.T) {
			p := toolRequest(t, "responses", target, liteToolTurn)
			for _, want := range []string{"guide", "Run code", "start: CODE", "call_1", "call_2", "hello", "functions__wait"} {
				if !strings.Contains(string(p.Body), want) {
					t.Fatal(want, string(p.Body))
				}
			}
			for _, name := range []string{"functions__exec", "agents__wait"} {
				if strings.Count(string(p.Body), name) < 2 {
					t.Fatal("missing history", string(p.Body))
				}
			}
			if strings.Count(string(p.Body), "functions__exec") < 3 {
				t.Fatal("missing choice", string(p.Body))
			}
			if other := toolRequest(t, "responses", target, liteToolTurn); !bytes.Equal(p.Body, other.Body) {
				t.Fatal("unstable request")
			}
			r := Response{From: target, To: "responses", Names: p.Names}
			doc := toolDocument(t, &r, upstream)
			item := obj(list(doc["output"])[0])
			if item["type"] != "custom_tool_call" || item["name"] != "exec" || item["namespace"] != "functions" || item["call_id"] != "next" || item["id"] != "ctc_next" || item["input"] != text || item["arguments"] != nil {
				t.Fatal(item)
			}
			// Replay exactly the item the client received, not a hand-built wrapper.
			turn, _ := decode([]byte(liteToolTurn))
			turn["input"] = append(list(turn["input"]), item, object{"type": "custom_tool_call_output", "call_id": "next", "output": "ok"})
			body, _ := json.Marshal(turn)
			second := toolRequest(t, "responses", target, string(body))
			if !bytes.Contains(second.Body, []byte("ctc_next")) && !bytes.Contains(second.Body, []byte(`"next"`)) {
				t.Fatal(string(second.Body))
			}
		})
	}
}

func TestCustomStreamInterleavesFunctionAndCustom(t *testing.T) {
	body := `{"input":"go","tools":[{"type":"custom","name":"patch"},{"type":"namespace","name":"git","tools":[{"type":"function","name":"read"}]}]}`
	p := toolRequest(t, "responses", "chat", body)
	r := Response{From: "chat", To: "responses", Names: p.Names}
	var wire strings.Builder
	for i, fragment := range []struct {
		index          int
		id, name, args string
	}{
		{0, "a", "patch", `{"input":"line\`}, {1, "b", "git__read", `{"n":`}, {0, "", "", `n\uD83D`}, {1, "", "", `42}`}, {0, "", "", `\uDE42"}`},
	} {
		call := object{"index": fragment.index, "id": fragment.id, "function": object{"name": fragment.name, "arguments": fragment.args}}
		data, _ := json.Marshal(object{"choices": []any{object{"index": 0, "delta": object{"tool_calls": []any{call}}}}})
		out, err := r.Frame(append([]byte("data: "), data...))
		if err != nil || len(out) != 0 {
			t.Fatal(i, err, string(out))
		}
	}
	for _, event := range []string{`{"choices":[{"index":0,"finish_reason":"tool_calls","delta":{}}]}`, `[DONE]`} {
		out, err := r.Frame([]byte("data: " + event))
		if err != nil {
			t.Fatal(err)
		}
		wire.Write(out)
	}
	if !r.Finished() || strings.Contains(wire.String(), "git__read") {
		t.Fatal(wire.String())
	}
	var events []string
	for _, line := range strings.Split(wire.String(), "\n") {
		if !strings.HasPrefix(line, "data: ") {
			continue
		}
		ev, err := decode([]byte(line[6:]))
		if err != nil {
			t.Fatal(err)
		}
		events = append(events, str(ev["type"]))
		switch ev["type"] {
		case "response.custom_tool_call_input.delta", "response.custom_tool_call_input.done":
			if ev["item_id"] != "ctc_a" || firstNonNil(ev["input"], ev["delta"]) != "line\n🙂" {
				t.Fatal(ev)
			}
		case "response.function_call_arguments.delta", "response.function_call_arguments.done":
			if ev["item_id"] != "fc_b" || number(ev["output_index"]) != 1 {
				t.Fatal(ev)
			}
		case "response.output_item.added", "response.output_item.done":
			item := obj(ev["item"])
			if item["id"] == "ctc_a" && (item["type"] != "custom_tool_call" || item["arguments"] != nil) {
				t.Fatal(ev)
			}
			if item["id"] == "fc_b" && (item["namespace"] != "git" || item["name"] != "read") {
				t.Fatal(ev)
			}
		}
	}
	for _, want := range []string{"response.custom_tool_call_input.delta", "response.custom_tool_call_input.done", "response.function_call_arguments.delta", "response.function_call_arguments.done", "response.completed"} {
		if strings.Count(wire.String(), "event: "+want+"\n") != 1 {
			t.Fatal(want, events)
		}
	}
}

func TestCustomToolMalformedNeverDelivered(t *testing.T) {
	p := toolRequest(t, "responses", "chat", `{"input":"go","tools":[{"type":"custom","name":"edit"}]}`)
	for _, args := range []string{`{"input":"unfinished`, `{"input":"a","b":"c"}`, `{"input":2}`, `null`, `{}`, `{"input":"1","input":"2"}`} {
		r := Response{From: "chat", To: "responses", Names: p.Names}
		r.calls = []call{{ID: "x", Name: "edit", Arguments: args}}
		if doc, err := r.document(); !errors.Is(err, protocol.ErrUnsupportedSemantics) || doc != nil {
			t.Fatal(args, doc, err)
		}
	}
	r := Response{From: "chat", To: "responses", Names: p.Names}
	out, err := r.Frame([]byte(`data: {"choices":[{"delta":{"tool_calls":[{"index":0,"id":"x","function":{"name":"edit","arguments":"{\"input\":\"a\"}"}}]},"finish_reason":"length"}]}`))
	if err != nil || len(out) > 0 {
		t.Fatal(err, string(out))
	}
	if out, err = r.Frame([]byte(`data: [DONE]`)); err == nil || len(out) != 0 || r.Finished() {
		t.Fatal(string(out), err)
	}
}

func TestToolProjectionCollisionsAndRestrictions(t *testing.T) {
	longNS := strings.Repeat("long", 18)
	decls := []string{`{"type":"function","name":"a__b__c"}`, `{"type":"namespace","name":"a","tools":[{"type":"function","name":"b__c"}]}`, `{"type":"namespace","name":"a__b","tools":[{"type":"custom","name":"c"}]}`, `{"type":"namespace","name":"` + longNS + `","tools":[{"type":"custom","name":"c"}]}`}
	for _, target := range []protocol.ID{"chat", "messages", "gemini"} {
		seen := map[string]string{}
		for round := 0; round < 2; round++ {
			p := toolRequest(t, "responses", target, `{"input":"hello","tools":[`+strings.Join(decls, ",")+`]}`)
			req, err := parseRequest(target, p.Body)
			if err != nil || len(req.Tools) != 4 {
				t.Fatal(err, string(p.Body))
			}
			for _, tool := range req.Tools {
				if len(tool.Name) > 64 {
					t.Fatal(tool.Name)
				}
				r := Response{From: target, To: "responses", Names: p.Names}
				item, err := r.clientCall(call{ID: "a", Name: tool.Name, Arguments: `{"input":"x"}`})
				if err != nil {
					t.Fatal(err)
				}
				key := str(item["namespace"]) + "/" + str(item["name"])
				if round == 1 && seen[key] != tool.Name {
					t.Fatal(key, tool.Name, seen)
				}
				seen[key] = tool.Name
			}
			slices.Reverse(decls)
		}
		if len(seen) != 4 || seen["/a__b__c"] != "a__b__c" || seen[longNS+"/c"] == "" {
			t.Fatal(seen)
		}
	}
	p := toolRequest(t, "responses", "messages", `{"input":"hello","tools":[`+strings.Join(decls, ",")+`],"tool_choice":{"type":"allowed_tools","mode":"required","tools":[{"type":"custom","namespace":"a__b","name":"c"}]}}`)
	m, _ := decode(p.Body)
	if len(list(m["tools"])) != 1 || obj(m["tool_choice"])["type"] != "any" || obj(list(m["tools"])[0])["name"] == "a__b__c" {
		t.Fatal(m)
	}
	r := Response{To: "responses", Names: p.Names}
	if _, err := r.clientCall(call{ID: "x", Name: "not_allowed", Arguments: "{}"}); err == nil {
		t.Fatal("accepted hallucinated tool")
	}
}

func TestChatCustomToolDialects(t *testing.T) {
	for _, tc := range []struct {
		decl, choice, history string
		flat                  bool
	}{
		{`{"type":"custom","custom":{"name":"edit","format":{"type":"grammar","grammar":{"syntax":"lark","definition":"start: TEXT"}}}}`, `{"type":"custom","custom":{"name":"edit"}}`, `{"type":"custom","id":"a","custom":{"name":"edit","input":"raw"}}`, false},
		{`{"type":"custom","name":"edit","format":{"type":"grammar","syntax":"lark","definition":"start: TEXT"}}`, `{"type":"custom","name":"edit"}`, `{"type":"function","id":"a","function":{"name":"edit","arguments":"raw"}}`, true},
	} {
		body := fmt.Sprintf(`{"messages":[{"role":"user","content":"go"},{"role":"assistant","tool_calls":[%s]},{"role":"tool","tool_call_id":"a","content":"done"}],"tools":[%s],"tool_choice":%s}`, tc.history, tc.decl, tc.choice)
		for _, target := range []protocol.ID{"responses", "messages", "gemini"} {
			p := toolRequest(t, "chat", target, body)
			if !bytes.Contains(p.Body, []byte("start: TEXT")) || !bytes.Contains(p.Body, []byte("raw")) {
				t.Fatal(string(p.Body))
			}
			r := Response{From: target, To: "chat", Names: p.Names}
			wire, err := r.clientCall(call{ID: "b", Name: "edit", Arguments: `{"patch":"message"}`})
			if err != nil {
				t.Fatal(err)
			}
			if tc.flat && obj(wire["function"])["arguments"] != "message" || !tc.flat && obj(wire["custom"])["input"] != "message" {
				t.Fatal(wire)
			}
		}
	}
}

func TestCustomPolicyAndHistoryBoundaries(t *testing.T) {
	for _, body := range []string{
		`{"input":"x","tools":[{"type":"custom","name":"a"},{"type":"function","name":"a"}]}`,
		`{"input":"x","tools":[{"type":"custom","name":"a"}],"tool_choice":{"type":"custom","name":"a","namespace":"wrong"}}`,
		`{"input":"x","tools":[{"type":"tool_search","execution":"server"}]}`,
		`{"input":[{"type":"custom_tool_call","name":"a","call_id":"c","input":42}]}`,
		`{"input":[{"type":"custom_tool_call","name":"a","call_id":"c","input":"ok"},{"type":"function_call_output","call_id":"c","output":"wrong"}]}`,
		`{"input":[{"type":"additional_tools","tools":[{"type":"custom","name":"a"}]}],"tools":[{"type":"function","name":"a"}]}`,
	} {
		if _, err := Convert("responses", "messages", protocol.RawRequest{Body: []byte(body)}, Conversion{}); !errors.Is(err, protocol.ErrUnsupportedSemantics) {
			t.Fatal(body, err)
		}
	}
	body := []byte(`{"model":"m","input":"x","tools":[{"type":"function","name":"other"},{"type":"custom","name":"edit"}],"tool_choice":{"type":"allowed_tools","mode":"auto","tools":[{"type":"custom","name":"edit"}]}}`)
	fields, _ := DecodeFields(body)
	if _, err := ApplyToolPolicy(body, fields, func(kind string) string {
		if kind == "custom" {
			return "strip"
		}
		return ""
	}); !errors.Is(err, ErrToolDenied) {
		t.Fatal("exhausted allow-list unexpectedly broadened", err)
	}
	fields, _ = DecodeFields([]byte(liteToolTurn))
	_, _, requirements, err := Inspect(fields)
	if err != nil || !slices.Contains(requirements.Features, "tools") {
		t.Fatal(requirements, err)
	}
}

func TestClientSearchAndToolPolicies(t *testing.T) {
	const ns = `{"type":"namespace","name":"ns","tools":[{"type":"custom","name":"run"}]}`
	body := []byte(`{"model":"m","tools":[{"type":"tool_search","execution":"client","parameters":{"type":"object"}}],"input":[{"role":"user","content":"find"},{"type":"tool_search_call","execution":"client","call_id":"s","arguments":{"query":"run"}},{"type":"tool_search_output","call_id":"s","tools":[` + ns + `]},{"type":"additional_tools","tools":[` + ns + `]}]}`)
	p := toolRequest(t, "responses", "messages", string(body))
	m, _ := decode(p.Body)
	if len(list(m["tools"])) != 2 || !bytes.Contains(p.Body, []byte(`"name":"ns__run"`)) || !bytes.Contains(p.Body, []byte("Available tools: ns__run")) {
		t.Fatal(string(p.Body))
	}
	r := Response{From: "messages", To: "responses", Names: p.Names}
	doc := toolDocument(t, &r, `{"content":[{"type":"tool_use","id":"b","name":"tool_search","input":{"query":"find"}}]}`)
	item := obj(list(doc["output"])[0])
	if item["id"] != "tsc_b" || item["type"] != "tool_search_call" || item["execution"] != "client" || obj(item["arguments"])["query"] != "find" {
		t.Fatal(item)
	}
	fields, _ := DecodeFields(body)
	if _, err := ApplyToolPolicy(body, fields, func(kind string) string {
		if kind == "custom" {
			return "deny"
		}
		return ""
	}); !errors.Is(err, ErrToolDenied) {
		t.Fatal(err)
	}
	raw := protocol.RawRequest{Body: body}
	native, err := Convert("responses", "responses", raw, Conversion{})
	if err != nil || &native.Body[0] != &body[0] {
		t.Fatal(err)
	}
}
