package bridge

import (
	"encoding/json/v2"
	"fmt"
	"slices"
	"strings"

	"github.com/DevilGenius/airgate-sdk/protocol"
)

// ---- Google Gemini API codec ------------------------------------------------

// geminiOwnKeys are caller-owned object maps whose nested keys must keep their
// original casing during snake_case -> camelCase normalization.
var geminiOwnKeys = map[string]bool{
	"args": true, "response": true, "parameters": true, "parametersJsonSchema": true,
	"responseSchema": true, "responseJsonSchema": true, "labels": true,
}

func snakeToCamel(s string) string {
	if !strings.Contains(s, "_") {
		return s
	}
	parts := strings.Split(s, "_")
	for i := 1; i < len(parts); i++ {
		if p := parts[i]; p != "" {
			parts[i] = strings.ToUpper(p[:1]) + p[1:]
		}
	}
	return strings.Join(parts, "")
}

// camelKeysInPlace normalizes snake_case keys to camelCase in place without
// copying maps or slices when the request is already standard camelCase.
func camelKeysInPlace(v any) {
	switch t := v.(type) {
	case []any:
		for _, elem := range t {
			camelKeysInPlace(elem)
		}
	case object:
		var rename []string
		for k, val := range t {
			if strings.ContainsRune(k, '_') {
				rename = append(rename, k)
			} else if !geminiOwnKeys[k] {
				camelKeysInPlace(val)
			}
		}
		for _, k := range rename {
			val := t[k]
			delete(t, k)
			nk := snakeToCamel(k)
			if !geminiOwnKeys[nk] {
				camelKeysInPlace(val)
			}
			// Prefer explicit camelCase when both spellings exist.
			if _, exists := t[nk]; !exists {
				t[nk] = val
			}
		}
	}
}

// geminiJSONSchema normalizes Gemini's OpenAPI-flavored schema (uppercase types,
// nullable: true, propertyOrdering, example) into standard JSON Schema.
func geminiJSONSchema(v any) any {
	switch x := v.(type) {
	case object:
		out := make(object, len(x))
		for k, val := range x {
			switch k {
			case "type":
				switch t := val.(type) {
				case string:
					out[k] = strings.ToLower(t)
				case []any:
					ts := make([]any, len(t))
					for i, e := range t {
						if s, ok := e.(string); ok {
							ts[i] = strings.ToLower(s)
						} else {
							ts[i] = e
						}
					}
					out[k] = ts
				default:
					out[k] = val
				}
			case "nullable", "propertyOrdering", "example":
			case "default", "const", "enum", "examples":
				out[k] = val
			case "properties", "patternProperties", "$defs", "definitions":
				if named := obj(val); named != nil {
					schemas := make(object, len(named))
					for name, s := range named {
						schemas[name] = geminiJSONSchema(s)
					}
					out[k] = schemas
				} else {
					out[k] = val
				}
			default:
				out[k] = geminiJSONSchema(val)
			}
		}
		if x["nullable"] == true {
			if t, ok := out["type"].(string); ok && t != "null" {
				out["type"] = []any{t, "null"}
			} else if alts := list(out["anyOf"]); alts != nil && out["type"] == nil {
				out["anyOf"] = append(alts, object{"type": "null"})
			}
		}
		return out
	case []any:
		out := make([]any, len(x))
		for i, e := range x {
			out[i] = geminiJSONSchema(e)
		}
		return out
	default:
		return v
	}
}

func geminiThinkingEffort(tc object) string {
	if tc == nil {
		return ""
	}
	if level := normalizeEffort(str(tc["thinkingLevel"])); level != "" {
		return level
	}
	if raw := tc["thinkingBudget"]; raw != nil {
		return effortFromBudget(number(raw))
	}
	return ""
}

