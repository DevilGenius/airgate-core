package accountimportdsl

import (
	"testing"

	appaccount "github.com/DevilGenius/airgate-core/internal/app/account"
	appproxy "github.com/DevilGenius/airgate-core/internal/app/proxy"
)

func intPtr(value int) *int { return &value }

func TestApplyUsesFirstMatchingRule(t *testing.T) {
	config := Config{
		Version: Version,
		Rules: []Rule{
			{
				Name: "OpenAI Plus",
				When: []Condition{
					{Field: "platform", Op: "eq", Value: "openai"},
					{Field: "type", Op: "eq", Value: "oauth"},
					{Field: "credentials.plan_type", Op: "in", Values: []string{"plus"}},
				},
				Set: Assignment{
					MaxConcurrency: intPtr(20),
					GroupIDs:       []int64{3, 5},
				},
			},
			{
				Name: "Catch all OAuth",
				When: []Condition{{Field: "type", Op: "eq", Value: "oauth"}},
				Set:  Assignment{MaxConcurrency: intPtr(50)},
			},
		},
	}
	items := []appaccount.CreateInput{
		{Name: "plus-1", Platform: "openai", Type: "oauth", Credentials: map[string]string{"plan_type": "Plus"}},
		{Name: "free", Platform: "openai", Type: "oauth", Credentials: map[string]string{"plan_type": "free"}},
		{Name: "plus-2", Platform: "openai", Type: "oauth", Credentials: map[string]string{"plan_type": "plus"}},
		{Name: "plus-3", Platform: "openai", Type: "oauth", Credentials: map[string]string{"plan_type": "plus"}},
	}

	got, err := config.Apply(items)
	if err != nil {
		t.Fatalf("Apply() error = %v", err)
	}
	if got[1].MaxConcurrency != 50 {
		t.Fatalf("fallback capacity = %d, want 50", got[1].MaxConcurrency)
	}
	if got[0].MaxConcurrency != 20 || len(got[0].GroupIDs) != 2 || got[0].GroupIDs[0] != 3 {
		t.Fatalf("plus assignment = %+v", got[0])
	}
}

func TestPlanTypeConditionsUseCanonicalAliases(t *testing.T) {
	config := Config{
		Version: Version,
		Rules: []Rule{
			{
				Name: "Team plans",
				When: []Condition{{
					Field:  "credentials.plan_type",
					Op:     "in",
					Values: []string{"team", "k12", "prolite"},
				}},
				Set: Assignment{MaxConcurrency: intPtr(50)},
			},
		},
	}
	items := make([]appaccount.CreateInput, 0, 4)
	for _, plan := range []string{"TEAM", "K12", "ChatGPT ProLite", "SELF_SERVE_BUSINESS_PRO_LITE"} {
		items = append(items, appaccount.CreateInput{Credentials: map[string]string{"plan_type": plan}})
	}
	got, err := config.Apply(items)
	if err != nil {
		t.Fatalf("Apply() error = %v", err)
	}
	for index, item := range got {
		if item.MaxConcurrency != 50 {
			t.Fatalf("plan alias %q max concurrency = %d, want 50", items[index].Credentials["plan_type"], item.MaxConcurrency)
		}
	}
}

func TestImportGroupPoolsRequireUniqueSelectedGroups(t *testing.T) {
	for _, pools := range []string{
		`{"group_id":4,"pool":"other"}`,
		`{"group_id":2,"pool":"one"},{"group_id":2,"pool":"two"}`,
		`{"group_id":2,"pool":"BAD"}`,
		`{"group_id":2,"pool":"*"}`,
		`{"group_id":2,"pool":""}`,
	} {
		if _, err := Parse(`{"version":1,"rules":[{"name":"test","when":[],"set":{"group_ids":[2],"model_downgrade_threshold":0,"group_pools":[` + pools + `]}}]}`); err == nil {
			t.Fatalf("invalid pools accepted: %s", pools)
		}
	}
}

func TestImportGroupPrioritiesRequireSelectedGroups(t *testing.T) {
	config := func(priorities string) (Config, error) {
		return Parse(`{"version":1,"rules":[{"name":"test","when":[],"set":{"group_ids":[2,3],"model_downgrade_threshold":0,"group_priorities":[` + priorities + `]}}]}`)
	}
	for _, raw := range []string{
		`{"group_id":1,"mode":"fixed","value":0}`,
		`{"group_id":2,"mode":"fixed","value":0},{"group_id":2,"mode":"fixed","value":1}`,
		`{"group_id":2,"mode":"fixed","value":-100000}`,
		`{"group_id":2,"mode":"fixed","value":0,"step":1}`,
		`{"group_id":2,"mode":"sequence","step":1,"group_size":1}`,
		`{"group_id":2,"mode":"sequence","initial":0,"step":0,"group_size":1}`,
		`{"group_id":2,"mode":"sequence","initial":0,"step":1,"group_size":0}`,
		`{"group_id":2,"mode":"sequence","initial":0,"step":1,"group_size":2,"min":1}`,
	} {
		if _, err := config(raw); err == nil {
			t.Fatalf("accepted invalid group priorities: %s", raw)
		}
	}
	c, err := config(`{"group_id":2,"mode":"fixed","value":0},{"group_id":3,"mode":"sequence","initial":10,"step":-5,"group_size":2,"min":2}`)
	if err != nil {
		t.Fatal(err)
	}
	items, err := c.Apply([]appaccount.CreateInput{{Name: "one"}})
	if err != nil || len(items[0].ImportGroupPriorities) != 2 {
		t.Fatal(items, err)
	}
	p := items[0].ImportGroupPriorities
	if p[0].NextPriority(nil) != 0 || p[1].NextPriority(map[int]bool{10: true, 5: true}) != 2 {
		t.Fatal("expected fixed zero and clamped sequence")
	}
}

