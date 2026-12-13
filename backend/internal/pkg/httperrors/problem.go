package httperrors

import (
	"encoding/json/v2"
	"fmt"
	"strconv"
	"strings"
)

// Problem contains only the displayable fields of an upstream failure. These
// are still untrusted until the monitor worker redacts them. In-band status is
// diagnostic only, never evidence for scheduling, billing or replay.
type Problem struct {
	Status    int    `json:"status,omitzero"`
	Type      string `json:"type,omitempty"`
	Code      string `json:"code,omitempty"`
	Param     string `json:"param,omitempty"`
	RequestID string `json:"request_id,omitempty"`
	Message   string `json:"message,omitempty"`
}

// ParseProblem handles HTTP errors, OAuth errors and terminal stream events.
// Only the actual error fields leave this function, never the response object.
func ParseProblem(status int, body []byte) Problem {
	p := Problem{Status: status}
	if len(body) == 0 {
		return p
	}
	var raw map[string]any
	if err := json.Unmarshal(body, &raw); err != nil {
		text := strings.TrimSpace(string(body))
		if text != "" && !strings.ContainsRune("<[{", rune(text[0])) {
			p.Message = text
		}
		return p
	}
	p.RequestID, _ = raw["request_id"].(string)
	if status < 400 {
		for _, key := range []string{"status", "status_code"} {
			var n int
			switch v := raw[key].(type) {
			case float64:
				if v == float64(int(v)) {
					n = int(v)
				}
			case string:
				n, _ = strconv.Atoi(v)
			}
			if n >= 400 && n <= 599 {
				p.Status = n
				break
			}
		}
	}
	if response, ok := raw["response"].(map[string]any); ok && response["error"] != nil {
		raw = response
	}
	for _, key := range []string{"error", "detail"} {
		switch v := raw[key].(type) {
		case string:
			if v != "" {
				p.readFields(raw)
				if p.Message == "" {
					p.Message = v
				} else if p.Code == "" && v != p.Message {
					p.Code = v
				}
				return p
			}
		case map[string]any:
			if p.readFields(v) {
				if p.Message == "" {
					p.Message = problemMessage(raw)
				}
				return p
			}
		}
	}
	p.readFields(raw)
	return p
}

func problemMessage(fields map[string]any) string {
	for _, key := range []string{"message", "error_description", "detail"} {
		if msg, _ := fields[key].(string); strings.TrimSpace(msg) != "" {
			return msg
		}
	}
	return ""
}

func (p *Problem) readFields(fields map[string]any) bool {
	p.Type, _ = fields["type"].(string)
	p.Code, _ = fields["code"].(string)
	p.Message = problemMessage(fields)
	p.Param, _ = fields["param"].(string)
	if id, _ := fields["request_id"].(string); id != "" {
		p.RequestID = id
	}
	if p.Type == "error" || strings.HasPrefix(p.Type, "response.") {
		p.Type = "" // event envelope, not an error type
	}
	return p.Type != "" || p.Code != "" || p.Message != ""
}

func (p Problem) Diagnostic() string {
	kind := p.Type
	if kind == "" {
		kind = p.Code
	}
	msg := p.Message
	if msg == "" {
		msg = kind
	} else if kind != "" {
		msg = kind + ": " + msg
	}
	if p.Status >= 400 && msg != "" && (len(msg) < 5 || !strings.EqualFold(msg[:5], "HTTP ")) {
		return fmt.Sprintf("HTTP %d: %s", p.Status, msg)
	}
	return msg
}