func geminiThinkingLevel(effort string) string {
	switch normalizeEffort(effort) {
	case "minimal":
		return "MINIMAL"
	case "low":
		return "LOW"
	case "medium":
		return "MEDIUM"
	case "high", "xhigh", "max", "ultra":
		return "HIGH"
	default:
		return ""
	}
}

func parseGeminiSystem(v any) string {
	if s, ok := v.(string); ok {
		return s
	}
	var parts []any
	if c := obj(v); c != nil {
		parts = list(c["parts"])
	} else {
		parts = list(v)
	}
	var b strings.Builder
	for _, raw := range parts {
		p := obj(raw)
		if p["thought"] == true {
			continue
		}
		if t := str(p["text"]); t != "" {
			if b.Len() > 0 {
				b.WriteString("\n\n")
			}
			b.WriteString(t)
		}
	}
	return b.String()
}

func parseGeminiFunctionResponseText(raw any) (string, bool) {
	if raw == nil {
		return "", false
	}
	if m := obj(raw); m != nil {
		if len(m) == 1 {
			if e, ok := m["error"]; ok {
				if s, ok := e.(string); ok {
					return s, true
				}
				b, _ := json.Marshal(e, json.Deterministic(true))
				return string(b), true
			}
			if o, ok := m["output"]; ok {
				if s, ok := o.(string); ok {
					return s, false
				}
				b, _ := json.Marshal(o, json.Deterministic(true))
				return string(b), false
			}
		}
	}
	if s, ok := raw.(string); ok {
		return s, false
	}
	b, _ := json.Marshal(raw, json.Deterministic(true))
	return string(b), false
}

