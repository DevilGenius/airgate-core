package bridge

import (
	"bytes"
	"encoding/base64"
	"encoding/json/jsontext"
	"encoding/json/v2"
	"net/url"
	"strings"

	"github.com/DevilGenius/airgate-sdk/protocol"
)

// Inspect content and tool collections, never schemas, arbitrary arguments or
// the text of a prompt. The original media payload stays on the wire.
type toolDeclaration struct {
	Type  string            `json:"type"`
	Tools []toolDeclaration `json:"tools"`
}

func inspectTools(tools []toolDeclaration, add func(string)) {
	for _, t := range tools {
		switch strings.TrimSpace(t.Type) {
		case "image_generation":
			add("image_generation")
		case "web_search", "web_search_preview", "web_search_preview_2025_03_11", "web_search_2025_08_26":
			add("search")
		}
		inspectTools(t.Tools, add)
	}
}

func inspectContent(raw jsontext.Value, add func(string)) error {
	if len(raw) == 0 || raw[0] == '"' {
		return nil
	}
	for _, hint := range []string{"image", "audio", "video", "file", "tools", `\u`} {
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
		if err := json.Unmarshal(raw, &blocks[0]); err != nil {
			return unsupported("input item")
		}
	} else if err := json.Unmarshal(raw, &blocks); err != nil {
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
		case "input_file", "file":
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

// Only translate user-supplied URLs and typed image data. No fetching,
// provider file identifiers or implicit downgrades of image detail.
func imageBlock(p object, in, out protocol.ID) (object, error) {
	var uri, detail string
	switch in {
	case "messages":
		if p["type"] != "image" || only(p, "type", "source") != nil {
			return nil, unsupported("image")
		}
		s := obj(p["source"])
		switch str(s["type"]) {
		case "url":
			if only(s, "type", "url") != nil {
				return nil, unsupported("image URL")
			}
			uri = str(s["url"])
		case "base64":
			if only(s, "type", "media_type", "data") != nil {
				return nil, unsupported("image data")
			}
			uri = "data:" + str(s["media_type"]) + ";base64," + str(s["data"])
		default:
			return nil, unsupported("image source")
		}
	case "chat", "responses":
		u := p
		if in == "chat" {
			u = obj(p["image_url"])
			if p["type"] != "image_url" || only(p, "type", "image_url") != nil || only(u, "url", "detail") != nil {
				return nil, unsupported("image_url")
			}
			uri = str(u["url"])
		} else {
			if p["type"] != "input_image" || only(p, "type", "image_url", "detail") != nil {
				return nil, unsupported("input_image")
			}
			uri = str(p["image_url"])
		}
		if u["detail"] != nil {
			detail = str(u["detail"])
			if detail != "auto" && (out == "messages" || detail != "high" && detail != "low" && detail != "original") {
				return nil, unsupported("image detail")
			}
		}
	}
	src := object{"type": "url", "url": uri}
	if strings.HasPrefix(uri, "data:") {
		mime, data, ok := strings.Cut(uri[5:], ";base64,")
		if !ok || data == "" {
			return nil, unsupported("image data")
		}
		switch mime {
		case "image/png", "image/jpeg", "image/webp", "image/gif":
		default:
			return nil, unsupported("image type")
		}
		if _, err := base64.StdEncoding.DecodeString(data); err != nil {
			return nil, unsupported("image base64")
		}
		src = object{"type": "base64", "media_type": mime, "data": data}
	} else if u, err := url.Parse(uri); err != nil || u.Hostname() == "" || u.Scheme != "https" && u.Scheme != "http" {
		return nil, unsupported("image URL")
	}
	if out == "messages" {
		return object{"type": "image", "source": src}, nil
	}
	image := object{}
	if detail != "" {
		image["detail"] = detail
	}
	if out == "responses" {
		image["type"], image["image_url"] = "input_image", uri
		return image, nil
	}
	image["url"] = uri
	return object{"type": "image_url", "image_url": image}, nil
}

func referenceText(p object) (string, error) {
	if str(p["tool_name"]) == "" || only(p, "type", "tool_name") != nil {
		return "", unsupported("tool reference")
	}
	data, _ := json.Marshal(p, json.Deterministic(true))
	return string(data), nil
}

func resultContent(result any, failed bool, in, out protocol.ID) (any, error) {
	if s, ok := result.(string); ok {
		if failed {
			s = "[tool_error] " + s
		}
		return s, nil
	}
	if list(result) == nil {
		return nil, unsupported("tool result")
	}
	var texts []string
	var parts []any
	hasImage := false
	addText := func(s string) {
		texts = append(texts, s)
		kind := "text"
		if out == "responses" {
			kind = "input_text"
		}
		parts = append(parts, object{"type": kind, "text": s})
	}
	if failed {
		addText("[tool_error]")
	}
	for _, v := range list(result) {
		p := obj(v)
		switch p["type"] {
		case "text", "input_text":
			text, ok := p["text"].(string)
			if !ok || only(p, "type", "text") != nil || (in == "responses") != (p["type"] == "input_text") {
				return nil, unsupported("tool result text")
			}
			addText(text)
		case "tool_reference":
			if in != "messages" {
				return nil, unsupported("tool reference")
			}
			text, err := referenceText(p)
			if err != nil {
				return nil, err
			}
			addText(text)
		case "image", "input_image", "image_url":
			if out == "chat" {
				return nil, unsupported("tool result image")
			}
			img, err := imageBlock(p, in, out)
			if err != nil {
				return nil, err
			}
			parts = append(parts, img)
			hasImage = true
		default:
			return nil, unsupported("tool result block")
		}
	}
	if hasImage {
		return parts, nil
	}
	return strings.Join(texts, "\n"), nil
}
