package bridge

import (
	"encoding/json/jsontext"
	"encoding/json/v2"
	"testing"

	"github.com/DevilGenius/airgate-sdk/protocol"
)

func TestConversationHintsBeforeConversion(t *testing.T) {
	for _, tc := range []struct {
		wire            protocol.ID
		body, sid, want string
		implicit        bool
	}{
		{"responses", `{"metadata":{"user_id":"one"},"prompt_cache_key":"p"}`, "header", "sid:one", false},
		{"messages", `{"metadata":{"user_id":"{\"session_id\":\"one\"}"}}`, "", "sid:one", false},
		{"chat", `{"prompt_cache_key":"p"}`, "one", "sid:one", false},
		{"responses", `{"conversation_id":"c","prompt_cache_key":"p"}`, "", "cid:c", false},
		{"responses", `{"prompt_cache_key":"p","input":[{"type":"function_call_output","call_id":"1"}]}`, "", "pcache:p", true},
		{"responses", `{"input":[{"type":"function_call","call_id":"1","name":"f","arguments":"{}"},{"type":"function_call_output","call_id":"1"}]}`, "", "", false},
		{"responses", `{"input":[{"type":"function_call","call_id":"1"},{"type":"function_call_output","call_id":"2"}]}`, "", "", true},
		{"responses", `{"input":[{"type":"custom_tool_call_output","call_id":"1"}]}`, "", "", true},
		{"responses", `{"input":[{"type":"tool_search_call","call_id":"1"},{"type":"tool_search_output","call_id":"1"}]}`, "", "", false},
		{"responses", `{"input":[{"type":"tool_search_output","execution":"server","call_id":"1"}]}`, "", "", false},
		{"responses", `{"input":[{"type":"reasoning","encrypted_content":"sealed"},{"role":"user","content":"function_call_output"}]}`, "", "", false},
		{"images", `{}`, "one", "", false},
	} {
		var fields map[string]jsontext.Value
		if err := json.Unmarshal([]byte(tc.body), &fields); err != nil {
			t.Fatal(err)
		}
		c, err := ReadConversation(tc.wire, fields, func(key string) string {
			if key == "session-id" {
				return tc.sid
			}
			return ""
		})
		if err != nil || c.Session != tc.want || c.NeedsPrevious != tc.implicit {
			t.Fatalf("%s: %+v %v", tc.body, c, err)
		}
	}
}

func TestPreviousHeaderBecomesNativeAnchorOnly(t *testing.T) {
	header := func(key string) string {
		if key == "x-openai-previous-response-id" {
			return "resp_1"
		}
		return ""
	}
	fields := map[string]jsontext.Value{"input": []byte(`"continue"`)}
	c, err := ReadConversation("responses", fields, header)
	if err != nil || c.Previous != "resp_1" {
		t.Fatal(c, err)
	}
	body, err := c.Normalize([]byte(`{"input":"continue"}`), fields)
	if err != nil || string(body) != `{"input":"continue","previous_response_id":"resp_1"}` {
		t.Fatal(string(body), err)
	}
	if _, err := Convert("responses", "messages", protocol.RawRequest{Body: body}, Conversion{}); err == nil {
		t.Fatal("state crossed protocol")
	}
	fields["previous_response_id"] = []byte(`"other"`)
	if _, err := ReadConversation("responses", fields, header); err == nil {
		t.Fatal("ambiguous anchor accepted")
	}
}