func parseGeminiRequest(m object) (*irRequest, error) {
	if m == nil {
		return nil, unsupported("expected JSON object")
	}
	camelKeysInPlace(m)
	req := &irRequest{
		Model:  str(m["model"]),
		Stream: m["stream"],
		System: parseGeminiSystem(m["systemInstruction"]),
	}

	// GenerationConfig
	if gc := obj(m["generationConfig"]); gc != nil {
		if count := gc["candidateCount"]; count != nil && count != protocol.JSONNumber("1") {
			return nil, unsupported("candidateCount")
		}
		req.MaxTokens = gc["maxOutputTokens"]
		req.Temperature = gc["temperature"]
		req.TopP = gc["topP"]
		req.Stop = parseStopField(gc["stopSequences"])
		if tc := obj(gc["thinkingConfig"]); tc != nil {
			req.Effort = geminiThinkingEffort(tc)
			req.WantReasoning = (req.Effort != "" && req.Effort != "none") || tc["includeThoughts"] == true
		}
	}

	// Contents -> Messages (with Gemini call ID / name matching)
	rawContents := list(m["contents"])
	if len(rawContents) == 0 {
		return nil, unsupported("empty history")
	}
	req.Messages = make([]irMessage, 0, len(rawContents))
	names := map[string]string{}
	openCalls := map[string][]string{}
	nextID := 0
	for _, rawTurn := range rawContents {
		turn := obj(rawTurn)
		role := "user"
		if r := str(turn["role"]); r == "model" || r == "assistant" {
			role = "assistant"
		}
		msg := irMessage{Role: role}
		responseTurn := false
		switchRole := func(target string) {
			if msg.Role != target {
				if len(msg.Parts) > 0 {
					req.Messages = append(req.Messages, msg)
				}
				msg = irMessage{Role: target}
			}
		}
		for _, rawPart := range list(turn["parts"]) {
			p := obj(rawPart)
			if p["functionResponse"] != nil {
				responseTurn = true
				switchRole("user")
			} else if responseTurn && p["functionCall"] == nil {
				switchRole("user")
			} else {
				switchRole(role)
			}
			switch {
			case p["functionCall"] != nil:
				fc := obj(p["functionCall"])
				name := str(fc["name"])
				if name == "" {
					return nil, unsupported("tool identity")
				}
				id := str(fc["id"])
				if id == "" {
					nextID++
					id = fmt.Sprintf("call_%d", nextID)
				}
				names[name] = id
				openCalls[name] = append(openCalls[name], id)
				args := "{}"
				if fc["args"] != nil {
					b, _ := json.Marshal(fc["args"], json.Deterministic(true))
					args = string(b)
				}
				msg.Parts = append(msg.Parts, irPart{Kind: kindToolCall, ID: id, Name: name, Arguments: args})
			case p["functionResponse"] != nil:
				fr := obj(p["functionResponse"])
				name := str(fr["name"])
				id := str(fr["id"])
				if id == "" {
					id = names[name]
					if q := openCalls[name]; len(q) > 0 {
						id = q[0]
					}
				}
				if id == "" {
					nextID++
					id = fmt.Sprintf("call_%d", nextID)
				}
				openCalls[name] = slices.DeleteFunc(openCalls[name], func(c string) bool { return c == id })
				text, isErr := parseGeminiFunctionResponseText(fr["response"])
				var imgs []irPart
				var files []irPart
				for _, rp := range list(fr["parts"]) {
					sub := obj(rp)
					switch {
					case sub["inlineData"] != nil:
						in := obj(sub["inlineData"])
						mime, data := str(in["mimeType"]), str(in["data"])
						if strings.HasPrefix(mime, "image/") {
							imgs = append(imgs, irPart{Kind: kindImage, MediaType: mime, Data: data})
						} else {
							files = append(files, irPart{Kind: kindFile, MediaType: mime, Data: data})
						}
					case sub["fileData"] != nil:
						fd := obj(sub["fileData"])
						mime, uri := str(fd["mimeType"]), str(fd["fileUri"])
						if strings.HasPrefix(mime, "image/") {
							imgs = append(imgs, irPart{Kind: kindImage, MediaType: mime, URL: uri})
						} else {
							files = append(files, irPart{Kind: kindFile, MediaType: mime, URL: uri})
						}
					case sub["thought"] != true && str(sub["text"]) != "":
						if strings.TrimSpace(text) != "" {
							text += "\n\n"
						}
						text += str(sub["text"])
					}
				}
				msg.Parts = append(msg.Parts, irPart{Kind: kindToolResult, CallID: id, Name: name, Text: text, IsError: isErr, Images: imgs})
				msg.Parts = append(msg.Parts, files...)
			case p["inlineData"] != nil:
				in := obj(p["inlineData"])
				mime, data := str(in["mimeType"]), str(in["data"])
				if strings.HasPrefix(mime, "image/") {
					if err := validateImageBase64(mime, data); err != nil {
						return nil, err
					}
					msg.Parts = append(msg.Parts, irPart{Kind: kindImage, MediaType: mime, Data: data})
				} else {
					msg.Parts = append(msg.Parts, irPart{Kind: kindFile, MediaType: mime, Data: data})
				}
			case p["fileData"] != nil:
				fd := obj(p["fileData"])
				mime, uri := str(fd["mimeType"]), str(fd["fileUri"])
				if strings.HasPrefix(mime, "image/") {
					if err := validateImageURL(uri); err != nil {
						return nil, err
					}
					msg.Parts = append(msg.Parts, irPart{Kind: kindImage, MediaType: mime, URL: uri})
				} else {
					msg.Parts = append(msg.Parts, irPart{Kind: kindFile, MediaType: mime, URL: uri})
				}
			case p["thought"] == true:
				// Never replay unsigned Gemini thoughts across protocols.
			case p["text"] != nil:
				msg.Parts = append(msg.Parts, irPart{Kind: kindText, Text: str(p["text"])})
			}
		}
		if len(msg.Parts) > 0 {
			req.Messages = append(req.Messages, msg)
		}
	}

	// ToolConfig allowedFunctionNames filter.
	var allowed map[string]bool
	var fcMode string
	var allowedNames []string
	if tc := obj(m["toolConfig"]); tc != nil {
		if fc := obj(tc["functionCallingConfig"]); fc != nil {
			fcMode = strings.ToUpper(str(fc["mode"]))
			for _, v := range list(fc["allowedFunctionNames"]) {
				if name := str(v); name != "" {
					allowedNames = append(allowedNames, name)
				}
			}
			if (fcMode == "ANY" || fcMode == "VALIDATED") && len(allowedNames) > 0 {
				allowed = make(map[string]bool, len(allowedNames))
				for _, name := range allowedNames {
					allowed[name] = true
				}
			}
		}
	}

	// Function declarations
	declared := make(map[string]bool)
	for _, rawTool := range list(m["tools"]) {
		t := obj(rawTool)
		for _, rawDecl := range list(t["functionDeclarations"]) {
			f := obj(rawDecl)
			name := str(f["name"])
			if name == "" || (allowed != nil && !allowed[name]) {
				continue
			}
			if declared[name] {
				return nil, unsupported("duplicate tool name")
			}
			declared[name] = true
			var schema object
			if f["parametersJsonSchema"] != nil {
				schema = obj(f["parametersJsonSchema"])
			} else if f["parameters"] != nil {
				schema = obj(geminiJSONSchema(f["parameters"]))
			}
			if schema != nil {
				if _, err := validateToolSchema(schema); err != nil {
					return nil, err
				}
			}
			req.Tools = append(req.Tools, irTool{
				Name:        name,
				Description: str(f["description"]),
				Schema:      schema,
			})
		}
	}
	switch fcMode {
	case "NONE":
		req.ToolChoice = irToolChoice{Mode: "none"}
	case "ANY":
		if len(allowedNames) == 1 && len(req.Tools) == 1 && req.Tools[0].Name == allowedNames[0] {
			req.ToolChoice = irToolChoice{Mode: "tool", Name: allowedNames[0]}
		} else {
			req.ToolChoice = irToolChoice{Mode: "required"}
		}
	case "AUTO", "VALIDATED":
		req.ToolChoice = irToolChoice{Mode: "auto"}
	}
	return req, nil
}

