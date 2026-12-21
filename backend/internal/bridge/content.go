package bridge

import (
	"bytes"
	"encoding/json/jsontext"
	"encoding/json/v2"
	"strings"
)

// Inspect content and tool collections, never schemas, arbitrary arguments or
// the text of a prompt. The original media payload stays on the wire.
type toolDeclaration struct {
	Type   string            `json:"type"`
	Strict bool              `json:"strict"`
	Tools  []toolDeclaration `json:"tools"`
}

func inspectTools(tools []toolDeclaration, add func(string)) {
	for _, t := range tools {
		switch kind := canonicalTool(t.Type); kind {
		case "function", "custom", "tool_search":
			add("tools")
			if t.Strict {
				add("strict_tools")
			}
		case "image_generation", "file_search", "code_interpreter", "web_fetch", "mcp":
			add(kind)
		case "web_search":
			add("search")
		}
		inspectTools(t.Tools, add)
	}
}

func inspectContent(raw jsontext.Value, add func(string)) error {
	if len(raw) == 0 || raw[0] == '"' {
		return nil
	}
	for _, hint := range []string{"image", "audio", "video", "file", "document", "tools", `\u`} {
		if bytes.Contains(raw, []byte(hint)) {
			return inspectBlocks(raw, add, 0)
		}
	}
	return nil
}

func inspectBlocks(raw jsontext.Value, add func(string), depth int) error {
	if len(raw) == 0 || raw[0] != '[' && raw[0] != '{' {
		return nil
	}
	if depth > 4 {
		return unsupported("nested media content")
	}
	type block struct {
		Type    string            `json:"type"`
		Content jsontext.Value    `json:"content"`
		Output  jsontext.Value    `json:"output"`
		Tools   []toolDeclaration `json:"tools"`
	}
	var blocks []block
	if raw[0] == '{' {
		blocks = make([]block, 1)
		if err := unmarshalView(raw, &blocks[0]); err != nil {
			return unsupported("input item")
		}
	} else if err := unmarshalView(raw, &blocks); err != nil {
		return unsupported("input items")
	}
	for _, b := range blocks {
		switch strings.TrimSpace(b.Type) {
		case "image", "image_url", "input_image":
			add("image")
		case "input_audio":
			add("audio")
		case "video", "input_video", "video_url":
			add("video")
		case "input_file", "file", "document":
			add("file")
		case "additional_tools", "tool_search_output":
			inspectTools(b.Tools, add)
		}
		if err := inspectBlocks(b.Content, add, depth+1); err != nil {
			return err
		}
		if b.Type == "function_call_output" || b.Type == "custom_tool_call_output" {
			if err := inspectBlocks(b.Output, add, depth+1); err != nil {
				return err
			}
		}
	}
	return nil
}

func inspectGeminiContents(raw jsontext.Value, add func(string)) error {
	if len(raw) == 0 || raw[0] != '[' {
		return nil
	}
	if !bytes.Contains(raw, []byte("inlineData")) && !bytes.Contains(raw, []byte("inline_data")) &&
		!bytes.Contains(raw, []byte("fileData")) && !bytes.Contains(raw, []byte("file_data")) {
		return nil
	}
	type mediaRef struct {
		MimeCamel string `json:"mimeType"`
		MimeSnake string `json:"mime_type"`
	}
	type gPartInspect struct {
		InlineCamel *mediaRef `json:"inlineData"`
		InlineSnake *mediaRef `json:"inline_data"`
		FileCamel   *mediaRef `json:"fileData"`
		FileSnake   *mediaRef `json:"file_data"`
	}
	type gTurnInspect struct {
		Parts []gPartInspect `json:"parts"`
	}
	var turns []gTurnInspect
	if err := json.Unmarshal(raw, &turns); err != nil {
		return nil
	}
	addMime := func(ref *mediaRef) {
		if ref == nil {
			return
		}
		mime := ref.MimeCamel
		if mime == "" {
			mime = ref.MimeSnake
		}
		switch {
		case strings.HasPrefix(mime, "image/"):
			add("image")
		case strings.HasPrefix(mime, "audio/"):
			add("audio")
		case strings.HasPrefix(mime, "video/"):
			add("video")
		case mime != "":
			add("file")
		}
	}
	for _, t := range turns {
		for _, p := range t.Parts {
			addMime(p.InlineCamel)
			addMime(p.InlineSnake)
			addMime(p.FileCamel)
			addMime(p.FileSnake)
		}
	}
	return nil
}

func marshalToolReferenceJSON(p object) (string, error) {
	name := str(p["tool_name"])
	if name == "" {
		return "", unsupported("tool reference")
	}
	ref := object{"tool_name": name}
	if p["type"] != nil {
		ref["type"] = p["type"]
	}
	data, _ := json.Marshal(ref, json.Deterministic(true))
	return string(data), nil
}
