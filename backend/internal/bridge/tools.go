package bridge

import (
	"crypto/sha256"
	"fmt"
	"slices"
	"strings"

	"github.com/DevilGenius/airgate-sdk/protocol"
)

// Prepared binds the wire request to its inverse projection. Only RawRequest
// crosses the plugin boundary. The projection is immutable across retries.
type Prepared struct {
	protocol.RawRequest
	Names ToolNames
}

type ToolNames struct{ original map[string]string }

func (n ToolNames) restore(wire string) string {
	if name, ok := n.original[wire]; ok {
		return name
	}
	return wire
}

// Only visit name slots, never descriptions, arguments or schema properties.
// Reserve native names first, including calls no longer in the tool catalog.
func projectNames(dst object, out protocol.ID) (ToolNames, error) {
	var names ToolNames
	if out == "messages" {
		return names, nil
	}
	var slots []object
	add := func(t object) {
		if out == "chat" {
			t = obj(t["function"])
		}
		if t["name"] != nil {
			slots = append(slots, t)
		}
	}
	for _, v := range list(dst["tools"]) {
		add(obj(v))
	}
	add(obj(dst["tool_choice"]))
	for _, v := range list(dst["input"]) {
		if t := obj(v); t["type"] == "function_call" {
			add(t)
		}
	}
	for _, v := range list(dst["messages"]) {
		for _, c := range list(obj(v)["tool_calls"]) {
			add(obj(c))
		}
	}
	reserved := make(map[string]bool)
	var long []string
	for _, slot := range slots {
		name := str(slot["name"])
		if name == "" || strings.IndexFunc(name, func(c rune) bool {
			alpha := c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z'
			digit := c >= '0' && c <= '9'
			return !alpha && !digit && c != '_' && c != '-'
		}) >= 0 {
			return names, unsupported("tool name")
		}
		if len(name) > 64 && !reserved[name] {
			long = append(long, name)
		}
		reserved[name] = true
	}
	if len(long) == 0 {
		return names, nil
	}
	slices.Sort(long)
	alias := make(map[string]string, len(long))
	names.original = make(map[string]string, len(long))
	for _, name := range long {
		for salt := 0; ; salt++ {
			digest := sha256.Sum256([]byte(fmt.Sprintf("%d:%s", salt, name)))
			short := fmt.Sprintf("%s_%x", name[:47], digest[:8])
			if !reserved[short] {
				reserved[short], alias[name], names.original[short] = true, short, name
				break
			}
		}
	}
	for _, slot := range slots {
		if short := alias[str(slot["name"])]; short != "" {
			slot["name"] = short
		}
	}
	return names, nil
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
	if t["custom"] != nil && (custom == nil || only(custom, "defer_loading") != nil) {
		return false, unsupported("custom tool")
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

func parallelTools(m, dst object, in, out protocol.ID) error {
	if in == "messages" {
		choice := obj(m["tool_choice"])
		if flag := choice["disable_parallel_tool_use"]; flag != nil {
			disable, ok := flag.(bool)
			if !ok || choice["type"] == "none" {
				return unsupported("disable_parallel_tool_use")
			}
			dst["parallel_tool_calls"] = !disable
			delete(choice, "disable_parallel_tool_use")
		}
	} else if out == "messages" && m["parallel_tool_calls"] != nil {
		parallel, ok := m["parallel_tool_calls"].(bool)
		if !ok {
			return unsupported("parallel_tool_calls")
		}
		choice := obj(dst["tool_choice"])
		if choice == nil {
			choice = object{"type": "auto"}
			dst["tool_choice"] = choice
		}
		if choice["type"] != "none" {
			choice["disable_parallel_tool_use"] = !parallel
		}
	}
	return nil
}
