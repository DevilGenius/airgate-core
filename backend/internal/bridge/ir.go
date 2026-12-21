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
	Namespace string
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
	Namespace   string
	Kind        string // empty for ordinary functions
	Description string
	Schema      object // JSON Schema object (optional; nil means omitted)
	Strict      *bool
}

type irToolChoice struct {
	Mode       string // "" | "auto" | "none" | "required" | "tool"
	Name       string
	Namespace  string
	Restricted bool      // allowed_tools narrowed the declarations
	Excluded   []toolRef // reserve excluded names against alias collisions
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
	searchResults map[int][]toolRef // message index -> tools found in that turn
	OutputFormat  *irOutputFormat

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

// Resolve qualified names and length limits in one projection. Reserve literal
// names first, even those excluded by allowed_tools. Neither tool ordering nor
// choice filtering should change which tool a wire name refers to.
func projectIRToolNames(req *irRequest, out protocol.ID) (ToolNames, error) {
	var names ToolNames
	type slot struct {
		ref  toolRef
		name *string
	}
	var slots []slot
	reserved := make(map[string]bool)
	aliases := make(map[toolRef]string)
	var pending []toolRef
	reserve := func(ref toolRef) {
		if ref.namespace == "" && (len(ref.name) <= 64 || out == "messages") {
			reserved[ref.name] = true
		} else if _, seen := aliases[ref]; !seen {
			aliases[ref] = ""
			pending = append(pending, ref)
		}
	}
	var invalid bool
	add := func(ns string, name *string) {
		ref := toolRef{ns, *name}
		if !portableName(ref.name) || ns != "" && !portableName(ns) {
			invalid = true
			return
		}
		reserve(ref)
		if _, ok := aliases[ref]; ok {
			slots = append(slots, slot{ref, name})
		}
	}
	for i := range req.Tools {
		t := &req.Tools[i]
		add(t.Namespace, &t.Name)
	}
	if c := &req.ToolChoice; c.Name != "" {
		add(c.Namespace, &c.Name)
	}
	for i := range req.Messages {
		for j := range req.Messages[i].Parts {
			p := &req.Messages[i].Parts[j]
			if p.Kind == kindToolCall || p.Kind == kindToolResult && p.Name != "" {
				add(p.Namespace, &p.Name)
			}
		}
	}
	if invalid {
		return names, unsupported("tool name")
	}
	for _, ref := range req.ToolChoice.Excluded {
		reserve(ref)
	}
	slices.SortFunc(pending, func(a, b toolRef) int {
		if n := strings.Compare(a.namespace, b.namespace); n != 0 {
			return n
		}
		return strings.Compare(a.name, b.name)
	})
	for _, ref := range pending {
		base, seed := ref.name, ref.name
		if ref.namespace != "" {
			base = ref.namespace + "__" + ref.name
			seed = ref.namespace + "\x00" + ref.name
		}
		wire := base
		for salt := 0; len(wire) > 64 || reserved[wire]; salt++ {
			digest := sha256.Sum256([]byte(fmt.Sprintf("%d:%s", salt, seed)))
			wire = fmt.Sprintf("%.47s_%x", base, digest[:8])
		}
		reserved[wire], aliases[ref] = true, wire
	}
	for _, s := range slots {
		wire := aliases[s.ref]
		if wire != s.ref.name {
			if names.original == nil {
				names.original = make(map[string]string)
			}
			names.original[wire] = s.ref.name
			*s.name = wire
		}
	}
	for _, t := range req.Tools {
		if t.Namespace != "" || t.Kind != "" {
			if names.special == nil {
				names.special = make(map[string]toolIdentity)
			}
			names.special[t.Name] = toolIdentity{namespace: t.Namespace, kind: t.Kind}
		}
	}
	if names.special != nil || req.ToolChoice.Restricted || req.searchResults != nil {
		names.allowed = make(map[string]bool, len(req.Tools))
		for _, t := range req.Tools {
			names.allowed[t.Name] = req.ToolChoice.Mode != "none" && (req.ToolChoice.Mode != "tool" || req.ToolChoice.Name == t.Name)
		}
	}
	for index, refs := range req.searchResults {
		var found []string
		for _, ref := range refs {
			wire := aliases[ref]
			if wire == "" {
				wire = ref.name
			}
			if names.allowed[wire] {
				found = append(found, wire)
			}
		}
		if len(found) != 0 {
			req.Messages[index].Parts[0].Text = "Available tools: " + strings.Join(found, ", ")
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
