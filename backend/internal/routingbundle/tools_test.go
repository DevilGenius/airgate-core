package routingbundle

import (
	"encoding/json/v2"
	"math/big"
	"testing"

	"github.com/DevilGenius/airgate-sdk/metering"
	"github.com/DevilGenius/airgate-sdk/protocol/generation"
)

func TestToolRatesFollowRequestAndPhysicalRoute(t *testing.T) {
	c, d := automaticFixture(t)
	c.ToolPolicies = map[string]ToolPolicy{
		"web_search":       {Action: "bill", Price: "10", Cost: "5", Per: "1000"},
		"image_generation": {Action: "bill", Price: "0.05", Cost: "0.03", Per: "1"},
		"file_search":      {Action: "deny"},
	}
	c.Models[1].ToolCosts = map[string]string{"web_search": "0.002"}
	c.Requests[0].Layers[0].Routes[1].ToolCosts = map[string]string{"web_search": "0.001"}
	alias := c.Requests[0]
	alias.Key, alias.PriceModel = "free", "retail"
	alias.ToolPolicies = map[string]ToolPolicy{"web_search": {Action: "bill", Price: "0", Cost: "0.03", Per: "1"}}
	c.Requests = append(c.Requests, alias)
	raw, err := json.Marshal(c)
	if err != nil {
		t.Fatal(err)
	}
	c, err = DecodeCatalog(raw)
	if err != nil {
		t.Fatal(err)
	}
	s, err := Compile(c, d)
	if err != nil {
		t.Fatal(err)
	}
	delete(c.ToolPolicies, "web_search")
	c.Models[1].ToolCosts["web_search"] = "100"
	policy := s.ToolPolicy("Retail", map[string]bool{"tools.strip.file_search": true, "tools.strip.image_generation": true, "tools.deny.function": true})
	if policy("web_search") != "bill" || policy("file_search") != "deny" || policy("image_generation") != "strip" || policy("function") != "deny" {
		t.Fatal("permission precedence or snapshot isolation")
	}
	for _, name := range []string{"retail", "free"} {
		p, err := s.Resolve(Request{Model: name, Method: "POST", Path: "/v1/responses", Protocol: "responses", Operation: "generate"})
		if err != nil {
			t.Fatal(err)
		}
		for i, scheme := range []string{generation.MessagesTokens, generation.ChatTokens} {
			dims := map[string]string{"input": "1", "output": "2", "cache_read": "0", "cache_write": "0"}
			usage := metering.Measurement{Scheme: scheme, Version: 1, Complete: true, Items: []metering.Item{{Dimensions: dims}}}
			base, err := p.Calculate(i, usage)
			if err != nil || base.Charge.Provisional || base.Charge.Amount.RatString() != "9" {
				t.Fatal(base, err)
			}
			dims[metering.SearchRequests] = "3"
			wantSale, wantCost := int64(9000), int64(3006)
			if name == "retail" {
				wantSale += 30
			}
			if i == 1 {
				dims[metering.OutputImages] = "2"
				wantSale += 100
				wantCost = 3063
			}
			cost, err := p.Calculate(i, usage)
			if err != nil || cost.Charge.Provisional || cost.Actual.Provisional || cost.Charge.Amount.Cmp(big.NewRat(wantSale, 1000)) != 0 || cost.Actual.Amount.Cmp(big.NewRat(wantCost, 1000)) != 0 {
				t.Fatal(name, i, cost, err)
			}
			dims[metering.SearchRequests] = "0.5"
			if _, err := p.Calculate(i, usage); err == nil {
				t.Fatal("fractional search")
			}
			dims[metering.SearchRequests] = "1"
			delete(dims, "output")
			if cost, err := p.Calculate(i, usage); err != nil || !cost.Charge.Provisional || !cost.Actual.Provisional {
				t.Fatal("extra dimension masked missing base usage", err)
			}
			if i == 0 {
				dims[metering.OutputImages] = "1"
				if _, err := p.Calculate(i, usage); err == nil {
					t.Fatal("accepted a tool not metered by this producer")
				}
			}
		}
	}
}

func TestToolPolicyPublicationValidation(t *testing.T) {
	c, d := automaticFixture(t)
	s, err := Compile(c, d)
	if err != nil || s.ToolPolicy("retail", nil)("image_generation") != "strip" {
		t.Fatal("image_generation should be opt-in", err)
	}
	for _, tc := range []struct {
		name string
		rule ToolPolicy
	}{
		{"function", ToolPolicy{Action: "bill", Price: "0", Cost: "0", Per: "1"}},
		{"web_search_preview", ToolPolicy{Action: "deny"}},
		{"web_search", ToolPolicy{Action: "bill", Price: "1", Per: "1"}},
		{"web_search", ToolPolicy{Action: "bill", Price: "1", Cost: "0", Per: "0"}},
		{"web_search", ToolPolicy{Action: "bill", Price: "-1", Cost: "0", Per: "1"}},
		{"web_search", ToolPolicy{Action: "strip", Price: "1"}},
		{"web_search", ToolPolicy{Action: "typo"}},
	} {
		c.ToolPolicies = map[string]ToolPolicy{tc.name: tc.rule}
		if _, err := Compile(c, d); err == nil {
			t.Errorf("published %+v", tc)
		}
	}
}
