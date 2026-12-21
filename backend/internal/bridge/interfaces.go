package bridge

import (
	"encoding/json/jsontext"
	"encoding/json/v2"
	"errors"
	"slices"
	"strings"

	"github.com/DevilGenius/airgate-sdk/protocol"
	"github.com/DevilGenius/airgate-sdk/protocol/generation"
)

// Only these interfaces participate in the shared bridge. A plugin may
// still register any other interface for native execution.
var standardIDs = []protocol.ID{"chat", "responses", "messages", "gemini"}

func StandardPaths() map[string]protocol.ID {
	result := make(map[string]protocol.ID)
	for _, id := range standardIDs {
		for _, name := range generation.HTTPPaths(id) {
			result[name] = id
		}
	}
	return result
}

// ResolveStandardPath matches either an exact standard path (/v1/chat/completions,
// /v1/responses, /v1/messages) or a parameterized Gemini generation path
// (/v1beta/models/{model}:generateContent or :streamGenerateContent).
// Zero-allocation fast path for HTTP ingress.
func ResolveStandardPath(path string) (canonical string, id protocol.ID, model string, stream bool, ok bool) {
	switch path {
	case "/v1/chat/completions":
		return path, "chat", "", false, true
	case "/v1/responses", "/responses":
		return path, "responses", "", false, true
	case "/v1/messages":
		return path, "messages", "", false, true
	case "/v1beta/models/:generateContent":
		return path, "gemini", "", false, true
	case "/v1beta/models/:streamGenerateContent":
		return path, "gemini", "", true, true
	}
	const geminiPrefix = "/v1beta/models/"
	if !strings.HasPrefix(path, geminiPrefix) {
		return "", "", "", false, false
	}
	rest := path[len(geminiPrefix):]
	name, action, found := strings.Cut(rest, ":")
	if !found || name == "" || strings.Contains(name, "/") {
		return "", "", "", false, false
	}
	switch action {
	case "generateContent":
		return "/v1beta/models/:generateContent", "gemini", name, false, true
	case "streamGenerateContent":
		return "/v1beta/models/:streamGenerateContent", "gemini", name, true, true
	default:
		return "", "", "", false, false
	}
}

func Standard(i protocol.Interface) bool {
	return i.Operation == "generate" && i.Transport == "http" && slices.Contains(standardIDs, i.Protocol)
}

// ReadEffort extracts the wire value. Ranking, ceilings and minimums are
// routing policy and are not applied here.
func ReadEffort(id protocol.ID, fields map[string]jsontext.Value) (string, error) {
	var value string
	var err error
	switch id {
	case "responses", "messages":
		key := "reasoning"
		if id == "messages" {
			key = "output_config"
		}
		if raw := fields[key]; raw != nil {
			var opts struct {
				Effort string `json:"effort"`
			}
			err = json.Unmarshal(raw, &opts)
			value = opts.Effort
		}
		if id == "messages" && err == nil && fields["thinking"] != nil {
			var th struct {
				Type   string `json:"type"`
				Budget int64  `json:"budget_tokens"`
			}
			err = json.Unmarshal(fields["thinking"], &th)
			if th.Type == "disabled" {
				value = "none"
			} else if th.Type == "enabled" && value == "" && th.Budget > 0 {
				value = effortFromBudget(th.Budget)
			}
		}
	case "chat":
		if raw := fields["reasoning_effort"]; raw != nil {
			err = json.Unmarshal(raw, &value)
		}
	case "gemini":
		raw := fields["generationConfig"]
		if len(raw) == 0 {
			raw = fields["generation_config"]
		}
		if len(raw) > 0 && string(raw) != "null" {
			var gc object
			if err = json.Unmarshal(raw, &gc, protocol.PreserveNumbers()); err == nil {
				camelKeysInPlace(gc)
				value = geminiThinkingEffort(obj(gc["thinkingConfig"]))
			}
		}
	}
	if err != nil {
		return "", errors.New("invalid reasoning options")
	}
	return value, nil
}

func SupportsEffort(i protocol.Interface, caps protocol.Capabilities, effort string) bool {
	if effort == "" {
		return true
	}
	if !Standard(i) || effort != "none" && !slices.Contains(caps.Features, "reasoning") {
		return false
	}
	return i.Protocol != "messages" || slices.Contains([]string{"none", "low", "medium", "high", "max"}, effort)
}

// ConversionFor supplies a bounded default only where the wire protocol
// requires an explicit output limit. Never replace a client-specified value.
func ConversionFor(id protocol.ID, caps protocol.Capabilities, req protocol.Requirements) Conversion {
	var opts Conversion
	if id == "messages" && req.MaxOutputTokens == nil {
		opts.MaxOutput = caps.MaxOutputTokens
		if n := caps.ContextWindow; n > 0 && (opts.MaxOutput == 0 || n < opts.MaxOutput) {
			opts.MaxOutput = n
		}
	}
	return opts
}
