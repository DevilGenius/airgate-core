package bridge

import (
	"github.com/DevilGenius/airgate-sdk/protocol"
)

// Prepared binds the wire request to its inverse projection. Only RawRequest
// crosses the plugin boundary. The projection is immutable across retries.
type Prepared struct {
	protocol.RawRequest
	Names ToolNames
}

// All lookups use the exact upstream name, never a split on a delimiter.
type ToolNames struct {
	original map[string]string
	special  map[string]toolIdentity
	allowed  map[string]bool
}

func (n ToolNames) restore(wire string) string {
	if name, ok := n.original[wire]; ok {
		return name
	}
	return wire
}

// A structured tool_reference can activate a declared deferred tool. Never
// interpret arbitrary prose or JSON embedded in tool output as a declaration.
func discoveredTools(m object) map[string]bool {
	active := make(map[string]bool)
	if choice := obj(m["tool_choice"]); choice["type"] == "tool" {
		active[str(choice["name"])] = true
	}
	for _, msg := range list(m["messages"]) {
		for _, block := range list(obj(msg)["content"]) {
			p := obj(block)
			switch p["type"] {
			case "tool_reference":
				active[str(p["tool_name"])] = true
			case "tool_use":
				active[str(p["name"])] = true
			case "tool_result":
				if p["is_error"] == true {
					continue
				}
				for _, part := range list(p["content"]) {
					if ref := obj(part); ref["type"] == "tool_reference" {
						active[str(ref["tool_name"])] = true
					}
				}
			}
		}
	}
	return active
}

func deferred(t object) (bool, error) {
	custom := obj(t["custom"])
	if t["custom"] != nil {
		if custom == nil {
			return false, unsupported("custom tool")
		}
	}
	var enabled bool
	for _, value := range []any{t["defer_loading"], custom["defer_loading"]} {
		if value == nil {
			continue
		}
		flag, ok := value.(bool)
		if !ok {
			return false, unsupported("defer_loading")
		}
		enabled = enabled || flag
	}
	delete(t, "custom")
	delete(t, "defer_loading")
	return enabled, nil
}
