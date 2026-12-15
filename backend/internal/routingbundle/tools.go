package routingbundle

import (
	"fmt"
	"maps"
	"slices"

	"github.com/DevilGenius/airgate-core/internal/bridge"
	"github.com/DevilGenius/airgate-core/internal/pricing"
	"github.com/DevilGenius/airgate-sdk/metering"
)

// Price and cost are USD per Per units; the request chooses the sale and the
// physical route can override its own cost (always USD per single unit).
type ToolPolicy struct {
	Action string `json:"action"`
	Price  string `json:"price,omitempty"`
	Cost   string `json:"cost,omitempty"`
	Per    string `json:"per,omitempty"`
}

type toolRules struct {
	actions map[string]string
	rates   map[string]pricing.ToolRate
}

func compileTools(base, overrides map[string]ToolPolicy) (toolRules, error) {
	rules := toolRules{actions: map[string]string{"image_generation": "strip"}, rates: map[string]pricing.ToolRate{}}
	for _, layer := range []map[string]ToolPolicy{base, overrides} {
		if len(layer) > 64 {
			return toolRules{}, fmt.Errorf("too many tool policies")
		}
		for name, p := range layer {
			if !bridge.ValidToolName(name) {
				return toolRules{}, fmt.Errorf("invalid tool name %q", name)
			}
			dimension, measurable := metering.ToolDimension(name)
			switch p.Action {
			case "bill":
				if !measurable {
					return toolRules{}, fmt.Errorf("%s has no provider execution meter", name)
				}
				rate, err := pricing.CompileToolRate(p.Price, p.Cost, p.Per)
				if err != nil {
					return toolRules{}, fmt.Errorf("%s: %w", name, err)
				}
				rules.rates[dimension] = rate
			case "strip", "deny":
				if p.Price != "" || p.Cost != "" || p.Per != "" {
					return toolRules{}, fmt.Errorf("%s: only bill accepts prices", name)
				}
				delete(rules.rates, dimension)
			default:
				return toolRules{}, fmt.Errorf("%s: expected bill, strip or deny", name)
			}
			rules.actions[name] = p.Action
		}
	}
	return rules, nil
}

func compileToolCosts(costs map[string]string) (map[string]pricing.ToolRate, error) {
	if len(costs) == 0 {
		return nil, nil
	}
	out := make(map[string]pricing.ToolRate)
	for name, value := range costs {
		d, ok := metering.ToolDimension(name)
		if !ok {
			return nil, fmt.Errorf("unknown metered tool %q", name)
		}
		rate, err := pricing.CompileToolRate("0", value, "1")
		if err != nil {
			return nil, fmt.Errorf("%s: %w", name, err)
		}
		out[d] = rate
	}
	return out, nil
}

func (r toolRules) bind(b pricing.Binding, profile ExecutionProfile, scheme metering.Scheme, model, route map[string]pricing.ToolRate) (pricing.Binding, error) {
	for dimension := range r.rates {
		if slices.Contains(scheme.OptionalDimensions, dimension) {
			continue
		}
		tool, _ := metering.ToolForDimension(dimension)
		feature := tool
		if feature == "web_search" {
			feature = "search"
		}
		for _, e := range profile.Endpoints {
			if bridge.Standard(e.Interface) && slices.Contains(e.Capabilities.Features, feature) {
				return b, fmt.Errorf("%s supports %s but does not meter %s", e.Protocol, tool, dimension)
			}
		}
	}
	rates := r.rates
	if len(model)+len(route) > 0 {
		rates = maps.Clone(rates)
		for _, layer := range []map[string]pricing.ToolRate{model, route} {
			for d, cost := range layer {
				rates[d] = rates[d].WithCost(cost)
			}
		}
	}
	return b.WithTools(rates)
}

// ToolPolicy freezes a model lookup for the entire walk, including namespaces.
// Group restrictions never enable a tool or change a published rate.
func (s *Snapshot) ToolPolicy(model string, group map[string]bool) func(string) string {
	actions := s.plans[canonicalModel(model)].tools.actions
	return func(tool string) string {
		action := actions[tool]
		if action == "deny" || group["tools.deny."+tool] {
			return "deny"
		}
		if action == "strip" || group["tools.strip."+tool] {
			return "strip"
		}
		return action
	}
}