func buildGeminiRequest(r *irRequest) (object, error) {
	dst := object{}
	if r.System != "" {
		dst["systemInstruction"] = object{"parts": []any{object{"text": r.System}}}
	}

	// Contents
	callNames := map[string]string{}
	contents := make([]any, 0, len(r.Messages))
	// Track the merged turn's kind instead of rescanning its growing parts.
	var lastToolTurn bool
	pushTurn := func(role string, parts []any, toolTurn bool) {
		if len(parts) == 0 {
			return
		}
		if n := len(contents); n > 0 {
			last := obj(contents[n-1])
			if last["role"] == role && (role != "user" || lastToolTurn == toolTurn) {
				last["parts"] = append(list(last["parts"]), parts...)
				return
			}
		}
		lastToolTurn = toolTurn
		contents = append(contents, object{"role": role, "parts": parts})
	}
	for _, m := range r.Messages {
		role := "user"
		if m.Role == "assistant" {
			role = "model"
		}
		var toolParts []any
		var plainParts []any
		for _, p := range m.Parts {
			switch p.Kind {
			case kindText:
				plainParts = append(plainParts, object{"text": p.Text})
			case kindImage:
				if p.Data != "" {
					mime := p.MediaType
					if mime == "" {
						mime = "image/png"
					}
					plainParts = append(plainParts, object{"inlineData": object{"mimeType": mime, "data": p.Data}})
				} else if p.URL != "" {
					mime := p.MediaType
					if mime == "" {
						mime = "image/png"
					}
					plainParts = append(plainParts, object{"fileData": object{"mimeType": mime, "fileUri": p.URL}})
				}
			case kindFile:
				if p.Data != "" && p.MediaType != "" {
					plainParts = append(plainParts, object{"inlineData": object{"mimeType": p.MediaType, "data": p.Data}})
				} else if p.URL != "" && p.MediaType != "" {
					plainParts = append(plainParts, object{"fileData": object{"mimeType": p.MediaType, "fileUri": p.URL}})
				} else {
					plainParts = append(plainParts, object{"text": attachmentText(p)})
				}
			case kindToolCall:
				if p.ID == "" || p.Name == "" {
					return nil, unsupported("tool identity")
				}
				callNames[p.ID] = p.Name
				plainParts = append(plainParts, object{
					"functionCall": object{
						"id":   p.ID,
						"name": p.Name,
						"args": parseJSONObjectArgs(p.Arguments),
					},
				})
			case kindToolResult:
				if p.CallID == "" {
					return nil, unsupported("tool result")
				}
				name := callNames[p.CallID]
				if name == "" {
					name = p.Name
				}
				if name == "" {
					name = "tool"
				}
				key := "output"
				if p.IsError {
					key = "error"
				}
				fr := object{
					"id":       p.CallID,
					"name":     name,
					"response": object{key: p.Text},
				}
				toolParts = append(toolParts, object{"functionResponse": fr})
				for _, im := range p.Images {
					if im.Data != "" {
						mime := im.MediaType
						if mime == "" {
							mime = "image/png"
						}
						toolParts = append(toolParts, object{"inlineData": object{"mimeType": mime, "data": im.Data}})
					} else if im.URL != "" {
						mime := im.MediaType
						if mime == "" {
							mime = "image/png"
						}
						toolParts = append(toolParts, object{"fileData": object{"mimeType": mime, "fileUri": im.URL}})
					}
				}
			case kindThinking:
				// Never replay unsigned thinking to Gemini.
			}
		}
		// Keep functionResponse turns separate from user text turns.
		pushTurn(role, toolParts, true)
		pushTurn(role, plainParts, false)
	}
	dst["contents"] = contents

	// Tools & ToolConfig
	if len(r.Tools) > 0 && r.ToolChoice.Mode != "none" {
		decls := make([]any, 0, len(r.Tools))
		for _, t := range r.Tools {
			d := object{"name": t.Name}
			if t.Description != "" {
				d["description"] = t.Description
			}
			if t.Schema != nil {
				d["parametersJsonSchema"] = t.Schema
			} else {
				d["parametersJsonSchema"] = object{"type": "object", "properties": object{}}
			}
			decls = append(decls, d)
		}
		dst["tools"] = []any{object{"functionDeclarations": decls}}
		fc := object{"mode": "AUTO"}
		switch r.ToolChoice.Mode {
		case "required":
			fc["mode"] = "ANY"
		case "tool":
			fc["mode"] = "ANY"
			fc["allowedFunctionNames"] = []any{r.ToolChoice.Name}
		}
		dst["toolConfig"] = object{"functionCallingConfig": fc}
	} else if r.ToolChoice.Mode == "none" {
		dst["toolConfig"] = object{"functionCallingConfig": object{"mode": "NONE"}}
	}

	// GenerationConfig
	gen := object{}
	if r.MaxTokens != nil {
		gen["maxOutputTokens"] = r.MaxTokens
	}
	if r.Temperature != nil {
		gen["temperature"] = r.Temperature
	}
	if r.TopP != nil {
		gen["topP"] = r.TopP
	}
	if len(r.Stop) > 0 {
		gen["stopSequences"] = r.Stop
	}
	if r.Effort == "none" {
		gen["thinkingConfig"] = object{"thinkingBudget": 0}
	} else if r.Effort != "" {
		tc := object{"includeThoughts": true}
		if level := geminiThinkingLevel(r.Effort); level != "" {
			tc["thinkingLevel"] = level
		}
		gen["thinkingConfig"] = tc
	} else if r.WantReasoning {
		gen["thinkingConfig"] = object{"includeThoughts": true}
	}
	if len(gen) > 0 {
		dst["generationConfig"] = gen
	}
	return dst, nil
}

