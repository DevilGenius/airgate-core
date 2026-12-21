package bridge

import (
	"crypto/sha256"
	"encoding/base64"
	"encoding/json/jsontext"
	"encoding/json/v2"
	"fmt"
	"net/url"
	"slices"
	"strings"

	"github.com/DevilGenius/airgate-sdk/protocol"
)

// Canonical IR shared across all standard generation protocols.
// Every standard protocol (chat, responses, messages, gemini) parses into and
// builds from this shared shape, enabling O(N) pairwise conversion across all
// protocols.

type partKind uint8

const (
	kindText partKind = iota
	kindImage
	kindFile
	kindToolCall
	kindToolResult
	kindThinking
)

type irPart struct {
	Kind partKind
	Text string // text, thinking, or tool_result text

	// Image or file payload
	MediaType string
	Data      string // base64 payload (without data: prefix)
	URL       string // http(s) URL or provider file URI
	Filename  string // original PDF filename when supplied
	Detail    string // auto | low | high | original

	// Tool call
	ID        string
	Name      string
	Arguments string // JSON object string

	// Tool result
	CallID  string
	IsError bool
	Images  []irPart
}

type irMessage struct {
	Role  string // "user" | "assistant"
	Parts []irPart
}

type irTool struct {
	Name        string
	Description string
	Schema      object // JSON Schema object (optional; nil means omitted)
	Strict      *bool
}

type irToolChoice struct {
	Mode string // "" | "auto" | "none" | "required" | "tool"
	Name string
}

type irRequest struct {
	Model         string
	Stream        any // nil if omitted; bool if explicitly set
	System        string
	Messages      []irMessage
	Tools         []irTool
	ToolChoice    irToolChoice
	ParallelTools *bool
	MaxTokens     any // preserves protocol.JSONNumber or int64
	Temperature   any
	TopP          any
	Stop          []string
	irReasoning
	OutputFormat *irOutputFormat

	// OpenAI-family optional controls (forwarded to chat/responses, filtered elsewhere)
	ServiceTier    any
	Store          any
	User           any
	PromptCacheKey string
}

func (p irPart) dataURI() string {
	if p.Data != "" {
		mime := p.MediaType
		if mime == "" {
			mime = "image/png"
		}
		return "data:" + mime + ";base64," + p.Data
	}
	return p.URL
}

func attachmentText(p irPart) string {
	mime := p.MediaType
	if mime == "" {
		mime = "application/octet-stream"
	}
	if p.URL != "" {
		return "[attachment " + mime + ": " + p.URL + "]"
	}
	return "[attachment " + mime + "]"
}

func validateImageBase64(mime, data string) error {
	if data == "" {
		return unsupported("image data")
	}
	switch mime {
	case "image/png", "image/jpeg", "image/webp", "image/gif":
	default:
		return unsupported("image type")
	}
	if _, err := base64.StdEncoding.DecodeString(data); err != nil {
		return unsupported("image base64")
	}
	return nil
}

func validateImageURL(uri string) error {
	u, err := url.Parse(uri)
	if err != nil || u.Hostname() == "" || (u.Scheme != "https" && u.Scheme != "http") {
		return unsupported("image URL")
	}
	return nil
}

func validateImageDetail(detail string) error {
	switch detail {
	case "", "auto", "low", "high", "original":
		return nil
	default:
		return unsupported("image detail")
	}
}

func parseImageURI(uri, detail string) (irPart, error) {
	if err := validateImageDetail(detail); err != nil {
		return irPart{}, err
	}
	if strings.HasPrefix(uri, "data:") {
		mime, data, ok := strings.Cut(uri[5:], ";base64,")
		if !ok {
			return irPart{}, unsupported("image data")
		}
		if err := validateImageBase64(mime, data); err != nil {
			return irPart{}, err
		}
		return irPart{Kind: kindImage, MediaType: mime, Data: data, Detail: detail}, nil
	}
	if err := validateImageURL(uri); err != nil {
		return irPart{}, err
	}
	return irPart{Kind: kindImage, URL: uri, Detail: detail}, nil
}

func effortFromBudget(budget int64) string {
	switch {
	case budget < 0:
		return "medium"
	case budget == 0:
		return "none"
	case budget <= 2048:
		return "low"
	case budget <= 8192:
		return "medium"
	default:
		return "high"
	}
}

func normalizeEffort(raw string) string {
	return strings.ToLower(strings.TrimSpace(raw))
}

func parseStopField(v any) []string {
	if s, ok := v.(string); ok && s != "" {
		return []string{s}
	}
	var out []string
	for _, item := range list(v) {
		if s, ok := item.(string); ok && s != "" {
			out = append(out, s)
		}
	}
	return out
}

func parseJSONObjectArgs(raw string) object {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return object{}
	}
	var m object
	if json.Unmarshal([]byte(trimmed), &m, protocol.PreserveNumbers()) != nil || m == nil {
		return object{}
	}
	return m
}

func validToolNameChar(c rune) bool {
	return c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' || c == '_' || c == '-'
}

// projectIRToolNames validates and bijectively shortens tool names > 64 chars
// for wire targets that enforce a 64-character identifier ceiling (chat,
// responses, gemini). Messages retains full tool names.
func projectIRToolNames(req *irRequest, out protocol.ID) (ToolNames, error) {
	var names ToolNames
	if out == "messages" {
		return names, nil
	}
	var slots []*string
	for i := range req.Tools {
		slots = append(slots, &req.Tools[i].Name)
	}
	if req.ToolChoice.Name != "" {
		slots = append(slots, &req.ToolChoice.Name)
	}
	for i := range req.Messages {
		for j := range req.Messages[i].Parts {
			p := &req.Messages[i].Parts[j]
			if p.Kind == kindToolCall || (p.Kind == kindToolResult && p.Name != "") {
				slots = append(slots, &p.Name)
			}
		}
	}
	reserved := make(map[string]bool)
	var long []string
	for _, slot := range slots {
		name := *slot
		if name == "" || strings.IndexFunc(name, func(c rune) bool { return !validToolNameChar(c) }) >= 0 {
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
		if short := alias[*slot]; short != "" {
			*slot = short
		}
	}
	return names, nil
}

// validateToolSchema checks that a non-nil tool schema is an object schema with
// a valid properties map (if present).
func validateToolSchema(v any) (object, error) {
	if v == nil {
		return nil, nil
	}
	schema := obj(v)
	if schema == nil || schema["type"] != "object" || (schema["properties"] != nil && obj(schema["properties"]) == nil) {
		return nil, unsupported("tool parameters")
	}
	return schema, nil
}

// validateToolCallWire checks that a tool call has identity and valid JSON object arguments for messages.
func (c call) validJSONArgs() bool {
	return jsontext.Value(c.Arguments).IsValid() && strings.HasPrefix(strings.TrimSpace(c.Arguments), "{")
}
