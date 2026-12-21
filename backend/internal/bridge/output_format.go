package bridge

import (
	"cmp"
	"encoding/json/jsontext"
	"encoding/json/v2"

	"github.com/DevilGenius/airgate-sdk/protocol"
)

// A nil format means ordinary text. JSON mode is distinct from a schema:
// fabricating an empty closed schema would force the answer to be {}.
type irOutputFormat struct {
	Name        string
	Description string
	Schema      object
	Strict      *bool
}

func parseOutputFormat(id protocol.ID, m object) (*irOutputFormat, error) {
	var raw any
	switch id {
	case "chat":
		raw = m["response_format"]
	case "responses":
		raw = obj(m["text"])["format"]
	case "messages":
		raw = firstNonNil(obj(m["output_config"])["format"], m["output_format"])
	case "gemini":
		// parseGeminiRequest already normalized the envelope but not schema keys.
		gc := obj(m["generationConfig"])
		mime := str(gc["responseMimeType"])
		schema := gc["responseJsonSchema"]
		if legacy := gc["responseSchema"]; legacy != nil {
			if schema != nil {
				return nil, unsupported("conflicting response schemas")
			}
			schema = geminiJSONSchema(legacy)
		}
		if schema == nil && (mime == "" || mime == "text/plain") {
			return nil, nil
		}
		if mime != "" && mime != "application/json" {
			return nil, unsupported("responseMimeType")
		}
		if schema == nil {
			return &irOutputFormat{}, nil
		}
		raw = object{"type": "json_schema", "schema": schema}
	}
	if raw == nil {
		return nil, nil
	}
	f := obj(raw)
	switch f["type"] {
	case "text":
		return nil, nil
	case "json_object":
		return &irOutputFormat{}, nil
	case "json_schema":
		if id == "chat" {
			f = obj(f["json_schema"])
		}
	default:
		return nil, unsupported("output format")
	}
	out := &irOutputFormat{Name: str(f["name"]), Description: str(f["description"]), Schema: obj(f["schema"])}
	if out.Schema == nil {
		return nil, unsupported("output schema")
	}
	if f["strict"] != nil {
		strict, ok := f["strict"].(bool)
		if !ok {
			return nil, unsupported("output strict")
		}
		out.Strict = &strict
	} else if id == "messages" || id == "gemini" {
		strict := true
		out.Strict = &strict
	}
	return out, nil
}

func (f *irOutputFormat) apply(id protocol.ID, dst object) error {
	if f == nil {
		return nil
	}
	switch id {
	case "chat", "responses":
		format := object{"type": "json_object"}
		if f.Schema != nil {
			format["type"] = "json_schema"
			fields := format
			if id == "chat" {
				fields = object{}
				format["json_schema"] = fields
			}
			fields["name"], fields["schema"] = cmp.Or(f.Name, "response"), f.Schema
			if f.Description != "" {
				fields["description"] = f.Description
			}
			if f.Strict != nil {
				fields["strict"] = *f.Strict
			}
		}
		if id == "chat" {
			dst["response_format"] = format
		} else {
			dst["text"] = object{"format": format}
		}
	case "messages":
		if f.Schema == nil {
			return unsupported("unconstrained JSON mode")
		}
		cfg := obj(dst["output_config"])
		if cfg == nil {
			cfg = object{}
			dst["output_config"] = cfg
		}
		cfg["format"] = object{"type": "json_schema", "schema": f.Schema}
	case "gemini":
		gc := obj(dst["generationConfig"])
		if gc == nil {
			gc = object{}
			dst["generationConfig"] = gc
		}
		gc["responseMimeType"] = "application/json"
		if f.Schema != nil {
			gc["responseJsonSchema"] = f.Schema
		}
	}
	return nil
}

// Inspect the envelope only. Do not decode arbitrary user schema trees for routing.
func needsStructuredOutput(fields map[string]jsontext.Value) bool {
	type format struct {
		Type string `json:"type"`
	}
	for _, key := range []string{"response_format", "output_format", "text", "output_config"} {
		raw := fields[key]
		if raw.Kind() != '{' {
			continue
		}
		var f format
		if key == "text" || key == "output_config" {
			var nested struct {
				Format format `json:"format"`
			}
			if json.Unmarshal(raw, &nested) != nil {
				continue
			}
			f = nested.Format
		} else if json.Unmarshal(raw, &f) != nil {
			continue
		}
		if f.Type == "json_schema" || f.Type == "json_object" {
			return true
		}
	}
	return false
}
