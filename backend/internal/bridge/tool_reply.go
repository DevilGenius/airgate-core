package bridge

import (
	"encoding/json/v2"

	"github.com/DevilGenius/airgate-sdk/protocol"
)

// Decode only a completed argument snapshot. The JSON decoder handles escaped
// newlines and split Unicode escapes; never hand a partial patch to the client.
func unwrapCustomInput(arguments string) (string, error) {
	var value any
	if json.Unmarshal([]byte(arguments), &value, protocol.PreserveNumbers()) != nil {
		return "", unsupported("incomplete custom tool input")
	}
	if text, ok := value.(string); ok {
		return text, nil
	}
	// Some relays rename the single argument to code or patch. There is no
	// safe way to guess between multiple fields, or coerce non-string inputs.
	if fields := obj(value); len(fields) == 1 {
		for _, v := range fields {
			if text, ok := v.(string); ok {
				return text, nil
			}
		}
	}
	return "", unsupported("custom tool input")
}

func (r *Response) clientCall(c call) (object, error) {
	if r.Names.allowed != nil && !r.Names.allowed[c.Name] {
		return nil, unsupported("unavailable tool call")
	}
	identity, special := r.Names.special[c.Name]
	c.Name = r.Names.restore(c.Name)
	if !special {
		return c.wire(r.To)
	}
	if c.ID == "" || r.reason == "length" {
		return nil, unsupported("incomplete tool call")
	}
	if identity.kind == clientSearch {
		args, err := decode([]byte(c.Arguments))
		if err != nil || r.To != "responses" {
			return nil, unsupported("tool search arguments")
		}
		return object{"type": "tool_search_call", "execution": "client", "call_id": c.ID, "arguments": args}, nil
	}
	var wire object
	if identity.kind == customTool || identity.kind == flatChatCustom {
		input, err := unwrapCustomInput(c.Arguments)
		if err != nil {
			return nil, err
		}
		switch r.To {
		case "chat":
			if identity.kind == flatChatCustom {
				// Cursor declares a flat tool and replays the raw text in arguments.
				c.Arguments = input
				return c.wire("chat")
			}
			return object{"type": "custom", "id": c.ID, "custom": object{"name": c.Name, "input": input}}, nil
		case "responses":
			wire = object{"type": "custom_tool_call", "name": c.Name, "call_id": c.ID, "input": input}
		default:
			return nil, unsupported("custom tool protocol")
		}
	} else {
		if !c.validJSONArgs() {
			return nil, unsupported("namespaced arguments")
		}
		var err error
		wire, err = c.wire(r.To)
		if err != nil {
			return nil, err
		}
		wire["encrypted_function_args"] = []any{}
	}
	if identity.namespace != "" {
		wire["namespace"] = identity.namespace
	}
	return wire, nil
}
