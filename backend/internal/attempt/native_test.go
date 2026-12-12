package attempt

import (
	"context"
	"encoding/json"
	"testing"

	"github.com/DevilGenius/airgate-core/ent"
	"github.com/DevilGenius/airgate-core/internal/modelpolicy"
	"github.com/DevilGenius/airgate-core/internal/routegraph"
	"github.com/DevilGenius/airgate-core/internal/routingbundle"
	"github.com/DevilGenius/airgate-core/internal/scheduler"
	"github.com/DevilGenius/airgate-sdk/execution"
	"github.com/DevilGenius/airgate-sdk/metering"
	"github.com/DevilGenius/airgate-sdk/pricing"
	"github.com/DevilGenius/airgate-sdk/protocol"
)

func TestCredentialAccountIDsAreCanonicalAndBounded(t *testing.T) {
	for _, ids := range [][]string{{"0"}, {"-1"}, {"01"}, {"+1"}, {"account"}, {"1", "1"}} {
		if _, err := accountSet(ids); err == nil {
			t.Fatal("invalid account IDs accepted", ids)
		}
	}
	if got, err := accountSet([]string{"1", "2"}); err != nil || len(got) != 2 {
		t.Fatal(got, err)
	}
}

func TestQualityFilterUsesOnlyValidSamplesAndCannotBypassCognition(t *testing.T) {
	r := NativeResolver{GroupID: 7, Scheduler: scheduler.NewScheduler(nil, nil)}
	b := routingbundle.Binding{UpstreamModel: "M", MinSuccessRate: 0.9, RequireCognitionPassed: true}
	a := &ent.Account{ID: 1, Extra: map[string]any{"cognition_degraded": false}}
	req := execution.Request{Model: "m", Account: execution.Account{ID: "1"}}
	if !r.allows(b, a) {
		t.Fatal("cold start rejected")
	}
	for range 8 {
		r.Observe(req, execution.Result{Status: execution.Completed, Evidence: execution.Executed})
	}
	failure := execution.Result{Status: execution.Failed, Evidence: execution.PossiblyExecuted, Failure: &execution.Failure{Class: execution.Transient}}
	r.Observe(req, failure)
	r.Observe(req, execution.Result{Status: execution.Failed, Evidence: execution.Rejected, Failure: &execution.Failure{Class: execution.InvalidRequest}})
	if !r.allows(b, a) {
		t.Fatal("client error counted")
	}
	r.Observe(req, failure)
	if r.allows(b, a) {
		t.Fatal("low success rate accepted")
	}
	b.MinSuccessRate = .8
	if !r.allows(b, a) {
		t.Fatal("exact threshold rejected")
	}
	r.Filter = func(f UpstreamFacts) bool {
		if f.Samples != 10 || f.SuccessRate != .8 || !f.CognitionTested || f.GroupID != 7 {
			t.Fatal(f)
		}
		return false
	}
	if r.allows(b, a) {
		t.Fatal("custom predicate bypassed")
	}
	r.Filter = func(UpstreamFacts) bool { return true }
	a.Extra = nil
	if r.allows(b, a) {
		t.Fatal("filter widened authorization")
	}
}

