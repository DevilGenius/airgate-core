package bridge

import "github.com/DevilGenius/airgate-sdk/protocol"

// Mode and Budget retain controls that an effort label alone cannot express.
// A nil IncludeThoughts is different from an explicit request to hide summaries.
type irReasoning struct {
	Mode            string
	Budget          *int64
	Effort          string
	WantReasoning   bool
	IncludeThoughts *bool
}

func extractCommonEffort(m object, req *irRequest) {
	req.Effort = normalizeEffort(str(m["reasoning_effort"]))
	for _, key := range []string{"reasoning", "output_config"} {
		if o := obj(m[key]); o != nil {
			if req.Effort == "" {
				req.Effort = normalizeEffort(str(o["effort"]))
			}
			if key == "reasoning" {
				req.WantReasoning = true
				if summary := str(o["summary"]); summary != "" {
					include := summary != "none"
					req.IncludeThoughts = &include
				}
			}
		}
	}
	th := obj(m["thinking"])
	switch str(th["type"]) {
	case "enabled", "adaptive":
		req.Mode, req.WantReasoning = str(th["type"]), true
		if th["display"] == "omitted" {
			include := false
			req.IncludeThoughts = &include
		}
		if budget := number(th["budget_tokens"]); req.Mode == "enabled" && budget > 0 {
			req.Budget = &budget
			if req.Effort == "" {
				req.Effort = effortFromBudget(budget)
			}
		}
	case "disabled":
		req.Mode, req.Effort, req.WantReasoning = "disabled", "none", false
	}
}

func (r *irReasoning) readGeminiThinking(tc object) error {
	if flag, ok := tc["includeThoughts"].(bool); ok {
		r.IncludeThoughts = &flag
	}
	if raw := tc["thinkingBudget"]; raw != nil {
		n, ok := raw.(protocol.JSONNumber)
		budget, err := n.Int64()
		if !ok || err != nil || budget < -1 || tc["thinkingLevel"] != nil {
			return unsupported("thinkingBudget")
		}
		switch budget {
		case -1:
			r.Mode = "adaptive"
		case 0:
			r.Mode = "disabled"
		default:
			r.Mode, r.Budget = "enabled", &budget
		}
	}
	r.Effort = geminiThinkingEffort(tc)
	r.WantReasoning = r.Effort != "none" && (r.Effort != "" || tc["includeThoughts"] == true)
	return nil
}

func (r irReasoning) geminiThinking() object {
	if r.Effort == "none" {
		return object{"thinkingBudget": 0}
	}
	if r.Effort == "" && !r.WantReasoning {
		return nil
	}
	tc := object{"includeThoughts": r.IncludeThoughts == nil || *r.IncludeThoughts}
	switch {
	case r.Budget != nil:
		tc["thinkingBudget"] = *r.Budget
	case r.Mode == "adaptive" && r.Effort == "":
		tc["thinkingBudget"] = -1
	default:
		if level := geminiThinkingLevel(r.Effort); level != "" {
			tc["thinkingLevel"] = level
		}
	}
	return tc
}

// OpenAI represents a request to think with an effort, not a mode switch.
func (r irReasoning) openAIEffort() string {
	if r.Effort == "" && (r.Mode == "enabled" || r.Mode == "adaptive") {
		return "medium"
	}
	if r.Effort == "max" || r.Effort == "ultra" {
		return "xhigh"
	}
	return r.Effort
}

func messagesEffort(effort string) string {
	switch effort {
	case "minimal":
		return "low"
	case "xhigh", "ultra":
		return "max"
	default:
		return effort
	}
}

func (r *irRequest) writeMessagesThinking(dst object) error {
	switch {
	case r.Effort == "none":
		dst["thinking"] = object{"type": "disabled"}
	case r.Budget != nil:
		limit := number(r.MaxTokens)
		if v, ok := r.MaxTokens.(int64); ok {
			limit = v
		}
		if limit <= 1024 {
			return unsupported("thinking budget exceeds max_tokens")
		}
		budget := max(*r.Budget, 1024)
		if budget >= limit {
			budget = max(1024, limit-1024)
		}
		dst["thinking"] = object{"type": "enabled", "budget_tokens": budget}
	case r.Mode == "adaptive":
		dst["thinking"] = object{"type": "adaptive"}
	case r.Effort != "":
		dst["output_config"] = object{"effort": messagesEffort(r.Effort)}
	}
	if th := obj(dst["thinking"]); th != nil && th["type"] != "disabled" && r.IncludeThoughts != nil && !*r.IncludeThoughts {
		th["display"] = "omitted"
	}
	return nil
}