func TestParseRejectsRemovedSchedulingAndUnknownFields(t *testing.T) {
	for _, raw := range []string{
		`{"version":1,"rules":[{"name":"bad","when":[],"set":{"priority":{"mode":"fixed","value":50},"model_downgrade_threshold":0}}]}`,
		`{"version":1,"rules":[{"name":"bad","when":[],"set":{"scheduling_weight":100,"model_downgrade_threshold":0}}]}`,
		`{"version":1,"rules":[{"name":"bad","when":[],"set":null}]}`,
		`{"version":1,"rules":[{"name":"bad","when":[],"set":{}}]}`,
		`{"version":1,"rules":[{"name":"bad","when":[],"set":{"model_downgrade_threshold":0,"model_downgrade_threshold_enabled":true}}]}`,
		`{"version":1,"rules":[{"name":"bad","when":[],"set":{"model_downgrade_threshold":null}}]}`,
		`{"version":1,"rules":[{"name":"bad","when":[],"set":{"proxy_slot":"random","model_downgrade_threshold":0}}]}`,
		`{"version":1,"rules":[],"unknown":true}`,
		`{"version":2,"rules":[]}`,
	} {
		if _, err := Parse(raw); err == nil {
			t.Fatalf("Parse(%s) error = nil", raw)
		}
	}
}

func TestApplySkipsDisabledRule(t *testing.T) {
	disabled := false
	config := Config{
		Version: Version,
		Rules: []Rule{
			{Name: "disabled", Enabled: &disabled, Set: Assignment{MaxConcurrency: intPtr(99)}},
			{Name: "fallback", Set: Assignment{MaxConcurrency: intPtr(10)}},
		},
	}
	items, err := config.Apply([]appaccount.CreateInput{{Name: "one"}})
	if err != nil {
		t.Fatalf("Apply() error = %v", err)
	}
	if items[0].MaxConcurrency != 10 {
		t.Fatalf("max concurrency = %d, want fallback 10", items[0].MaxConcurrency)
	}
}

func TestParseAssignmentWithoutEnabledFields(t *testing.T) {
	config, err := Parse(`{"version":1,"rules":[{"name":"current","when":[],"set":{` +
		`"max_concurrency":99,` +
		`"group_ids":[2],` +
		`"proxy_id":7,"proxy_slot":"random",` +
		`"model_downgrade_threshold":0.8}}]}`)
	if err != nil {
		t.Fatalf("Parse() error = %v", err)
	}
	assignment := config.Rules[0].Set
	if assignment.MaxConcurrency == nil || *assignment.MaxConcurrency != 99 ||
		len(assignment.GroupIDs) != 1 || assignment.GroupIDs[0] != 2 ||
		assignment.ProxyID == nil || *assignment.ProxyID != 7 || assignment.ProxySlot == nil || !assignment.ProxySlot.Random ||
		assignment.ModelDowngradeThreshold != 0.8 {
		t.Fatalf("assignment = %+v", assignment)
	}
	items, err := config.Apply([]appaccount.CreateInput{{Name: "proxy"}})
	if err != nil || items[0].ProxyID == nil || *items[0].ProxyID != 7 || items[0].ProxyAssignment != appproxy.AssignmentRandom {
		t.Fatalf("applied proxy assignment = %+v, err=%v", items[0], err)
	}
}

func TestApplyAlwaysSetsModelDowngradeThreshold(t *testing.T) {
	config := Config{Version: Version, Rules: []Rule{{
		Name: "threshold",
		Set:  Assignment{ModelDowngradeThreshold: 0.85},
	}}}
	items, err := config.Apply([]appaccount.CreateInput{{Name: "one", ModelDowngradeThreshold: 0.2}})
	if err != nil {
		t.Fatalf("Apply() error = %v", err)
	}
	if items[0].ModelDowngradeThreshold != 0.85 {
		t.Fatalf("threshold = %v, want 0.85", items[0].ModelDowngradeThreshold)
	}
}

func TestProxySlotNumericAssignment(t *testing.T) {
	config, err := Parse(`{"version":1,"rules":[{"name":"proxy","when":[],"set":{` +
		`"proxy_id":7,"proxy_slot":42,"model_downgrade_threshold":0}}]}`)
	if err != nil {
		t.Fatalf("Parse() error = %v", err)
	}
	items, err := config.Apply([]appaccount.CreateInput{{Name: "numeric"}})
	if err != nil || items[0].ProxyID == nil || *items[0].ProxyID != 7 ||
		items[0].ProxyAssignment != appproxy.AssignmentCustom || items[0].ProxySlot == nil || *items[0].ProxySlot != 42 {
		t.Fatalf("numeric proxy assignment = %+v, err=%v", items[0], err)
	}
}