func TestEndpointParameterRejectionSkipsOtherCredentialsButNotOtherRoutes(t *testing.T) {
	iface := protocol.Interface{Protocol: "responses", Operation: "generate", Transport: "http"}
	endpoints := []execution.Endpoint{{Interface: iface, MeterScheme: "tokens", MeterVersion: 1, Capabilities: protocol.Capabilities{MaxOutputTokens: 128}}}
	d, err := routingbundle.NewDiscovery(map[string]execution.Description{"openai": {
		ContractVersion: 1, MeterSchemes: []metering.Scheme{{ID: "tokens", Version: 1, Dimensions: []string{"input"}}},
		Templates: []execution.Template{{ID: "oauth", AccountType: "oauth", Interfaces: endpoints}, {ID: "api_key", AccountType: "apikey", Interfaces: endpoints}},
	}})
	if err != nil {
		t.Fatal(err)
	}
	const model = "gpt-6.2-sol"
	price := routingbundle.Price{Currency: "USD", Scheme: "tokens", Version: 1, Rates: []pricing.Rate{{Dimension: "input", Amount: "1", Per: "1"}}}
	catalog := routingbundle.Catalog{ID: 3, Models: []routingbundle.Model{{Key: model, Enabled: true, Pricing: price}}, Requests: []routingbundle.RequestModel{{Key: model, Models: []string{model}}}, Channels: []routingbundle.Channel{
		{Key: "codex", Platform: "openai", ExecutionTemplate: "oauth", Enabled: true},
		{Key: "api", Platform: "openai", ExecutionTemplate: "api_key", Enabled: true},
		{Key: "custom", Platform: "openai", ExecutionTemplate: "oauth", Enabled: true, EndpointConfig: json.RawMessage(`{"endpoint":"https://example.test/responses"}`)},
	}}
	for _, ch := range catalog.Channels {
		catalog.Targets = append(catalog.Targets, routingbundle.Target{Key: ch.Key, Channel: ch.Key, Model: model, UpstreamModel: model, Enabled: true})
	}
	snapshot, err := routingbundle.Compile(catalog, d)
	if err != nil {
		t.Fatal(err)
	}
	plan, err := snapshot.Resolve(routingbundle.Request{Method: "POST", Path: "/v1/responses", Model: model, Protocol: iface.Protocol, Operation: iface.Operation})
	if err != nil || len(plan.Candidates) != 3 {
		t.Fatal(err)
	}
	g := &ent.Group{ID: 19}
	for i, kind := range []string{"oauth", "oauth", "oauth", "apikey"} {
		g.Edges.Accounts = append(g.Edges.Accounts, &ent.Account{ID: i + 1, Platform: "openai", Type: kind, State: "active", SchedulingWeight: 100})
	}
	restore := routegraph.SetSnapshotForTesting([]*ent.Group{g})
	defer restore()
	limit := int64(32)
	r := NativeResolver{Interface: iface, Requirements: &protocol.Requirements{MaxOutputTokens: &limit}}
	check := func(want ...int) {
		t.Helper()
		for i, b := range plan.Candidates {
			accounts, _ := r.EligibleAccounts(routegraph.Group(19), b)
			if len(accounts) != want[i] {
				t.Fatalf("%s: got %d accounts, want %d", b.ChannelKey, len(accounts), want[i])
			}
		}
	}
	check(3, 1, 3)
	req := execution.Request{Interface: iface, Account: execution.Account{Platform: "openai", Type: "oauth", ID: "1"}}
	r.Observe(req, execution.Result{Status: execution.Failed, Evidence: execution.NotSent, Failure: &execution.Failure{Class: execution.Unsupported, Scope: "endpoint_parameter"}})
	check(0, 1, 3)
	r = NativeResolver{Interface: iface, Requirements: &protocol.Requirements{MaxOutputTokens: &limit}}
	check(3, 1, 3)
	limit = 129
	check(0, 0, 0)
	if r.BridgeError == nil {
		t.Fatal("model ceiling reported as empty credential pool")
	}
}

func TestGroupLimitsUsesExecutionModelAndLiveMembership(t *testing.T) {
	a := &ent.Account{ID: 1, Platform: "claude", Type: "apikey", ModelPolicy: modelpolicy.Policy{Deny: []string{"blocked"}}}
	g := &ent.Group{ID: 1, Platform: "openai", Edges: ent.GroupEdges{Accounts: []*ent.Account{a}}}
	restore := routegraph.SetSnapshotForTesting([]*ent.Group{g})
	defer restore()
	lookup := (&NativeResolver{GroupID: 1, Scheduler: scheduler.NewScheduler(nil, nil)}).Limits
	request := execution.Request{Account: execution.Account{ID: "1", Platform: "claude", Type: "apikey"}, Model: "blocked"}
	if _, err := lookup(context.Background(), request); err == nil {
		t.Fatal("account model policy bypassed")
	}
	request.Account.ID = "2"
	request.Model = "allowed"
	if _, err := lookup(context.Background(), request); err == nil {
		t.Fatal("nonmember allowed")
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := lookup(ctx, request); err == nil {
		t.Fatal("canceled attempt allowed")
	}
}
