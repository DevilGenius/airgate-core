package attempt

import (
	"context"
	"errors"
	"fmt"
	"testing"

	"github.com/redis/go-redis/v9"

	"github.com/DevilGenius/airgate-core/ent"
	"github.com/DevilGenius/airgate-core/internal/modelpolicy"
	"github.com/DevilGenius/airgate-core/internal/pricing"
	"github.com/DevilGenius/airgate-core/internal/routegraph"
	"github.com/DevilGenius/airgate-core/internal/routingbundle"
	"github.com/DevilGenius/airgate-core/internal/scheduler"
	"github.com/DevilGenius/airgate-sdk/execution"
	"github.com/DevilGenius/airgate-sdk/metering"
	"github.com/DevilGenius/airgate-sdk/protocol"
)

// Exercise production Redis key construction and decoding without timing the
// network or contacting an external server. No loads or cooldowns are active.
type emptyRoutingRedis struct{}

func (emptyRoutingRedis) DialHook(next redis.DialHook) redis.DialHook { return next }
func (emptyRoutingRedis) ProcessPipelineHook(next redis.ProcessPipelineHook) redis.ProcessPipelineHook {
	return next
}
func (emptyRoutingRedis) ProcessHook(redis.ProcessHook) redis.ProcessHook {
	return func(_ context.Context, cmd redis.Cmder) error {
		if cmd.Name() != "mget" {
			return fmt.Errorf("unexpected command %s", cmd.Name())
		}
		cmd.(*redis.SliceCmd).SetVal(make([]any, len(cmd.Args())-1))
		return nil
	}
}

func localRoutingFixture(tb testing.TB, count int, sparse bool) (*routingbundle.Snapshot, routingbundle.Request, *NativeResolver) {
	return routingLayerFixture(tb, count, sparse, 1)
}

func routingLayerFixture(tb testing.TB, count int, sparse bool, depth int) (*routingbundle.Snapshot, routingbundle.Request, *NativeResolver) {
	tb.Helper()
	const model = "qwen3.8-flash-next"
	const alias = "gpt-6.2-sol"
	iface := protocol.Interface{Protocol: "responses", Operation: "generate", Transport: "http"}
	d, err := routingbundle.NewDiscovery(map[string]execution.Description{"openai": {
		ContractVersion: execution.ContractVersion, MeterSchemes: []metering.Scheme{{ID: "tokens", Version: 1, Dimensions: []string{"input"}}},
		Templates: []execution.Template{{ID: "api_key", AccountType: "apikey", Interfaces: []execution.Endpoint{{Interface: iface, MeterScheme: "tokens", MeterVersion: 1, Capabilities: protocol.Capabilities{Features: []string{"reasoning"}}}}}},
	}})
	if err != nil {
		tb.Fatal(err)
	}
	price := routingbundle.Price{Currency: "USD", Scheme: "tokens", Version: 1, Rates: []pricing.Rate{{Dimension: "input", Amount: "1", Per: "1"}}}
	layers := make([]routingbundle.RouteLayer, depth)
	for i := range layers {
		pool := "default"
		if i > 0 {
			pool = fmt.Sprintf("backup-%d", i)
		}
		layers[i] = routingbundle.RouteLayer{MaxAttempts: 3, Routes: []routingbundle.Route{{Key: fmt.Sprintf("line-%d", i+1), Platform: "openai", ExecutionTemplate: "api_key", Pool: pool, Model: model}}}
	}
	snap, err := routingbundle.Compile(routingbundle.Catalog{
		ID:       4,
		Models:   []routingbundle.Model{{Key: alias, Enabled: true, Pricing: price}, {Key: model, Enabled: true, Pricing: price}},
		Requests: []routingbundle.RequestModel{{Key: alias, Layers: layers}},
	}, d)
	if err != nil {
		tb.Fatal(err)
	}
	g := &ent.Group{ID: 19}
	for i := range count {
		allow := "qwen*"
		if sparse && i%32 != 0 {
			allow = "other-*"
		}
		g.Edges.Accounts = append(g.Edges.Accounts, &ent.Account{
			ID: i + 656, Platform: "openai", Type: "apikey", State: "active", MaxConcurrency: 5,
			Credentials: map[string]string{"base_url": "http://local.example"},
			ModelPolicy: modelpolicy.Policy{Allow: []string{allow}, Deny: []string{"gpt-image*"}},
		})
	}
	tb.Cleanup(routegraph.SetSnapshotForTesting([]*ent.Group{g}))
	rdb := redis.NewClient(&redis.Options{Addr: "127.0.0.1:1"})
	rdb.AddHook(emptyRoutingRedis{})
	tb.Cleanup(func() { _ = rdb.Close() })
	req := routingbundle.Request{Model: alias, Method: "POST", Path: "/v1/responses", Protocol: iface.Protocol, Operation: iface.Operation}
	return snap, req, &NativeResolver{GroupID: g.ID, Scheduler: scheduler.NewScheduler(nil, rdb), Interface: iface, Requirements: &protocol.Requirements{}}
}

// This measures the in-memory part of a no-upstream failure, not HTTP,
// authentication, distributed admission or the durable execution journal.
func BenchmarkNativeNoCandidate(b *testing.B) {
	snap, req, resolver := localRoutingFixture(b, 0, false)
	resolver.AdapterVersion = "v1"
	b.ReportAllocs()
	for b.Loop() {
		plan, err := snap.ResolveFirst(req)
		if err != nil {
			b.Fatal(err)
		}
		if _, err := resolver.Select(b.Context(), plan.Candidates, nil); !errors.Is(err, ErrNoCandidate) {
			b.Fatalf("selection: %v", err)
		}
	}
}

// Resolve the alias and interface, authorize the model, apply dynamic filters,
// and select a group member by priority and load. Excludes admission, conversion and execution.
func BenchmarkNativeRouting(b *testing.B) {
	for _, tc := range []struct {
		count  int
		sparse bool
		depth  int
	}{{1, false, 1}, {1, false, 32}, {32, false, 1}, {512, false, 1}, {512, true, 1}} {
		b.Run(fmt.Sprintf("accounts=%d/sparse=%t/layers=%d", tc.count, tc.sparse, tc.depth), func(b *testing.B) {
			snap, req, r := routingLayerFixture(b, tc.count, tc.sparse, tc.depth)
			b.ReportAllocs()
			for b.Loop() {
				plan, err := snap.ResolveFirst(req)
				if err != nil {
					b.Fatal(err)
				}
				binding := plan.Candidates[0]
				accounts, _ := r.EligibleAccounts(routegraph.Group(r.GroupID), binding)
				choice, err := r.Scheduler.SelectRoutingPool(b.Context(), []scheduler.RoutingPool{{Accounts: accounts, Model: binding.UpstreamModel}})
				if err != nil || choice.Account == nil {
					b.Fatal(err)
				}
			}
		})
	}
}
