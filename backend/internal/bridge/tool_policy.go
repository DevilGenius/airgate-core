package bridge

import (
	"bytes"
	"encoding/json/jsontext"
	"encoding/json/v2"
	"errors"
	"regexp"
	"strings"
)

var ErrToolDenied = errors.New("tool is not enabled for this request")
var toolName = regexp.MustCompile(`^[a-z][a-z0-9_]{0,63}$`)
var versionedTool = regexp.MustCompile(`^(web_search|web_search_preview|web_fetch|code_execution|computer)_[0-9]{4}[-_]?[0-9]{2}[-_]?[0-9]{2}$`)

func canonicalTool(name string) string {
	name = strings.ToLower(strings.TrimSpace(name))
	if m := versionedTool.FindStringSubmatch(name); m != nil {
		name = m[1]
	}
	switch name {
	case "web_search_preview":
		return "web_search"
	case "computer_use_preview":
		return "computer"
	case "mcp_toolset":
		return "mcp"
	case "tool":
		return "function"
	case "auto", "none", "any", "required", "allowed_tools":
		return ""
	}
	return name
}

func ValidToolName(name string) bool {
	return toolName.MatchString(name) && canonicalTool(name) == name
}

// ApplyToolPolicy only traverses protocol-defined declarations, never schemas,
// arguments, prompts or historical calls. Keep original bytes on a no-op.
func ApplyToolPolicy(body []byte, fields map[string]jsontext.Value, action func(string) string) ([]byte, error) {
	f := toolFilter{action: action, named: map[string]string{}}
	changed, emptied := false, false
	for _, key := range []string{"tools", "input", "messages", "tool_choice"} {
		raw := fields[key]
		if raw == nil || (key == "input" || key == "messages") && raw.Kind() == '"' {
			continue
		}
		v, err := f.filter(raw, key == "tools" || key == "tool_choice", key == "tool_choice", 0)
		if err != nil {
			return nil, err
		}
		if bytes.Equal(raw, v) {
			continue
		}
		changed = true
		if v == nil {
			if key == "tool_choice" && !emptied && raw.Kind() == '{' {
				var choice struct {
					Type string `json:"type"`
				}
				if json.Unmarshal(raw, &choice) == nil && choice.Type == "allowed_tools" {
					// Stripping an exhausted allow-list must not enable other tools.
					return nil, ErrToolDenied
				}
			}
			if key == "tools" {
				emptied = true
			}
			delete(fields, key)
		} else {
			fields[key] = v
		}
	}
	for _, field := range []struct{ key, tool string }{
		{"web_search_options", "web_search"}, {"functions", "function"}, {"function_call", "function"}, {"mcp_servers", "mcp"},
	} {
		v := fields[field.key]
		if len(v) == 0 || v.Kind() == 'n' {
			continue
		}
		switch action(field.tool) {
		case "deny":
			return nil, ErrToolDenied
		case "strip":
			delete(fields, field.key)
			changed = true
		}
	}
	if !changed {
		return body, nil
	}
	if emptied {
		delete(fields, "tool_choice")
		delete(fields, "parallel_tool_calls")
		delete(fields, "toolConfig")
		delete(fields, "tool_config")
	}
	return json.Marshal(fields, json.Deterministic(true))
}

func geminiToolCanonical(key string) string {
	switch snakeToCamel(key) {
	case "googleSearch", "googleSearchRetrieval":
		return "web_search"
	case "codeExecution":
		return "code_interpreter"
	case "urlContext":
		return "web_fetch"
	case "fileSearch":
		return "file_search"
	case "computerUse":
		return "computer"
	case "functionDeclarations":
		return "function"
	default:
		return ""
	}
}

type toolFilter struct {
	action func(string) string
	named  map[string]string // Messages selects a declaration by name, not type.
}

// nil drops a declaration or an emptied tool collection. Namespace and
// allowed_tools lists are themselves declarations, not arbitrary JSON trees.
func (f *toolFilter) filter(raw jsontext.Value, declaration, choice bool, depth int) (jsontext.Value, error) {
	if depth > 32 {
		return nil, unsupported("nested tools")
	}
	// Only a member named "tools" can declare history tools. An escaped
	// name still needs the decoder, but mentions of tools in prose do not.
	if !declaration && !bytes.Contains(raw, []byte(`"tools"`)) && !bytes.Contains(raw, []byte(`\u`)) {
		return raw, nil
	}
	switch raw.Kind() {
	case '"':
		if choice {
			if name := canonicalTool(fieldString(raw)); name != "" {
				switch f.action(name) {
				case "deny":
					return nil, ErrToolDenied
				case "strip":
					return nil, nil
				}
			}
		}
	case '[':
		var items []jsontext.Value
		if err := unmarshalView(raw, &items); err != nil {
			return nil, err
		}
		kept := items[:0]
		changed := false
		for _, item := range items {
			v, err := f.filter(item, declaration, choice, depth+1)
			if err != nil {
				return nil, err
			}
			changed = changed || !bytes.Equal(v, item)
			if v != nil {
				kept = append(kept, v)
			}
		}
		if changed {
			if declaration && len(kept) == 0 {
				return nil, nil
			}
			return json.Marshal(kept)
		}
	case '{':
		var object map[string]jsontext.Value
		if err := unmarshalView(raw, &object); err != nil {
			return nil, err
		}
		kind, name := fieldString(object["type"]), fieldString(object["name"])
		strip := false
		changed := false
		keys := []string{"tools"}
		if declaration {
			tool := canonicalTool(kind)
			if kind == "" && name != "" {
				tool = "function"
			}
			if name != "" {
				if !choice {
					f.named[name] = tool
				} else if kind == "tool" && f.named[name] != "" {
					tool = f.named[name]
				}
			}
			if tool != "" {
				switch f.action(tool) {
				case "deny":
					return nil, ErrToolDenied
				case "strip":
					strip = true
				}
			} else if kind == "" && name == "" {
				// Gemini tool objects declare tools by key name (googleSearch,
				// codeExecution, urlContext, fileSearch, computerUse, functionDeclarations).
				// Check deny across all keys before mutating so deny always wins.
				var stripKeys []string
				for k := range object {
					if gtool := geminiToolCanonical(k); gtool != "" {
						switch f.action(gtool) {
						case "deny":
							return nil, ErrToolDenied
						case "strip":
							stripKeys = append(stripKeys, k)
						}
					}
				}
				for _, k := range stripKeys {
					delete(object, k)
					changed = true
				}
				if changed && len(object) == 0 {
					return nil, nil
				}
			}
			if kind == "allowed_tools" {
				keys = append(keys, "allowed_tools")
			}
			if strip && len(object["tools"]) == 0 {
				return nil, nil
			}
		} else {
			keys = []string{"content"}
			switch kind {
			case "additional_tools", "tool_search_output":
				keys = append(keys, "tools")
			case "function_call_output", "custom_tool_call_output":
				keys = append(keys, "output")
			}
		}
		for _, key := range keys {
			child := object[key]
			if child == nil {
				continue
			}
			v, err := f.filter(child, key == "tools" || key == "allowed_tools", choice, depth+1)
			if err != nil {
				return nil, err
			}
			if v == nil {
				if declaration || kind == "additional_tools" {
					strip = true
				}
				v = jsontext.Value(`[]`) // retain tool_search_call/output pairing
			}
			changed = changed || !bytes.Equal(v, child)
			object[key] = v
		}
		if strip {
			return nil, nil
		}
		if changed {
			return json.Marshal(object, json.Deterministic(true))
		}
	}
	return raw, nil
}
