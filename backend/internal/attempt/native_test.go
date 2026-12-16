package attempt

import (
	"bytes"
	"context"
	"errors"
	"testing"
	"time"

	"github.com/DevilGenius/airgate-core/ent"
	"github.com/DevilGenius/airgate-core/internal/billing"
	"github.com/DevilGenius/airgate-core/internal/modelpolicy"
	"github.com/DevilGenius/airgate-core/internal/pricing"
	"github.com/DevilGenius/airgate-core/internal/routegraph"
	"github.com/DevilGenius/airgate-core/internal/routingbundle"
	"github.com/DevilGenius/airgate-core/internal/scheduler"
	"github.com/DevilGenius/airgate-sdk/execution"
	"github.com/DevilGenius/airgate-sdk/metering"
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

func TestCognitionRequiresAnExplicitPassingResult(t *testing.T) {
	r := NativeResolver{}
	b := &routingbundle.Binding{RequireCognitionPassed: true}
	for _, extra := range []map[string]any{nil, {"cognition_degraded": true}, {"cognition_degraded": "false"}} {
		if r.allows(b, &ent.Account{Extra: extra}) {
			t.Fatal("accepted unqualified credential", extra)
		}
	}
	if !r.allows(b, &ent.Account{Extra: map[string]any{"cognition_degraded": false}}) {
		t.Fatal("rejected passing result")
	}
	if !r.allows(&routingbundle.Binding{}, &ent.Account{}) {
		t.Fatal("unrestricted route required a cognition result")
	}
}

func TestQualityFilterUsesOnlyValidSamplesAndCannotBypassCognition(t *testing.T) {
	r := NativeResolver{GroupID: 7, Scheduler: scheduler.NewScheduler(nil, nil)}
	b := &routingbundle.Binding{UpstreamModel: "M", MinSuccessRate: 0.9, RequireCognitionPassed: true}
	a := &ent.Account{ID: 1, Extra: map[string]any{"cognition_degraded": false}}
	req := execution.Request{Model: "m", Account: execution.Account{ID: "1"}}
	if !r.allows(b, a) {
		t.Fatal("cold start rejected")
	}
	for range 8 {
		r.Observe(t.Context(), req, execution.Result{Status: execution.Completed, Evidence: execution.Executed})
	}
	failure := execution.Result{Status: execution.Failed, Evidence: execution.PossiblyExecuted, Failure: &execution.Failure{Class: execution.Transient}}
	r.Observe(t.Context(), req, failure)
	r.Observe(t.Context(), req, execution.Result{Status: execution.Failed, Evidence: execution.Rejected, Failure: &execution.Failure{Class: execution.InvalidRequest}})
	if !r.allows(b, a) {
		t.Fatal("client error counted")
	}
	r.Observe(t.Context(), req, failure)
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
	rule := execution.BaseURLRule{Default: "https://provider.test", OptionalSuffix: "/v1"}
	endpoints := []execution.Endpoint{{Interface: iface, BaseURLRule: rule, MeterScheme: "tokens", MeterVersion: 1, Capabilities: protocol.Capabilities{MaxOutputTokens: 128}}}
	d, err := routingbundle.NewDiscovery(map[string]execution.Description{"openai": {
		ContractVersion: execution.ContractVersion, MeterSchemes: []metering.Scheme{{ID: "tokens", Version: 1, Dimensions: []string{"input"}}},
		Templates: []execution.Template{{ID: "oauth", AccountType: "oauth", Interfaces: endpoints}, {ID: "api_key", AccountType: "apikey", Interfaces: endpoints}},
	}})
	if err != nil {
		t.Fatal(err)
	}
	const model = "gpt-6.2-sol"
	price := routingbundle.Price{Currency: "USD", Scheme: "tokens", Version: 1, Rates: []pricing.Rate{{Dimension: "input", Amount: "1", Per: "1"}}}
	catalog := routingbundle.Catalog{ID: 3, Models: []routingbundle.Model{{Key: model, Enabled: true, Pricing: price}}, Requests: []routingbundle.RequestModel{{Key: model, Layers: []routingbundle.RouteLayer{{MaxAttempts: 3, Routes: []routingbundle.Route{
		{Key: "codex", Platform: "openai", ExecutionTemplate: "oauth", Pool: "default", Model: model, UpstreamModel: model},
		{Key: "api", Platform: "openai", ExecutionTemplate: "api_key", Pool: "default", Model: model, UpstreamModel: model},
	}}}}}}
	snapshot, err := routingbundle.Compile(catalog, d)
	if err != nil {
		t.Fatal(err)
	}
	plan, err := snapshot.Resolve(routingbundle.Request{Method: "POST", Path: "/v1/responses", Model: model, Protocol: iface.Protocol, Operation: iface.Operation})
	if err != nil || len(plan.Candidates) != 2 {
		t.Fatal(err)
	}
	g := &ent.Group{ID: 19}
	for i, kind := range []string{"oauth", "oauth", "oauth", "apikey"} {
		g.Edges.Accounts = append(g.Edges.Accounts, &ent.Account{ID: i + 1, Platform: "openai", Type: kind, State: "active"})
	}
	g.Edges.Accounts[1].Credentials = map[string]string{"base_url": "https://provider.test/v1/"}
	g.Edges.Accounts[2].Credentials = map[string]string{"base_url": "https://oauth-relay.test"}
	g.Edges.Accounts = append(g.Edges.Accounts, &ent.Account{ID: 5, Platform: "openai", Type: "apikey", State: "active", Credentials: map[string]string{"base_url": "https://relay.test"}})
	restore := routegraph.SetSnapshotForTesting([]*ent.Group{g})
	defer restore()
	limit := int64(32)
	r := NativeResolver{Interface: iface, selectedRule: rule, Requirements: &protocol.Requirements{MaxOutputTokens: &limit}}
	check := func(want ...int) {
		t.Helper()
		for i, b := range plan.Candidates {
			accounts, _ := r.EligibleAccounts(routegraph.Group(19), b)
			if len(accounts) == 1 && b.RouteID == "api" && accounts[0].ID != 4 {
				t.Fatal("relay failure affected the wrong account", accounts[0].ID)
			}
			if len(accounts) != want[i] {
				t.Fatalf("%s: got %d accounts, want %d", b.RouteID, len(accounts), want[i])
			}
		}
	}
	check(3, 2)
	failure := execution.Result{Status: execution.Failed, Evidence: execution.NotSent, Failure: &execution.Failure{Class: execution.Unsupported, Scope: execution.ScopeEndpointParameter}}
	r.Observe(t.Context(), execution.Request{Interface: iface, Account: execution.Account{Platform: "openai", Type: "oauth", ID: "1"}}, failure)
	check(1, 2)
	r.Observe(t.Context(), execution.Request{Interface: iface, Account: execution.Account{Platform: "openai", Type: "apikey", ID: "5", Credentials: map[string]string{"base_url": "https://relay.test/v1/"}}}, failure)
	check(1, 1)
	r = NativeResolver{Interface: iface, Requirements: &protocol.Requirements{MaxOutputTokens: &limit}}
	check(3, 2)
	limit = 129
	check(0, 0)
	if r.BridgeError == nil {
		t.Fatal("model ceiling reported as empty credential pool")
	}
}

func TestCandidateEffortNeverLeaksAcrossRetries(t *testing.T) {
	const original = `{"model":"gpt-6.2-sol","input":"hi","reasoning":{"effort":"xhigh","summary":"auto"},"include":["reasoning.encrypted_content"],"prompt_cache_key":"session"}`
	r := NativeResolver{Interface: protocol.Interface{Protocol: "responses"}, Input: protocol.RawRequest{Body: []byte(original), Headers: map[string]string{"test": "kept"}}, InputEffort: "xhigh", Requirements: &protocol.Requirements{}}
	for _, id := range []protocol.ID{"responses", "chat", "messages"} {
		endpoint := execution.Endpoint{Interface: protocol.Interface{Protocol: id}}
		for _, effort := range []string{"high", "medium", "low", "high", "xhigh"} {
			if id == "messages" && effort == "xhigh" {
				continue
			}
			prepared := r.inputFor(endpoint, effort)
			if prepared.err != nil || !bytes.Contains(prepared.raw.Body, []byte(`"`+effort+`"`)) || string(r.Input.Body) != original {
				t.Fatal(id, effort, string(prepared.raw.Body), prepared.err)
			}
			for _, field := range []string{`"reasoning.encrypted_content"`, `"summary"`} {
				if bytes.Contains(prepared.raw.Body, []byte(field)) != (id == "responses") {
					t.Fatalf("unexpected %s after conversion to %s: %s", field, id, prepared.raw.Body)
				}
			}
			if bytes.Contains(prepared.raw.Body, []byte(`"prompt_cache_key"`)) != (id == "responses" || id == "chat") {
				t.Fatalf("unexpected prompt_cache_key after conversion to %s: %s", id, prepared.raw.Body)
			}
			if id == "responses" && prepared.raw.Headers["test"] != "kept" {
				t.Fatal("lost native header")
			}
			if id == "responses" && effort == "xhigh" && &prepared.raw.Body[0] != &r.Input.Body[0] {
				t.Fatal("unchanged native payload was copied")
			}
		}
	}
	if len(r.prepared) != 3 {
		t.Fatal("expected one retained body per protocol")
	}
	summary := newUsageSummary(billing.RequestRecord{}, UsageContext{Effort: "xhigh"}, time.Time{})
	summary.identify(AttemptRecord{Effort: "high"})
	if summary.record.ReasoningEffort != "high" || summary.record.UsageMetadata["routing.requested_effort"] != "xhigh" {
		t.Fatal(summary.record)
	}
}

func TestMappedLocalModelAcceptsEffortWithoutRegisteredCeilings(t *testing.T) {
	snap, req, r := localRoutingFixture(t, 1, false)
	for _, effort := range []string{"none", "high", "xhigh"} {
		req.Effort = effort
		plan, err := snap.Resolve(req)
		if err != nil || len(plan.Candidates) != 1 {
			t.Fatalf("%q: %v", effort, err)
		}
		binding := plan.Candidates[0]
		accounts, endpoint := r.EligibleAccounts(routegraph.Group(r.GroupID), binding)
		if binding.UpstreamModel != "qwen3.8-flash-next" || binding.Effort != effort || endpoint.Protocol != "responses" || len(accounts) != 1 || accounts[0].ID != 656 {
			t.Fatalf("lost local mapping for effort %q", effort)
		}
	}
}

func TestRoutingAuthorizationCacheNeverRetainsRequestFilters(t *testing.T) {
	snap, req, r := localRoutingFixture(t, 3, false)
	plan, err := snap.Resolve(req)
	if err != nil {
		t.Fatal(err)
	}
	group := routegraph.Group(r.GroupID)
	binding := &plan.Candidates[0]
	r.Filter = func(f UpstreamFacts) bool { return f.AccountID != 657 }
	accounts, _ := r.eligibleAccounts(group, binding, map[int]bool{656: true})
	if len(accounts) != 1 || accounts[0].ID != 658 {
		t.Fatal("request-local exclusions lost", accounts)
	}
	r.Filter = nil
	accounts, _ = r.eligibleAccounts(group, binding, nil)
	if len(accounts) != 3 || accounts[0].ID != 656 || accounts[1].ID != 657 || accounts[2].ID != 658 {
		t.Fatal("request-local filter corrupted the shared pool", accounts)
	}
}

func TestGroupLimitsUsesExecutionModelAndLiveMembership(t *testing.T) {
	a := &ent.Account{ID: 1, Platform: "claude", Type: "apikey", ModelPolicy: modelpolicy.Policy{Deny: []string{"blocked"}}}
	g := &ent.Group{ID: 1, Edges: ent.GroupEdges{Accounts: []*ent.Account{a}}}
	restore := routegraph.SetSnapshotForTesting([]*ent.Group{g})
	defer restore()
	resolver := &NativeResolver{GroupID: 1, Scheduler: scheduler.NewScheduler(nil, nil), selectedBinding: routingbundle.Binding{Pool: "default"}}
	lookup := resolver.Limits
	request := execution.Request{Account: execution.Account{ID: "1", Platform: "claude", Type: "apikey"}, Model: "blocked"}
	if _, err := lookup(context.Background(), request); err == nil {
		t.Fatal("account model policy bypassed")
	}
	request.Model = "allowed"
	resolver.selectedBinding.Pool = "other"
	if _, err := lookup(t.Context(), request); !errors.Is(err, ErrNoCandidate) {
		t.Fatal("moved pool was not rejected before admission", err)
	}
	resolver.selectedBinding.Pool = "default"
	request.Account.ID = "2"
	if _, err := lookup(context.Background(), request); err == nil {
		t.Fatal("nonmember allowed")
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := lookup(ctx, request); err == nil {
		t.Fatal("canceled attempt allowed")
	}
}
