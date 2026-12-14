package bridge

import (
	"bytes"
	"encoding/json/jsontext"
	"encoding/json/v2"
	"errors"
	"strings"

	"github.com/DevilGenius/airgate-sdk/protocol"
)

// Conversation is ingress state, not an execution. A session is a portable
// preference. A previous ID or an unresolved tool result needs provider state;
// neither may be treated as a self-contained history by another wire adapter.
type Conversation struct {
	Session, Previous string
	NeedsPrevious     bool
}

func fieldString(raw jsontext.Value) string {
	var s string
	if len(raw) != 0 && raw[0] == '"' {
		_ = json.Unmarshal(raw, &s)
	}
	return strings.TrimSpace(s)
}

// ReadConversation runs before conversion. Session hints are for local routing,
// not additional headers to forward to a different provider.
func ReadConversation(id protocol.ID, fields map[string]jsontext.Value, header func(string) string) (Conversation, error) {
	var c Conversation
	switch id {
	case "responses", "chat", "messages":
	default:
		return c, nil
	}
	if header == nil {
		header = func(string) string { return "" }
	}
	var metadata struct {
		User string `json:"user_id"`
	}
	if raw := fields["metadata"]; raw != nil {
		_ = json.Unmarshal(raw, &metadata)
	}
	sid := strings.TrimSpace(metadata.User)
	if strings.HasPrefix(sid, "{") {
		var user struct {
			Session string `json:"session_id"`
		}
		if id == "messages" {
			_ = json.Unmarshal([]byte(sid), &user)
		}
		sid = strings.TrimSpace(user.Session)
	} else if id == "messages" {
		if i := strings.LastIndex(sid, "_session_"); i >= 0 {
			sid = strings.TrimSpace(sid[i+len("_session_"):])
		}
	}
	firstHeader := func(names ...string) string {
		for _, name := range names {
			if value := strings.TrimSpace(header(name)); value != "" {
				return value
			}
		}
		return ""
	}
	if sid == "" {
		sid = firstHeader("x-session-id", "session-id", "session_id")
	}
	cid := fieldString(fields["conversation_id"])
	if cid == "" {
		cid = firstHeader("conversation-id", "conversation_id")
	}
	switch {
	case sid != "":
		c.Session = "sid:" + sid
	case cid != "":
		c.Session = "cid:" + cid
	default:
		if key := fieldString(fields["prompt_cache_key"]); key != "" {
			c.Session = "pcache:" + key
		}
	}
	if id != "responses" {
		return c, nil
	}
	raw := fields["previous_response_id"]
	if len(raw) != 0 && raw[0] != '"' && !bytes.Equal(raw, []byte("null")) {
		return c, errors.New("invalid previous_response_id")
	}
	c.Previous = fieldString(raw)
	for _, name := range []string{"x-openai-previous-response-id", "openai-previous-response-id", "previous_response_id"} {
		if v := strings.TrimSpace(header(name)); v != "" {
			if c.Previous != "" && c.Previous != v {
				return c, errors.New("conflicting previous_response_id")
			}
			c.Previous = v
		}
	}
	if len(c.Previous) > 1024 {
		return c, errors.New("invalid previous_response_id")
	}
	if c.Previous == "" {
		var err error
		c.NeedsPrevious, err = needsToolHistory(fields["input"])
		if err != nil {
			return c, err
		}
	}
	return c, nil
}

// Normalize uses exactly the same anchor for selection and execution, including
// clients that send the previous ID in a header rather than the body.
func (c Conversation) Normalize(body []byte, fields map[string]jsontext.Value) ([]byte, error) {
	if c.Previous == "" {
		return body, nil
	}
	value, err := json.Marshal(c.Previous)
	if err != nil || bytes.Equal(fields["previous_response_id"], value) {
		return body, err
	}
	fields["previous_response_id"] = value
	return json.Marshal(fields, json.Deterministic(true))
}

// Never infer replayability from an unrelated call elsewhere in the history.
// Inspect item headers only, not arguments, tool outputs or user text.
func needsToolHistory(raw jsontext.Value) (bool, error) {
	if len(raw) == 0 || raw[0] == '"' || !bytes.Contains(raw, []byte("_output")) && !bytes.Contains(raw, []byte(`\u`)) {
		return false, nil
	}
	type item struct {
		Type      string `json:"type"`
		CallID    string `json:"call_id"`
		Execution string `json:"execution"`
	}
	var items []item
	if raw[0] == '{' {
		items = make([]item, 1)
		if json.Unmarshal(raw, &items[0]) != nil {
			return false, unsupported("input item")
		}
	} else if json.Unmarshal(raw, &items) != nil {
		return false, unsupported("input items")
	}
	type call struct{ kind, id string }
	calls := make(map[call]bool)
	for _, i := range items {
		kind, id := strings.TrimSpace(i.Type), strings.TrimSpace(i.CallID)
		switch kind {
		case "function_call", "custom_tool_call", "local_shell_call", "mcp_tool_call", "tool_search_call":
			calls[call{kind, id}] = true
		case "function_call_output", "custom_tool_call_output", "local_shell_call_output", "mcp_tool_call_output", "tool_search_output":
			if kind == "tool_search_output" && strings.EqualFold(strings.TrimSpace(i.Execution), "server") {
				continue
			}
			if id == "" {
				return false, unsupported("missing tool output call_id")
			}
			callType := strings.TrimSuffix(kind, "_output")
			if kind == "tool_search_output" {
				callType = "tool_search_call"
			}
			if !calls[call{callType, id}] {
				return true, nil
			}
		}
	}
	return false, nil
}

// NativeAnchor observes only genuine native responses, never an ID synthesized
// by a bridge. A created event alone is not evidence of a usable continuation.
type NativeAnchor struct {
	created, completed string
	invalid            bool
}

func NewNativeAnchor(in, out protocol.ID) *NativeAnchor {
	if in != out || out != "responses" {
		return nil
	}
	return new(NativeAnchor)
}

func (a *NativeAnchor) ID() string {
	if a == nil || a.invalid || len(a.completed) > 1024 {
		return ""
	}
	return a.completed
}

func (a *NativeAnchor) observe(kind string, id, status string) {
	if a == nil {
		return
	}
	id = strings.TrimSpace(id)
	if len(id) > 1024 {
		a.invalid = true
		return
	}
	switch kind {
	case "response.created":
		if a.created != "" && a.created != id || a.completed != "" {
			a.invalid = true
		}
		a.created = id
	case "response.completed", "response.done":
		if id == "" {
			id = a.created
		}
		if status != "" && status != "completed" || a.created != "" && a.created != id || a.completed != "" && a.completed != id {
			a.invalid = true
		}
		a.completed = id
	case "response.incomplete", "response.failed", "error":
		a.invalid = true
	}
}
