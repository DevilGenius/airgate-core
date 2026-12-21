package bridge

import (
	"encoding/json/v2"
	"reflect"
	"slices"
	"strings"
)

const (
	customTool     = "custom"
	flatChatCustom = "chat_flat_custom"
	clientSearch   = "tool_search"
)

type toolRef struct{ namespace, name string }
type toolIdentity struct{ namespace, kind string }

// Keep the pair distinct until projection. A literal foo__bar and foo.bar are
// unrelated tools; declarations, choices and history must agree on identity.
type openAITools struct {
	chat  bool
	defs  map[toolRef]irTool
	tools []irTool
	found map[int][]toolRef // input index -> tools returned by the client's search
}

func readOpenAITools(m object, items []responseInputItem, req *irRequest, chat bool) (*openAITools, error) {
	s := &openAITools{chat: chat}
	if m["tools"] != nil {
		if err := s.add(m["tools"], "", -1); err != nil {
			return nil, err
		}
	}
	for i := range items {
		item := &items[i]
		if item.Type == "additional_tools" || item.Type == "tool_search_output" {
			if item.Type == "tool_search_output" && item.Execution != "server" {
				if s.found == nil {
					s.found = make(map[int][]toolRef)
				}
				s.found[i] = nil
			}
			if err := s.add(item.Tools, "", i); err != nil {
				return nil, err
			}
		}
	}
	req.Tools = s.tools
	if err := s.choice(m["tool_choice"], req); err != nil {
		return nil, err
	}
	return s, nil
}

// source is -1 for the top-level list, otherwise the history item index.
func (s *openAITools) add(raw any, ns string, source int) error {
	tools := list(raw)
	if tools == nil {
		return unsupported("tools")
	}
	for _, v := range tools {
		t := obj(v)
		kind := str(t["type"])
		if kind != "namespace" && t["namespace"] != nil && str(t["namespace"]) != ns {
			return unsupported("ambiguous tool namespace")
		}
		if kind == "namespace" {
			name := str(t["name"])
			if s.chat || ns != "" || !portableName(name) || len(list(t["tools"])) == 0 {
				return unsupported("tool namespace")
			}
			if err := s.add(t["tools"], name, source); err != nil {
				return err
			}
			continue
		}
		var tool irTool
		var err error
		switch kind {
		case "function":
			if s.chat {
				t = obj(t["function"])
			}
			if t["input_schema"] != nil {
				return unsupported("input_schema")
			}
			tool, err = parseToolDef(t, nil)
		case customTool:
			if s.chat {
				if nested := obj(t["custom"]); nested != nil {
					t = nested
				} else {
					kind = flatChatCustom
				}
			}
			tool, err = freeFormTool(t, kind)
		case clientSearch:
			if s.chat || ns != "" || t["execution"] != "client" {
				return unsupported("hosted tool search")
			}
			tool = irTool{Name: clientSearch, Kind: clientSearch, Description: str(t["description"])}
			tool.Schema, err = validateToolSchema(t["parameters"])
		default:
			return unsupported("tool definition")
		}
		if err != nil {
			return err
		}
		if !portableName(tool.Name) {
			return unsupported("tool name")
		}
		tool.Namespace = ns
		ref := toolRef{ns, tool.Name}
		if s.defs == nil {
			s.defs = make(map[toolRef]irTool)
		}
		if refs, found := s.found[source]; found {
			s.found[source] = append(refs, ref)
		}
		if prior, ok := s.defs[ref]; ok {
			if source >= 0 && reflect.DeepEqual(prior, tool) {
				continue // a repeated search can return the same definition
			}
			return unsupported("duplicate tool name")
		}
		s.defs[ref] = tool
		s.tools = append(s.tools, tool)
	}
	return nil
}