// ---- Gemini response decode / encode ----------------------------------------

func unwrapGeminiEnvelope(m object) object {
	if resp := obj(m["response"]); resp != nil && (resp["candidates"] != nil || resp["usageMetadata"] != nil) {
		return resp
	}
	return m
}

func stopFromGemini(reason string) (string, error) {
	switch reason {
	case "", "STOP":
		return "stop", nil
	case "MAX_TOKENS":
		return "length", nil
	case "SAFETY", "RECITATION", "BLOCKLIST", "PROHIBITED_CONTENT", "SPII":
		return "", unsupported("refusal")
	default:
		return "stop", nil
	}
}

func stopToGemini(reason string) string {
	if reason == "length" {
		return "MAX_TOKENS"
	}
	return "STOP"
}

func (r *Response) readGeminiMetadata(m object) {
	if r.id == "" {
		r.id = str(m["responseId"])
	}
	if u := obj(m["usageMetadata"]); u != nil {
		if u["promptTokenCount"] != nil {
			r.input = number(u["promptTokenCount"])
		}
		if u["cachedContentTokenCount"] != nil {
			r.cached = number(u["cachedContentTokenCount"])
		}
		if u["candidatesTokenCount"] != nil || u["thoughtsTokenCount"] != nil {
			r.reasoningTokens = number(u["thoughtsTokenCount"])
			r.output = number(u["candidatesTokenCount"]) + r.reasoningTokens
		}
	}
}

