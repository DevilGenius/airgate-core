package bridge

import (
	"bytes"
	"encoding/json/jsontext"
	"encoding/json/v2"
	"errors"
	"slices"
	"testing"
)

func TestToolPolicyUsesCanonicalDeclarationsOnly(t *testing.T) {
	action := func(name string) string {
		switch name {
		case "web_search", "file_search":
			return "strip"
		case "code_interpreter", "web_fetch":
			return "deny"
		}
		return ""
	}
	for _, tc := range []struct {
		input    string
		denied   bool
		features []string
	}{
		{`"tools":[{"type":"web_search_preview_2025_03_11"}],"tool_choice":"required","parallel_tool_calls":true`, false, nil},
		{`"tools":[{"type":"web_search_20250305","name":"web_search"},{"name":"read","input_schema":{"type":"object"}}],"tool_choice":{"type":"tool","name":"web_search"}`, false, []string{"tools"}},
		{`"tools":[{"type":"namespace","tools":[{"type":"file_search"},{"type":"function"}]}],"tool_choice":{"type":"allowed_tools","tools":[{"type":"web_search_preview"},{"type":"function"}]}`, false, []string{"tools", "tool_choice"}},
		{`"web_search_options":{"search_context_size":"low"}`, false, nil},
		{`"input":[{"type":"additional_tools","tools":[{"type":"web_search"}]}]`, false, nil},
		{`"tools":[{"type":"web_search"},{"type":"namespace","tools":[{"type":"code_interpreter"}]}]`, true, nil},
		{`"tool_choice":{"type":"web_fetch_20250910"}`, true, nil},
		{`"input":[{"type":"function_call_output","output":[{"type":"additional_tools","tools":[{"type":"code_interpreter"}]}]}]`, true, nil},
		{`"tools":[{"googleSearch":{}}],"toolConfig":{"functionCallingConfig":{"mode":"AUTO"}}`, false, nil},
		{`"tools":[{"google_search":{},"functionDeclarations":[{"name":"read"}]}]`, false, []string{"tools"}},
		{`"tools":[{"fileSearch":{}}]`, false, nil},
		{`"tools":[{"googleSearch":{},"codeExecution":{}}]`, true, nil},
		{`"tools":[{"url_context":{}}]`, true, nil},
	} {
		raw := []byte(`{"model":"alias",` + tc.input + `}`)
		var fields map[string]jsontext.Value
		if err := json.Unmarshal(raw, &fields); err != nil {
			t.Fatal(err)
		}
		wire, err := ApplyToolPolicy(raw, fields, action)
		if tc.denied {
			if !errors.Is(err, ErrToolDenied) {
				t.Fatal(tc.input, err)
			}
			continue
		}
		if err != nil || bytes.Contains(wire, []byte("web_search")) || bytes.Contains(wire, []byte("file_search")) || bytes.Contains(wire, []byte("googleSearch")) || bytes.Contains(wire, []byte("google_search")) || bytes.Contains(wire, []byte("fileSearch")) {
			t.Fatal(tc.input, string(wire), err)
		}
		_, _, req, err := Inspect(fields)
		if err != nil || !slices.Equal(req.Features, tc.features) {
			t.Fatal(string(wire), req, err)
		}
	}
	raw := []byte(`{ "model":"alias", "input":[{"type":"web_search_call"}], "tools":[{"type":"function","name":"web_search","parameters":{"type":"code_interpreter","const":9007199254740993}}] }`)
	var fields map[string]jsontext.Value
	if err := json.Unmarshal(raw, &fields); err != nil {
		t.Fatal(err)
	}
	if wire, err := ApplyToolPolicy(raw, fields, action); err != nil || !bytes.Equal(raw, wire) {
		t.Fatal(string(wire), err)
	}
}
