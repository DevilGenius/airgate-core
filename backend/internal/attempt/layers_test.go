package attempt

import (
	"testing"

	"github.com/DevilGenius/airgate-core/internal/pricing"
	"github.com/DevilGenius/airgate-core/internal/routingbundle"
	"github.com/DevilGenius/airgate-sdk/execution"
)

// The first pool always has more fresh accounts. A per-layer budget, not
// credential exhaustion, must be what makes the second and third layers run.
func TestOrderedPoolsReachAlternateModel(t *testing.T) {
	const astra, sol = "gpt-6.2-astra", "gpt-6.2-sol"
	price := routingbundle.Price{Currency: "USD", Scheme: "test", Version: 1, Rates: []pricing.Rate{{Dimension: "input", Amount: "1", Per: "1"}}}
	c := routingbundle.Catalog{ID: 4, Models: []routingbundle.Model{{Key: astra, Enabled: true, Pricing: price}, {Key: sol, Enabled: true, Pricing: price}}, Requests: []routingbundle.RequestModel{{Key: astra}}}
	pools := []string{"oauth", "api-1", "api-2"}
	for i, pool := range pools {
		route := routingbundle.Route{Pool: pool, ExecutionTemplate: "api_key", Model: astra, Platform: "test", Protocol: "test-protocol"}
		if i == 0 {
			route.ExecutionTemplate = "oauth"
		}
		if i == 2 {
			route.Model = sol
		}
		c.Requests[0].Layers = append(c.Requests[0].Layers, routingbundle.RouteLayer{MaxAttempts: 1, Routes: []routingbundle.Route{route}})
	}
	snap, err := routingbundle.Compile(c, runnerValidation{})
	if err != nil {
		t.Fatal(err)
	}
	plan, err := snap.ResolveFirst(routingbundle.Request{Model: astra})
	if err != nil || len(plan.Candidates) != 1 {
		t.Fatal(plan, err)
	}
	for _, budget := range []int{3, 2} {
		provider := &runnerProvider{run: func(r execution.Request) execution.Result {
			if r.Model != sol {
				return execution.HTTPFailure(429, nil)
			}
			return execution.Result{Status: execution.Completed, Evidence: execution.Executed, Usage: runnerUsage()}
		}}
		runner, j, resolver, _, req := runnerFixture(t, provider)
		for _, id := range []string{"1", "2", "3"} {
			resolver.accounts = append(resolver.accounts, execution.Account{ID: id, Type: "oauth", Credentials: map[string]string{"plan_type": "team"}})
		}
		req.MaxAttempts = budget
		_, err = runner.Run(t.Context(), plan, req, fakeSink{}, nil)
		if (err == nil) != (budget == 3) || len(j.records) != budget || resolver.calls != budget {
			t.Fatalf("budget=%d attempts=%+v calls=%d: %v", budget, j.records, resolver.calls, err)
		}
		for i, record := range j.records {
			if record.Layer != i || record.Pool != pools[i] || record.RouteID == "" || record.RequestedModel != astra {
				t.Fatal(record)
			}
		}
		if budget == 3 && (j.costs[2].Charge.PriceKey != "model:"+astra || j.costs[2].Actual.PriceKey != "model:"+sol) {
			t.Fatal(j.costs[2])
		}
	}
}