// The IR has one output lane. A later SSE frame can introduce a second
// candidate even when each frame contains only one entry.
func geminiCandidate(m object) (object, error) {
	cands := list(m["candidates"])
	if len(cands) == 0 {
		return nil, nil // metadata-only stream frame
	}
	if len(cands) != 1 {
		return nil, unsupported("multiple candidates")
	}
	cand := obj(cands[0])
	if cand == nil {
		return nil, unsupported("candidate")
	}
	if index := cand["index"]; index != nil && index != protocol.JSONNumber("0") {
		return nil, unsupported("candidate index")
	}
	return cand, nil
}

func readGeminiDoc(r *Response, raw object) error {
	m := unwrapGeminiEnvelope(raw)
	if m["error"] != nil {
		return unsupported("response failed")
	}
	cand, err := geminiCandidate(m)
	if err != nil {
		return err
	}
	if cand == nil {
		return unsupported("response output")
	}
	r.readGeminiMetadata(m)
	if fr := str(cand["finishReason"]); fr != "" {
		reason, err := stopFromGemini(fr)
		if err != nil {
			return err
		}
		r.reason = reason
	}
	content := obj(cand["content"])
	for _, v := range list(content["parts"]) {
		p := obj(v)
		switch {
		case p["functionCall"] != nil:
			fc := obj(p["functionCall"])
			id := str(fc["id"])
			if id == "" {
				r.geminiCallSeq++
				id = fmt.Sprintf("call_%d", r.geminiCallSeq)
			}
			args := "{}"
			if fc["args"] != nil {
				b, _ := json.Marshal(fc["args"], json.Deterministic(true))
				args = string(b)
			}
			r.calls = append(r.calls, call{ID: id, Name: str(fc["name"]), Arguments: args})
		case p["thought"] == true:
			// Forward visible thought text; never expose thoughtSignature across protocols.
			if t := str(p["text"]); t != "" {
				r.appendReasoning(t)
			}
		case p["text"] != nil:
			r.text.WriteString(str(p["text"]))
		}
	}
	return nil
}