func freeFormTool(t object, kind string) (irTool, error) {
	desc := strings.TrimSpace(str(t["description"]))
	if desc != "" {
		desc += "\n\n"
	}
	desc += "Supply the entire tool input verbatim in the input string, including whitespace and line breaks."
	if raw := t["format"]; raw != nil {
		f := obj(raw)
		switch f["type"] {
		case "text":
		case "grammar":
			if grammar := obj(f["grammar"]); grammar != nil {
				f = grammar
			}
			definition := str(f["definition"])
			if strings.TrimSpace(definition) == "" {
				return irTool{}, unsupported("custom grammar")
			}
			// A function-only target can receive the grammar as guidance,
			// but cannot enforce constrained decoding.
			desc += "\nInput grammar (" + str(f["syntax"]) + "):\n" + definition
		default:
			return irTool{}, unsupported("custom format")
		}
	}
	return irTool{Name: str(t["name"]), Kind: kind, Description: desc, Schema: object{
		"type": "object", "properties": object{"input": object{"type": "string"}},
		"required": []any{"input"}, "additionalProperties": false,
	}}, nil
}

func (s *openAITools) resolve(t object) (toolRef, error) {
	kind := str(t["type"])
	name := str(t["name"])
	if nested := obj(t[kind]); nested != nil && (kind == "function" || kind == customTool) {
		if name != "" || nested["namespace"] != nil {
			return toolRef{}, unsupported("ambiguous tool choice")
		}
		name = str(nested["name"])
	}
	if kind == clientSearch {
		name = clientSearch
	}
	if ns := t["namespace"]; ns != nil && !portableName(str(ns)) {
		return toolRef{}, unsupported("tool_choice namespace")
	}
	ref := toolRef{str(t["namespace"]), name}
	def, ok := s.defs[ref]
	if !ok {
		return ref, unsupported("unavailable tool_choice")
	}
	switch kind {
	case "tool":
	case "function":
		if def.Kind != "" {
			return ref, unsupported("tool_choice kind")
		}
	case customTool:
		if def.Kind != customTool && def.Kind != flatChatCustom {
			return ref, unsupported("custom tool_choice")
		}
	case clientSearch:
		if def.Kind != clientSearch {
			return ref, unsupported("tool search choice")
		}
	default:
		return ref, unsupported("tool_choice")
	}
	return ref, nil
}

func (s *openAITools) choice(v any, req *irRequest) error {
	if v == nil {
		return nil
	}
	mode := str(v)
	if t := obj(v); t != nil {
		mode = str(t["type"])
		switch mode {
		case "allowed_tools":
			if nested := obj(t["allowed_tools"]); nested != nil {
				t = nested
			}
			mode = str(t["mode"])
			if mode != "auto" && mode != "required" || len(list(t["tools"])) == 0 {
				return unsupported("allowed_tools")
			}
			allowed := make(map[toolRef]bool)
			for _, raw := range list(t["tools"]) {
				ref, err := s.resolve(obj(raw))
				if err != nil {
					return err
				}
				allowed[ref] = true
			}
			req.Tools = slices.DeleteFunc(req.Tools, func(t irTool) bool {
				ref := toolRef{t.Namespace, t.Name}
				if allowed[ref] {
					return false
				}
				req.ToolChoice.Excluded = append(req.ToolChoice.Excluded, ref)
				return true
			})
			req.ToolChoice.Restricted = true
		case "auto", "none", "any", "required":
			if t["name"] != nil || t["function"] != nil || t["custom"] != nil {
				return unsupported("tool_choice")
			}
		default:
			ref, err := s.resolve(t)
			if err != nil {
				return err
			}
			req.ToolChoice = irToolChoice{Mode: "tool", Name: ref.name, Namespace: ref.namespace}
			return nil
		}
	}
	if mode == "any" {
		mode = "required"
	}
	if mode != "auto" && mode != "none" && (mode != "required" || len(req.Tools) == 0) {
		return unsupported("tool_choice")
	}
	req.ToolChoice.Mode = mode
	return nil
}

func portableName(name string) bool {
	return name != "" && strings.IndexFunc(name, func(c rune) bool { return !validToolNameChar(c) }) < 0
}

func wrapCustomInput(value any) (string, error) {
	text, ok := value.(string)
	if !ok {
		return "", unsupported("custom tool input")
	}
	data, err := json.Marshal(object{"input": text})
	return string(data), err
}
