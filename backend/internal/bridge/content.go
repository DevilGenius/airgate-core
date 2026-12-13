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

// Only inspect actual content blocks; an example in a text prompt or a tool
// schema is not a request for vision. Avoid reparsing ordinary text requests.
func hasImage(raw jsontext.Value) bool {
	if !bytes.Contains(raw, []byte("image")) {
		return false
	}
	type block struct {
		Type    string         `json:"type"`
		Content jsontext.Value `json:"content"`
	}
	var items []struct {
		Content jsontext.Value `json:"content"`
		Output  jsontext.Value `json:"output"`
	}
	if json.Unmarshal(raw, &items) != nil {
		return false
	}
	var contains func(jsontext.Value, bool) bool
	contains = func(data jsontext.Value, nested bool) bool {
		var blocks []block
		if len(data) == 0 || data[0] != '[' || json.Unmarshal(data, &blocks) != nil {
			return false
		}
		for _, b := range blocks {
			switch b.Type {
			case "image", "image_url", "input_image":
				return true
			case "tool_result":
				if !nested && contains(b.Content, true) {
					return true
				}
			}
		}
		return false
	}
	for _, item := range items {
		if contains(item.Content, false) || contains(item.Output, true) {
			return true
		}
	}
	return false
}

// Only translate user-supplied URLs and typed image data. No fetching,
// provider file identifiers or implicit downgrades of image detail.
func imageBlock(p object, in, out protocol.ID) (object, error) {
	var uri string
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
		if u["detail"] != nil && u["detail"] != "auto" {
			return nil, unsupported("image detail")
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
	switch out {
	case "messages":
		return object{"type": "image", "source": src}, nil
	case "responses":
		return object{"type": "input_image", "image_url": uri}, nil
	default:
		return object{"type": "image_url", "image_url": object{"url": uri}}, nil
	}
}

func referenceText(p object) (string, error) {
	if str(p["tool_name"]) == "" || only(p, "type", "tool_name") != nil {
		return "", unsupported("tool reference")
	}
	data, _ := json.Marshal(p)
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
		case "image", "input_image":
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