func consumeGeminiEvent(r *Response, raw object) (bool, error) {
	m := unwrapGeminiEnvelope(raw)
	if m["error"] != nil {
		return false, unsupported("upstream error")
	}
	cand, err := geminiCandidate(m)
	if err != nil {
		return false, err
	}
	r.readGeminiMetadata(m)
	terminal := false
	if cand != nil {
		content := obj(cand["content"])
		for _, v := range list(content["parts"]) {
			p := obj(v)
			switch {
			case p["functionCall"] != nil:
				fc := obj(p["functionCall"])
				id := str(fc["id"])
				if id == "" {
					r.geminiCallSeq++
					id = fmt.Sprintf("call_%d", r.geminiCallSeq)
				}
				args := "{}"
				if fc["args"] != nil {
					b, _ := json.Marshal(fc["args"], json.Deterministic(true))
					args = string(b)
				}
				if err := r.appendTool(int64(len(r.calls)), id, str(fc["name"]), args); err != nil {
					return false, err
				}
			case p["thought"] == true:
				if t := str(p["text"]); t != "" {
					r.appendReasoning(t)
				}
			case p["text"] != nil:
				r.text.WriteString(str(p["text"]))
			}
		}
		if fr := str(cand["finishReason"]); fr != "" {
			reason, err := stopFromGemini(fr)
			if err != nil {
				return false, err
			}
			r.reason = reason
			terminal = true
		}
	}
	return terminal, nil
}

func (r *Response) geminiUsage() object {
	candTokens := max(r.output-r.reasoningTokens, 0)
	u := object{
		"promptTokenCount":     r.input,
		"candidatesTokenCount": candTokens,
		"totalTokenCount":      r.input + r.output,
	}
	if r.cached > 0 {
		u["cachedContentTokenCount"] = r.cached
	}
	if r.reasoningTokens > 0 {
		u["thoughtsTokenCount"] = r.reasoningTokens
	}
	return u
}

func (r *Response) geminiChunk(parts []any, finishReason string, usage object) object {
	if parts == nil {
		parts = []any{}
	}
	cand := object{
		"content": object{"role": "model", "parts": parts},
		"index":   0,
	}
	if finishReason != "" {
		cand["finishReason"] = finishReason
	}
	chunk := object{
		"candidates":   []any{cand},
		"modelVersion": r.Model,
		"responseId":   r.id,
	}
	if usage != nil {
		chunk["usageMetadata"] = usage
	}
	return chunk
}

func buildGeminiDoc(r *Response, text, reasoning, reason string, tools []any) object {
	parts := []any{}
	if reasoning != "" {
		parts = append(parts, object{"text": reasoning, "thought": true})
	}
	if text != "" || (len(tools) == 0 && reasoning == "") {
		parts = append(parts, object{"text": text})
	}
	parts = append(parts, tools...)
	return r.geminiChunk(parts, stopToGemini(reason), r.geminiUsage())
}

func (r *Response) finishGeminiStream(emit emitEvent, m object) {
	cands := list(m["candidates"])
	var toolParts []any
	finishReason := "STOP"
	if len(cands) > 0 {
		cand := obj(cands[0])
		if fr := str(cand["finishReason"]); fr != "" {
			finishReason = fr
		}
		for _, v := range list(obj(cand["content"])["parts"]) {
			p := obj(v)
			if p["functionCall"] != nil {
				toolParts = append(toolParts, p)
			}
		}
	}
	if len(toolParts) > 0 {
		emit("", r.geminiChunk(toolParts, "", nil))
	}
	emit("", r.geminiChunk(nil, finishReason, r.geminiUsage()))
}

func geminiErrorStatus(code int) string {
	switch code {
	case 400:
		return "INVALID_ARGUMENT"
	case 401:
		return "UNAUTHENTICATED"
	case 403:
		return "PERMISSION_DENIED"
	case 404:
		return "NOT_FOUND"
	case 413:
		return "INVALID_ARGUMENT"
	case 429:
		return "RESOURCE_EXHAUSTED"
	case 503, 529:
		return "UNAVAILABLE"
	default:
		if code >= 400 && code < 500 {
			return "INVALID_ARGUMENT"
		}
		return "INTERNAL"
	}
}
