package attempt_test

import (
	"context"
	"encoding/json/v2"
	"errors"
	"math/big"
	"strconv"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/DevilGenius/airgate-core/ent/account"
	"github.com/DevilGenius/airgate-core/internal/attempt"
	"github.com/DevilGenius/airgate-core/internal/billing"
	keyStore "github.com/DevilGenius/airgate-core/internal/infra/store"
	catalogstore "github.com/DevilGenius/airgate-core/internal/infra/store/catalog"
	"github.com/DevilGenius/airgate-core/internal/infra/store/ledger"
	"github.com/DevilGenius/airgate-core/internal/pricing"
	"github.com/DevilGenius/airgate-core/internal/routingbundle"
	"github.com/DevilGenius/airgate-core/internal/scheduler"
	"github.com/DevilGenius/airgate-core/internal/testdb/postgres"
	"github.com/DevilGenius/airgate-sdk/execution"
	"github.com/DevilGenius/airgate-sdk/metering"
	"github.com/DevilGenius/airgate-sdk/protocol"
	"github.com/DevilGenius/airgate-sdk/protocol/generation"
)

// Separate from the routing publication fixture: this exercises PostgreSQL row
// locks, the existing usage schema, CTE rollups and exact decimal debits.
func TestPostgresRoutingUsage(t *testing.T) {
	db, client := postgres.Open(t, "AIRGATE_USAGE_EPHEMERAL_DSN", "airgate_usage_test", nil)
	ctx := t.Context()
	// Deliberately use different IDs for every principal to catch FK mixups.
	if _, err := db.Exec(`SELECT setval(pg_get_serial_sequence('groups','id'),19,false),
 setval(pg_get_serial_sequence('api_keys','id'),3,false),setval(pg_get_serial_sequence('accounts','id'),656,false),
 setval(pg_get_serial_sequence('routing_bundles','id'),4,false)`); err != nil {
		t.Fatal(err)
	}
	user := client.User.Create().SetEmail("owner@test.invalid").SetPasswordHash("hash").SetBalance(10).SaveX(ctx)
	client.User.Create().SetEmail("other@test.invalid").SetPasswordHash("hash").SaveX(ctx)
	group := client.Group.Create().SetName("private").SetIsExclusive(true).SaveX(ctx)
	client.Group.Create().SetName("other").SaveX(ctx)
	client.Account.Create().SetName("primary").SetPlatform("openai").SetType("apikey").AddGroups(group).SaveX(ctx)
	client.APIKey.Create().SetName("test").SetKeyHash("hash").SetUser(user).SetGroup(group).SaveX(ctx)
	t.Run("credential feedback", func(t *testing.T) {
		a := client.Account.Create().SetName("feedback").SetPlatform("openai").SetType("apikey").SaveX(ctx)
		r := attempt.NativeResolver{Scheduler: scheduler.NewScheduler(client, nil)}
		req := execution.Request{Account: execution.Account{ID: strconv.Itoa(a.ID), Platform: a.Platform, Type: a.Type}, Model: "wire"}
		r.Observe(ctx, req, execution.HTTPFailure(502, nil))
		if first := client.Account.GetX(ctx, a.ID); first.State != account.StateActive || first.StateUntil != nil || first.ErrorMsg == "" {
			t.Fatal(first.State, first.StateUntil, first.ErrorMsg)
		}
		r.Observe(ctx, req, execution.HTTPFailure(503, nil))
		if next := client.Account.GetX(ctx, a.ID); next.State != account.StateDegraded || next.StateUntil == nil || !next.StateUntil.After(time.Now()) {
			t.Fatal(next.State, next.StateUntil)
		}
		if err := r.Scheduler.CheckAuthorizedAccount(ctx, a, req.Model, false); !errors.Is(err, scheduler.ErrNoAvailableAccount) {
			t.Fatal("stale snapshot accepted degraded credential", err)
		}
	})
	store := ledger.New(db)
	j := attempt.DurableJournal{Store: store, LogContext: attempt.UsageContext{Endpoint: "/v1/responses", Stream: true, Effort: "high"}}
	review := billing.Reconciliation{Store: store}
	scheme := metering.Scheme{ID: "openai.api.tokens", Version: 1, Dimensions: metering.TokenDimensions(), Attributes: map[string]metering.Attribute{"service_tier": {Values: []string{"priority", "default"}, Default: new("default")}}, Observations: []string{"reasoning_tokens"}}
	const upstream = "qwen3.8-flash-next"
	sale := routingbundle.Price{Currency: "USD", Scheme: scheme.ID, Version: 1}
	base := sale
	for dim, amount := range map[string]string{"input": "2", "output": "10", "cache_read": "0.1", "cache_write": "2.5"} {
		base.Rates = append(base.Rates, pricing.Rate{Dimension: dim, Amount: "1", Per: "1000000"})
		sale.Rates = append(sale.Rates, pricing.Rate{Dimension: dim, Amount: amount, Per: "1000000", When: map[string]string{"service_tier": "default"}}, pricing.Rate{Dimension: dim, Amount: "20", Per: "1000000", When: map[string]string{"service_tier": "priority"}})
	}
	endpoint := execution.Endpoint{Interface: protocol.Interface{Protocol: "responses", Operation: "generate", Transport: "http"}, HTTPPaths: []string{"/v1/responses"}, MeterScheme: scheme.ID, MeterVersion: 1}
	discovery, err := routingbundle.NewDiscovery(map[string]execution.Description{"openai": {MeterSchemes: []metering.Scheme{scheme}, Templates: []execution.Template{{ID: "api_key", AccountType: "apikey", Interfaces: []execution.Endpoint{endpoint}}}}})
	if err != nil {
		t.Fatal(err)
	}
	catalog := routingbundle.Catalog{
		Models:   []routingbundle.Model{{Key: "gpt-6.2-sol", Enabled: true, Pricing: sale}, {Key: upstream, Enabled: true, Pricing: base}},
		Requests: []routingbundle.RequestModel{{Key: "gpt-6.2-sol", Layers: []routingbundle.RouteLayer{{MaxAttempts: 3, Routes: []routingbundle.Route{{Key: "line-1", Pool: "default", Model: upstream, Platform: "openai", ExecutionTemplate: "api_key", UpstreamModel: upstream}}}}}},
	}
	raw, err := json.Marshal(catalog)
	if err != nil {
		t.Fatal(err)
	}
	repo := catalogstore.New(db)
	catalog.ID, err = repo.CreateDraft(ctx, nil, "usage", raw, "test")
	if err != nil {
		t.Fatal(err)
	}
	pub := routingbundle.Publisher{Store: repo, Validation: discovery}
	if _, err = pub.PublishDraft(ctx, repo, catalog.ID, 1, uuid.NewString()); err != nil {
		t.Fatal(err)
	}
	shot, err := routingbundle.Compile(catalog, discovery)
	if err != nil {
		t.Fatal(err)
	}
	plan, err := shot.Resolve(routingbundle.Request{Model: "gpt-6.2-sol"})
	if err != nil {
		t.Fatal(err)
	}
	usage := &metering.Measurement{Scheme: scheme.ID, Version: 1, Complete: true, Items: []metering.Item{{Dimensions: map[string]string{"input": "2645", "output": "89", "cache_read": "0", "cache_write": "0"}, Attributes: map[string]string{"reasoning_tokens": "50"}}}}
	priced, err := plan.Calculate(0, *usage)
	if err != nil {
		t.Fatal(err)
	}
	root := billing.RequestRecord{BundleID: 4, GroupID: 19, UserID: 1, APIKeyID: 3, RequestedModel: plan.RequestedModel, ChargePriceKey: plan.ChargePriceKey(), SellRate: "0", Policy: plan.Policy}
	cost := &priced
	begin := func(id string, u *metering.Measurement, c *routingbundle.BaseCost) []string {
		t.Helper()
		root.RequestID = id
		if err := j.BeginRequest(ctx, root); err != nil {
			t.Fatal(err)
		}
		a := attempt.AttemptRecord{GroupID: root.GroupID, RequestID: id, AttemptID: id + "-1", BundleID: root.BundleID, RouteID: cost.RouteID, Platform: "openai", RequestedModel: root.RequestedModel, ExecutionModel: upstream, EffectiveModel: upstream, AccountID: "656", Interface: endpoint.Interface}
		if err := j.Begin(ctx, a); err != nil {
			t.Fatal(err)
		}
		if id == "charged" {
			snapshot := execution.Snapshot{Usage: u, Completed: true}
			if err := j.Checkpoint(ctx, a, snapshot); err != nil {
				t.Fatal(err)
			}
			var safe bool
			if err := db.QueryRow(`SELECT state='started' AND completion_digest IS NULL AND base_cost IS NULL
 AND outcome->'usage'->'items'->0->'dimensions'->>'input'='2645' FROM routing_execution_attempts WHERE attempt_id=$1`, a.AttemptID).Scan(&safe); err != nil || !safe {
				t.Fatal("checkpoint must survive without settlement", err)
			}
			if err := j.Finish(ctx, a, execution.Result{}, nil, errors.New("lost terminal")); !errors.Is(err, attempt.ErrJournalConflict) {
				t.Fatal("empty finish overwrote a checkpoint", err)
			}
		}
		if err := j.Finish(ctx, a, execution.Result{Status: execution.Completed, Evidence: execution.Executed, Timing: execution.Timing{WSDialMs: 11, FirstEventMs: 22, FirstTokenMs: 33}, Usage: u}, c, nil); err != nil {
			t.Fatal(err)
		}
		if id == "charged" {
			if err := j.Checkpoint(ctx, a, execution.Snapshot{Usage: u}); !errors.Is(err, attempt.ErrJournalConflict) {
				t.Fatal("late checkpoint overwrote completion", err)
			}
		}
		return []string{a.AttemptID}
	}
	stale := root
	stale.RequestID, stale.GroupID = "stale-group", 20
	if err := j.BeginRequest(ctx, stale); !errors.Is(err, attempt.ErrJournalConflict) {
		t.Fatal("key authorized an unrelated group", err)
	}
	ids := begin("charged", usage, cost)
	results := make(chan error, 8)
	for range 8 {
		go func() { results <- j.FinishRequest(ctx, root, ids, true, nil) }()
	}
	for range 8 {
		if err := <-results; err != nil {
			t.Fatal(err)
		}
	}
	assertStored := func(t *testing.T, query string) {
		t.Helper()
		var ok bool
		if err := db.QueryRow(query).Scan(&ok); err != nil || !ok {
			t.Fatal(query, err)
		}
	}
	assert := func(query string) { t.Helper(); assertStored(t, query) }
	assert(`SELECT count(*)=1 AND min(input_tokens)=2645 AND min(output_tokens)=89 AND min(reasoning_output_tokens)=50 AND min(input_price)=2 AND min(input_cost)=0.00529 AND min(actual_cost)=0.00618 AND min(billed_cost)=0 AND min(account_cost)=0.002734 FROM usage_logs`)
	assert(`SELECT base_cost->'charge'->>'price_key'='model:gpt-6.2-sol' AND base_cost->'actual'->>'price_key'='model:qwen3.8-flash-next' FROM routing_execution_attempts WHERE request_id='charged'`)
	assert(`SELECT balance=9.99382 FROM users WHERE id=1`)
	assert(`SELECT usage_metadata->>'routing.bundle_version_id'='4' AND usage_metadata->>'routing.route_id'='line-1' AND usage_metadata->>'routing.charge_price_key'='model:gpt-6.2-sol' AND usage_metadata->>'routing.actual_price_key'='model:qwen3.8-flash-next' AND usage_metadata->>'routing.protocol'='responses' FROM usage_logs WHERE billing_event_id='routing:charged'`)
	assert(`SELECT ws_dial_ms=11 AND first_event_ms=22 AND first_token_ms=33 FROM usage_logs WHERE billing_event_id='routing:charged'`)
	assert(`SELECT first_event_requests=1 AND first_token_requests=1 AND first_event_ms=22 AND first_token_ms=33 FROM usage_hourly_rollups`)
	assert(`SELECT outcome->'timing'->>'ws_dial_ms'='11' AND outcome->'timing'->>'first_event_ms'='22' FROM routing_execution_attempts WHERE request_id='charged'`)
	assert(`SELECT used_quota=0 AND used_quota_actual=0.00618 FROM api_keys`)
	assert(`SELECT model='qwen3.8-flash-next' AND account_usage_logs=656 AND stream AND endpoint='/v1/responses' AND usage_metadata->>'routing.billing_state'='settled' FROM usage_logs`)
	assert(`SELECT last_used_at IS NOT NULL FROM accounts WHERE id=656`)
	t.Run("failed chain without missing billing data", func(t *testing.T) {
		local := j
		var state string
		local.OnSettlement = func(s string) { state = s }
		for _, id := range []string{"overload-handshake", "fully-metered-failure"} {
			r := root
			r.RequestID = id
			state = ""
			if err := local.BeginRequest(ctx, r); err != nil {
				t.Fatal(err)
			}
			results := []execution.Result{
				{Status: execution.Failed, Evidence: execution.PossiblyExecuted, Timing: execution.Timing{FirstEventMs: 2521}, Failure: &execution.Failure{Class: execution.Transient, Scope: execution.ScopeModelFamily}},
				{Status: execution.Failed, Evidence: execution.NotSent, Failure: &execution.Failure{Class: execution.Transient, Message: "OAuth handshake failed"}},
			}
			var baseCost *routingbundle.BaseCost
			if id == "fully-metered-failure" {
				results = results[:1]
				results[0].Usage = usage
				baseCost = cost
			}
			for i, result := range results {
				a := attempt.AttemptRecord{GroupID: r.GroupID, RequestID: id, AttemptID: id + strconv.Itoa(i), BundleID: r.BundleID, RouteID: cost.RouteID, Platform: "openai", RequestedModel: r.RequestedModel, ExecutionModel: upstream, EffectiveModel: upstream, AccountID: "656", Interface: endpoint.Interface}
				if err := local.Begin(ctx, a); err != nil {
					t.Fatal(err)
				}
				if err := local.Finish(ctx, a, result, baseCost, nil); err != nil {
					t.Fatal(err)
				}
			}
			if err := local.FinishRequest(ctx, r, nil, false, attempt.ErrNoCandidate); err != nil || state != "not_executed" {
				t.Fatal(state, err)
			}
		}
		assertStored(t, `SELECT count(*)=2 AND bool_and(state='not_executed' AND expires_at IS NOT NULL AND settlement IS NULL AND pending_debit IS NULL) FROM routing_execution_requests WHERE request_id IN ('overload-handshake','fully-metered-failure')`)
		assertStored(t, `SELECT state='not_executed' AND outcome->>'evidence'='possibly_executed' AND failure IS NULL FROM routing_execution_attempts WHERE attempt_id='overload-handshake0'`)
		assertStored(t, `SELECT state='priced' AND base_cost IS NOT NULL FROM routing_execution_attempts WHERE attempt_id='fully-metered-failure0'`)
		assertStored(t, `SELECT count(*)=0 FROM usage_logs WHERE billing_event_id IN ('routing:overload-handshake','routing:fully-metered-failure')`)
		pending, err := local.Pending(ctx, time.Now().Add(time.Minute), 100, attempt.PendingCursor{})
		if err != nil || len(pending) != 0 {
			t.Fatal(pending, err)
		}
		stats, err := local.PendingStats(ctx)
		if err != nil || stats.Requests != 0 {
			t.Fatal(stats, err)
		}
	})
	ids = begin("missing", nil, nil)
	if err := j.FinishRequest(ctx, root, ids, true, pricing.ErrIncompleteUsage); err != nil {
		t.Fatal(err)
	}
	ids = begin("ambiguous", usage, nil)
	if err := j.FinishRequest(ctx, root, ids, true, pricing.ErrIncompleteUsage); err != nil {
		t.Fatal(err)
	}
	assert(`SELECT count(*)=2 AND sum(input_tokens)=2645 AND sum(actual_cost)=0 FROM usage_logs WHERE usage_metadata->>'routing.billing_state'='pending_reconciliation'`)
	ids = begin("owner-changed", usage, cost)
	if _, err = db.Exec(`UPDATE api_keys SET user_api_keys=2`); err != nil {
		t.Fatal(err)
	}
	if err := j.FinishRequest(ctx, root, ids, true, nil); err == nil {
		t.Fatal("missing owner mismatch error")
	}
	assert(`SELECT balance=9.99382 FROM users WHERE id=1`)
	assert(`SELECT state='pending_reconciliation' FROM routing_execution_requests WHERE request_id='owner-changed'`)
	assert(`SELECT count(*)=4 AND sum(actual_cost)=0.00618 FROM usage_logs`)
	assert(`SELECT sum(requests)=4 AND sum(actual_cost)=0.00618 FROM usage_hourly_rollups`)
	assert(`SELECT sum(requests)=4 AND sum(actual_cost)=0.00618 FROM usage_api_key_hourly_rollups`)
	if err := j.FinishRequest(ctx, root, nil, false, nil); !errors.Is(err, attempt.ErrJournalConflict) {
		t.Fatal("conflicting finalize accepted", err)
	}
	if _, err = db.Exec(`UPDATE api_keys SET user_api_keys=1`); err != nil {
		t.Fatal(err)
	}
	root.Policy.ChargeMultiplier = "2"
	root.Policy.RequestFee = "0.001"
	root.SellRate = "0.5"
	partial := &metering.Measurement{Scheme: scheme.ID, Version: 1, Items: []metering.Item{{Dimensions: map[string]string{"input": "1000", "output": "50"}, Attributes: map[string]string{"service_tier": "default"}}}}
	partialCost, err := plan.Calculate(0, *partial)
	if err != nil || !partialCost.Charge.Provisional {
		t.Fatal(partialCost, err)
	}
	ids = begin("partial", partial, &partialCost)
	for range 8 {
		go func() { results <- j.FinishRequest(ctx, root, ids, true, nil) }()
	}
	for range 8 {
		if err := <-results; err != nil {
			t.Fatal(err)
		}
	}
	assert(`SELECT state='pending_reconciliation' AND settlement->>'provisional'='true' AND settlement->>'user_debit'='0.00600000' AND settlement->>'key_billed'='0.00300000' FROM routing_execution_requests WHERE request_id='partial'`)
	assert(`SELECT base_cost->>'provisional'='true' AND outcome->'usage'->>'complete'='false' AND NOT (outcome->'usage'->'items'->0->'dimensions' ? 'cache_read') FROM routing_execution_attempts WHERE request_id='partial'`)
	assert(`SELECT input_tokens=1000 AND output_tokens=50 AND service_tier='default' AND total_cost=0.0025 AND actual_cost=0.006 AND billed_cost=0.003 AND usage_metadata->>'routing.billing_state'='provisional' FROM usage_logs WHERE billing_event_id='routing:partial'`)
	for _, tc := range []struct{ base, debit, billed string }{{"0.0025", "0.00000000", "0.00000000"}, {"0.0015", "-0.00200000", "-0.00100000"}, {"0.0035", "0.00200000", "0.00100000"}, {"0.0025000025", "0.00000001", "0.00000000"}} {
		base, _ := new(big.Rat).SetString(tc.base)
		adj, err := review.PreviewAdjustment(ctx, root.RequestID, root.BundleID, base)
		if err != nil || adj.UserDebit != tc.debit || adj.KeyBilled != tc.billed {
			t.Fatal(tc, adj, err)
		}
	}
	if _, err = review.PreviewAdjustment(ctx, root.RequestID, root.BundleID+1, partialCost.Charge.Amount); err == nil {
		t.Fatal("wrong bundle accepted")
	}
	assert(`SELECT balance=9.98782 FROM users WHERE id=1`)
	ids = begin("fee-only", nil, nil)
	if err = j.FinishRequest(ctx, root, ids, true, pricing.ErrIncompleteUsage); err != nil {
		t.Fatal(err)
	}
	assert(`SELECT actual_cost=0.001 AND billed_cost=0.0005 AND usage_metadata->>'routing.billing_state'='provisional' FROM usage_logs WHERE billing_event_id='routing:fee-only'`)
	assert(`SELECT balance=9.98682 FROM users WHERE id=1`)
	assert(`SELECT used_quota=0.0035 AND used_quota_actual=0.01318 FROM api_keys`)
	assert(`SELECT count(*)=6 AND sum(actual_cost)=0.01318 FROM usage_logs`)
	assert(`SELECT sum(requests)=6 AND sum(actual_cost)=0.01318 FROM usage_hourly_rollups`)
	assert(`SELECT sum(requests)=6 AND sum(actual_cost)=0.01318 FROM usage_api_key_hourly_rollups`)

	// A missing final counter set must not discard usage already incurred
	// by the necessary repair, and the fixed fee is per root, not per leg.
	root.RequestID = "repair"
	if err := j.BeginRequest(ctx, root); err != nil {
		t.Fatal(err)
	}
	a := attempt.AttemptRecord{GroupID: root.GroupID, RequestID: root.RequestID, AttemptID: "repair-1", BundleID: root.BundleID, RouteID: cost.RouteID, Platform: "openai", RequestedModel: root.RequestedModel, ExecutionModel: upstream, EffectiveModel: upstream, AccountID: "656", Interface: endpoint.Interface}
	if err := j.Begin(ctx, a); err != nil {
		t.Fatal(err)
	}
	if err := j.Finish(ctx, a, execution.Result{Status: execution.RepairRequired, Evidence: execution.Executed, Timing: execution.Timing{WSDialMs: 7, FirstEventMs: 16}, Usage: usage}, cost, nil); err != nil {
		t.Fatal(err)
	}
	a.AttemptID = "repair-2"
	if err := j.Begin(ctx, a); err != nil {
		t.Fatal(err)
	}
	if err := j.Finish(ctx, a, execution.Result{Status: execution.Completed, Evidence: execution.Executed, Timing: execution.Timing{FirstEventMs: 18, FirstTokenMs: 42}}, nil, pricing.ErrIncompleteUsage); err != nil {
		t.Fatal(err)
	}
	if err := j.FinishRequest(ctx, root, []string{"repair-1", "repair-2"}, true, pricing.ErrIncompleteUsage); err != nil {
		t.Fatal(err)
	}
	assert(`SELECT ws_dial_ms=0 AND first_event_ms=18 AND first_token_ms=42 FROM usage_logs WHERE billing_event_id='routing:repair'`)
	assert(`SELECT actual_cost=0.01336 AND billed_cost=0.00668 AND input_tokens=2645 AND usage_metadata->>'routing.billing_state'='provisional' FROM usage_logs WHERE billing_event_id='routing:repair'`)
	assert(`SELECT balance=9.97346 FROM users WHERE id=1`)
	wrong := *cost
	wrong.Charge = cost.Actual
	ids = begin("wrong-price", usage, &wrong)
	if err := j.FinishRequest(ctx, root, ids, true, nil); err != nil {
		t.Fatal(err)
	}
	assert(`SELECT state='pending_reconciliation' AND settlement IS NULL FROM routing_execution_requests WHERE request_id='wrong-price'`)
	assert(`SELECT balance=9.97346 FROM users WHERE id=1`)

	root.HostPlugin, root.APIKeyID, root.SellRate, root.RequestID = "client", 0, "1", "host"
	if err := j.BeginRequest(ctx, root); !errors.Is(err, attempt.ErrJournalConflict) {
		t.Fatal("exclusive group admitted without grant", err)
	}
	if _, err := db.Exec(`INSERT INTO user_allowed_groups VALUES (1,19)`); err != nil {
		t.Fatal(err)
	}
	ids = begin("host", usage, cost)
	for range 2 {
		if err := j.FinishRequest(ctx, root, ids, true, nil); err != nil {
			t.Fatal(err)
		}
	}
	assert(`SELECT balance=9.96010 FROM users WHERE id=1`)
	assert(`SELECT used_quota=0.01018 AND used_quota_actual=0.02654 FROM api_keys`)
	assert(`SELECT count(*)=1 FROM usage_logs WHERE api_key_usage_logs IS NULL AND billing_event_id='routing:host' AND actual_cost=0.01336 AND usage_metadata->>'routing.host_plugin'='client'`)

	correction := billing.Correction{Actor: "admin:1", OperationID: uuid.NewString(), Reason: "verified final usage", Base: "0.0015", Expected: billing.Adjustment{UserDebit: "-0.00200000", KeyBilled: "-0.00100000"}}
	wrongDelta := correction
	wrongDelta.Expected.KeyBilled = "0.00000000"
	if _, err := review.ConfirmAdjustment(ctx, "partial", 4, wrongDelta); !errors.Is(err, billing.ErrAdjustmentConflict) {
		t.Fatal("accepted stale preview", err)
	}
	if _, err := db.Exec(`UPDATE api_keys SET user_api_keys=2`); err != nil {
		t.Fatal(err)
	}
	if _, err := review.ConfirmAdjustment(ctx, "partial", 4, correction); !errors.Is(err, billing.ErrAdjustmentConflict) {
		t.Fatal("changed owner", err)
	}
	assert(`SELECT count(*)=0 FROM routing_adjustments`)
	assert(`SELECT balance=9.96010 FROM users WHERE id=1`)
	assert(`SELECT actual_cost=0.006 AND usage_metadata->>'routing.billing_state'='provisional' FROM usage_logs WHERE billing_event_id='routing:partial'`)
	if _, err := db.Exec(`UPDATE api_keys SET user_api_keys=1`); err != nil {
		t.Fatal(err)
	}
	for range 8 {
		go func() { _, err := review.ConfirmAdjustment(ctx, "partial", 4, correction); results <- err }()
	}
	for range 8 {
		if err := <-results; err != nil {
			t.Fatal(err)
		}
	}
	assert(`SELECT balance=9.96210 FROM users WHERE id=1`)
	assert(`SELECT used_quota=0.00918 AND used_quota_actual=0.02454 FROM api_keys`)
	assert(`SELECT state='settled' AND settlement->>'user_debit'='0.00400000' AND original_settlement->>'user_debit'='0.00600000' AND user_delta=-0.002 AND key_delta=-0.001 FROM routing_execution_requests JOIN routing_adjustments USING(request_id) WHERE request_id='partial'`)
	assert(`SELECT sum(requests)=9 AND sum(actual_cost)=0.03790 FROM usage_hourly_rollups`)
	assert(`SELECT sum(requests)=9 AND sum(actual_cost)=0.03790 AND sum(billed_cost)=0.02254 FROM usage_api_key_hourly_rollups`)
	// Force equal timestamps so a timestamp-only cursor would skip entries.
	if _, err := db.Exec(`UPDATE routing_execution_attempts SET created_at='2026-01-01' WHERE request_id IN ('missing','ambiguous')`); err != nil {
		t.Fatal(err)
	}
	before := time.Now().Add(time.Minute)
	pending, err := j.Pending(ctx, before, 100, attempt.PendingCursor{})
	if err != nil || len(pending) == 0 {
		t.Fatal(pending, err)
	}
	var cursor attempt.PendingCursor
	var foundRoot bool
	for _, p := range pending {
		if p.Record.RequestID == "partial" {
			t.Fatal("corrected attempt still pending")
		}
		if p.Record.RequestID == "owner-changed" {
			foundRoot = p.Scope == "request" && p.Record.AttemptID == "" && p.PendingDebit == "0.00618000" && p.BillingState == "pending_reconciliation"
		}
		page, err := j.Pending(ctx, before, 1, cursor)
		if err != nil || len(page) != 1 || page[0].Cursor() != p.Cursor() {
			t.Fatal("pending page skipped or repeated an entry", cursor, page, err)
		}
		cursor = p.Cursor()
	}
	stats, err := j.PendingStats(ctx)
	if err != nil || !foundRoot || stats.Oldest == nil || stats.Provisional == 0 || stats.Unpriced < 2 || stats.UnpostedDebit != "0.00618000" {
		t.Fatal("missing request-only failure or incorrect pending totals", stats, pending, err)
	}
	other := correction
	other.Expected = billing.Adjustment{UserDebit: "0.00300000", KeyBilled: "0.00150000"}
	if _, err := review.ConfirmAdjustment(ctx, "fee-only", 4, other); !errors.Is(err, billing.ErrAdjustmentConflict) {
		t.Fatal("operation reused on another request", err)
	}
	assert(`SELECT count(*)=1 FROM routing_adjustments`)
	if _, err := db.Exec(`DELETE FROM routing_adjustments WHERE request_id='partial'`); err == nil {
		t.Fatal("deleted audit")
	}
	other.OperationID = uuid.NewString()
	if _, err := review.ConfirmAdjustment(ctx, "fee-only", 4, other); err != nil {
		t.Fatal(err)
	}
	assert(`SELECT count(*)=2 FROM routing_adjustments`)
	assert(`SELECT balance=9.95910 FROM users WHERE id=1`)
	assert(`SELECT used_quota=0.01068 AND used_quota_actual=0.02754 FROM api_keys`)
	assert(`SELECT sum(requests)=9 AND sum(actual_cost)=0.04090 AND sum(billed_cost)=0.02404 FROM usage_api_key_hourly_rollups`)
	correction.OperationID = uuid.NewString()
	if _, err := review.ConfirmAdjustment(ctx, "partial", 4, correction); !errors.Is(err, billing.ErrAdjustmentConflict) {
		t.Fatal("duplicate correction", err)
	}
	// The independent Ent recorder must use the same exact decimal updates
	// and projections. This increment would disappear in a float8 quota.
	if _, err = db.Exec(`UPDATE api_keys SET used_quota=100000000000,used_quota_actual=100000000000 WHERE id=3`); err != nil {
		t.Fatal(err)
	}
	recorder := billing.NewRecorder(client, 1)
	item := billing.UsageRecord{BillingEventID: "batch-precision", UserID: 1, APIKeyID: 3, GroupID: 19, AccountID: 656, Platform: "openai", Model: "small", ActualCost: 0.00000001, BilledCost: 0.00000002, FirstEventMs: 7, FirstTokenMs: 13}
	for range 2 {
		if _, err := recorder.RecordSync(ctx, item); err != nil {
			t.Fatal(err)
		}
	}
	assert(`SELECT balance=9.95909999 FROM users WHERE id=1`)
	assert(`SELECT used_quota=100000000000.00000002 AND used_quota_actual=100000000000.00000001 FROM api_keys WHERE id=3`)
	assert(`SELECT requests=1 AND first_event_ms=7 AND first_token_ms=13 AND actual_cost=0.00000001 FROM usage_hourly_rollups WHERE model='small'`)
	assert(`SELECT requests=1 AND actual_cost=0.00000001 AND billed_cost=0.00000002 FROM usage_api_key_hourly_rollups WHERE model='small'`)

	t.Run("cross platform sale and actual cost", func(t *testing.T) {
		const requested = "gpt-6.2-astra"
		physical := generation.TokenMeter("messages")
		messages := execution.Endpoint{Interface: protocol.Interface{Protocol: "messages", Operation: "generate", Transport: "http"}, HTTPPaths: []string{"/v1/messages"}, MeterScheme: physical.ID, MeterVersion: 1}
		d, err := routingbundle.NewDiscovery(map[string]execution.Description{
			"openai": {MeterSchemes: []metering.Scheme{scheme}, Templates: []execution.Template{{ID: "api_key", AccountType: "apikey", Interfaces: []execution.Endpoint{endpoint}}}},
			"claude": {MeterSchemes: []metering.Scheme{physical}, Templates: []execution.Template{{ID: "api_key", AccountType: "apikey", Interfaces: []execution.Endpoint{messages}}}},
		})
		if err != nil {
			t.Fatal(err)
		}
		card := func(id string, amounts ...string) routingbundle.Price {
			p := routingbundle.Price{Scheme: id, Version: 1, Currency: "USD"}
			for i, dim := range metering.TokenDimensions() {
				p.Rates = append(p.Rates, pricing.Rate{Dimension: dim, Amount: amounts[i], Per: "1000000"})
			}
			return p
		}
		// Omitted scheme fields persist as the automatic rule, not a concrete
		// platform. The published price is resolved again after loading.
		sale := card("", "6", "40", "0.4", "10")
		sale.Version = 0
		actual := card("auto", "1", "2", "0.1", "1.25")
		actual.Rates[3].When = map[string]string{metering.TTLAttribute: "300"}
		actual.Rates = append(actual.Rates, pricing.Rate{Dimension: "cache_write", Amount: "2", Per: "1000000", When: map[string]string{metering.TTLAttribute: "3600"}})
		c := routingbundle.Catalog{
			ToolPolicies: map[string]routingbundle.ToolPolicy{"web_search": {Action: "bill", Price: "1", Cost: "0.1", Per: "1000"}},
			Models:       []routingbundle.Model{{Key: requested, Enabled: true, Pricing: sale}, {Key: upstream, Enabled: true, Pricing: actual}},
			Requests:     []routingbundle.RequestModel{{Key: requested, Layers: []routingbundle.RouteLayer{{MaxAttempts: 3, Routes: []routingbundle.Route{{Key: "line-1", Pool: "default", Model: upstream, Platform: "claude", ExecutionTemplate: "api_key", UpstreamModel: upstream}}}}}},
		}
		payload, err := json.Marshal(c)
		if err != nil {
			t.Fatal(err)
		}
		id, err := repo.CreateDraft(ctx, nil, "usage variant", payload, "test")
		if err != nil {
			t.Fatal(err)
		}
		publisher := routingbundle.Publisher{Store: repo, Validation: d}
		if _, err = publisher.PublishDraft(ctx, repo, id, 1, uuid.NewString()); err != nil {
			t.Fatal(err)
		}
		published, err := repo.LoadPublished(ctx, id)
		if err != nil {
			t.Fatal(err)
		}
		for _, model := range published.Models {
			if model.Pricing.Scheme != "auto" || model.Pricing.Version != 1 {
				t.Fatal("materialized a concrete meter", model.Pricing)
			}
		}
		receipt, err := repo.Artifact(ctx, id)
		if err != nil {
			t.Fatal(err)
		}
		snapshot, err := routingbundle.Verify(published, receipt, d)
		if err != nil {
			t.Fatal(err)
		}
		p, err := snapshot.Resolve(routingbundle.Request{Model: requested, Operation: "generate", Protocol: "responses", Method: "POST", Path: "/v1/responses"})
		if err != nil {
			t.Fatal(err)
		}
		u := metering.Measurement{Scheme: physical.ID, Version: 1, Complete: true, CacheTTLSeconds: new(int64(3600)), Items: []metering.Item{{Dimensions: map[string]string{"input": "1000", "output": "100", "cache_read": "10", "cache_write": "10"}}}}
		u.Items[0].Dimensions[metering.SearchRequests] = "2"
		price, err := p.Calculate(0, u)
		if err != nil {
			t.Fatal(err)
		}
		credential := client.Account.Create().SetName("cross-meter").SetPlatform("claude").SetType("apikey").AddGroups(group).SaveX(ctx)
		r := billing.RequestRecord{RequestID: "cross", BundleID: id, GroupID: 19, UserID: 1, APIKeyID: 3, RequestedModel: requested, ChargePriceKey: p.ChargePriceKey(), RuntimeDigest: p.RuntimeDigest, SellRate: "1", Policy: p.Policy}
		a := attempt.AttemptRecord{GroupID: r.GroupID, RequestID: r.RequestID, AttemptID: "cross-1", BundleID: id, RouteID: price.RouteID, Platform: "claude", RequestedModel: requested, ExecutionModel: upstream, EffectiveModel: upstream, AccountID: strconv.Itoa(credential.ID), Interface: messages.Interface}
		if err := j.BeginRequest(ctx, r); err != nil {
			t.Fatal(err)
		}
		if err := j.Begin(ctx, a); err != nil {
			t.Fatal(err)
		}
		if err := j.Finish(ctx, a, execution.Result{Status: execution.Completed, Evidence: execution.Executed, Usage: &u}, &price, nil); err != nil {
			t.Fatal(err)
		}
		if err := j.FinishRequest(ctx, r, []string{a.AttemptID}, true, nil); err != nil {
			t.Fatal(err)
		}
		assertStored(t, `SELECT outcome->'usage'->>'scheme'='claude.messages.tokens' AND outcome->'usage'->>'cache_ttl_seconds'='3600' AND base_cost->'charge'->>'price_key'='model:gpt-6.2-astra' AND base_cost->'actual'->>'price_key'='model:qwen3.8-flash-next' FROM routing_execution_attempts WHERE request_id='cross'`)
		assertStored(t, `SELECT base_cost->'charge'->>'meter_scheme'='openai.api.tokens' AND base_cost->'actual'->>'meter_scheme'='claude.messages.tokens' FROM routing_execution_attempts WHERE request_id='cross'`)
		assertStored(t, `SELECT base_cost->'charge_dimension_costs'->>'search_requests'='1/500' AND base_cost->'actual_dimension_costs'->>'search_requests'='1/5000' FROM routing_execution_attempts WHERE request_id='cross'`)
		assertStored(t, `SELECT usage_metadata->>'tool.web_search.count'='2' AND (usage_metadata->>'tool.web_search.base_cost')::numeric=0.002 AND actual_cost=0.012104 AND billed_cost=0.012104 AND account_cost=0.001421 AND usage_metadata->>'routing.charge_meter'='openai.api.tokens' AND usage_metadata->>'routing.actual_meter'='claude.messages.tokens' FROM usage_logs WHERE billing_event_id='routing:cross'`)
		assertStored(t, `SELECT balance=9.94699599 FROM users WHERE id=1`)
		assertStored(t, `SELECT used_quota=100000000000.01210402 AND used_quota_actual=100000000000.01210401 FROM api_keys WHERE id=3`)
	})

	// Delete after admission but before the posting transaction. Historical
	// attribution survives and exactly one debit is still possible.
	root.HostPlugin, root.APIKeyID, root.SellRate = "", 3, "1"
	ids = begin("in-flight-delete", usage, cost)
	if _, err := keyStore.NewAPIKeyStore(client).DeleteOwned(ctx, user.ID, 3); err != nil {
		t.Fatal(err)
	}
	blocked := root
	blocked.RequestID = "after-delete"
	if err := j.BeginRequest(ctx, blocked); !errors.Is(err, attempt.ErrJournalConflict) {
		t.Fatal("deleted key admitted a new request", err)
	}
	for range 2 {
		if err := j.FinishRequest(ctx, root, ids, true, nil); err != nil {
			t.Fatal(err)
		}
	}
	assert(`SELECT state='settled' FROM routing_execution_requests WHERE request_id='in-flight-delete'`)
	assert(`SELECT count(*)=2 FROM usage_logs WHERE api_key_usage_logs=3 AND billing_event_id IN ('routing:charged','routing:in-flight-delete')`)
	assert(`SELECT deleted_at IS NOT NULL AND used_quota=100000000000.02546402 FROM api_keys WHERE id=3`)
	assert(`SELECT balance=9.93363599 FROM users WHERE id=1`)

	t.Run("temporary journal and durable receipts", func(t *testing.T) {
		ctx := t.Context()
		check := func(q string) { assertStored(t, q) }
		exec := func(q string) {
			t.Helper()
			if _, err := db.ExecContext(ctx, q); err != nil {
				t.Fatal(err)
			}
		}
		host := root
		host.HostPlugin, host.APIKeyID, host.RequestID = "client", 0, "host"
		check(`SELECT expires_at-completed_at=interval '1 hour' FROM routing_execution_requests WHERE request_id='host'`)
		check(`SELECT expires_at>=completed_at+interval '168 hours' FROM routing_execution_requests WHERE request_id='fee-only'`)
		check(`SELECT bool_and(expires_at IS NULL) FROM routing_execution_requests WHERE state='pending_reconciliation'`)
		check(`SELECT count(*)=0 FROM routing_task_receipts`)
		if n, err := store.PruneExpired(ctx, 100); err != nil || n != (attempt.PruneResult{}) {
			t.Fatal("premature cleanup", n, err)
		}

		// A replayable task without usage needs a fence too. A retried task
		// keeps the full diagnostic window, even with a successful delivery.
		never, retry, active := host, host, host
		never.RequestID, retry.RequestID, active.RequestID = "task:901", "task:902", "active"
		for _, r := range []billing.RequestRecord{never, retry, active} {
			if err := j.BeginRequest(ctx, r); err != nil {
				t.Fatal(err)
			}
		}
		if err := j.FinishRequest(ctx, never, nil, false, attempt.ErrNoCandidate); err != nil {
			t.Fatal(err)
		}
		retryAttempt := a
		retryAttempt.RequestID = retry.RequestID
		for _, id := range []string{"failed", "delivered"} {
			retryAttempt.AttemptID = id
			if err := j.Begin(ctx, retryAttempt); err != nil {
				t.Fatal(err)
			}
			result, price := execution.HTTPFailure(429, nil), (*routingbundle.BaseCost)(nil)
			if id == "delivered" {
				result, price = execution.Result{Status: execution.Completed, Evidence: execution.Executed, Usage: usage}, cost
			}
			if err := j.Finish(ctx, retryAttempt, result, price, nil); err != nil {
				t.Fatal(err)
			}
		}
		if err := j.FinishRequest(ctx, retry, []string{"delivered"}, true, nil); err != nil {
			t.Fatal(err)
		}
		check(`SELECT count(*)=2 AND bool_and(expires_at-completed_at=interval '168 hours') FROM routing_execution_requests WHERE request_id LIKE 'task:%'`)
		check(`SELECT count(*)=2 FROM routing_task_receipts`)
		check(`SELECT routing_extra_costs ? 'USD' AND octet_length(routing_receipt)=32 FROM usage_logs WHERE billing_event_id='routing:task:902'`)
		check(`SELECT balance=9.92027599 FROM users WHERE id=1`)
		before, err := j.PendingStats(ctx)
		if err != nil {
			t.Fatal(err)
		}
		// Age only test fixtures, including unresolved and in-flight rows.
		exec(`UPDATE routing_execution_requests SET created_at=created_at-interval '9 days', completed_at=completed_at-interval '9 days', expires_at=expires_at-interval '9 days'`)
		exec(`UPDATE routing_execution_attempts SET created_at=created_at-interval '9 days'`)
		client.MonitorRequestEvent.Create().SetHash("retain-live").SetRequestID("host").SetExpiresAt(time.Now().Add(time.Hour)).SaveX(ctx)
		// A separately locked eligible root must not block another node's batch.
		lock, err := db.BeginTx(ctx, nil)
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = lock.Rollback() }()
		if _, err := lock.ExecContext(ctx, `SELECT 1 FROM routing_execution_requests WHERE request_id='charged' FOR UPDATE`); err != nil {
			t.Fatal(err)
		}
		// Missing evidence must defer the root without starving later rows.
		exec(`UPDATE usage_logs SET routing_receipt=NULL WHERE billing_event_id='routing:task:902'`)
		deferred := 0
		for {
			pass, cancel := context.WithTimeout(ctx, 3*time.Second)
			n, err := store.PruneExpired(pass, 1)
			cancel()
			if err != nil || n.Removed+n.Deferred > 1 {
				t.Fatal(n, err)
			}
			deferred += n.Deferred
			if n.Removed+n.Deferred == 0 {
				break
			}
		}
		if deferred != 2 {
			t.Fatal("expected two protected roots", deferred)
		}
		check(`SELECT count(*)=3 FROM routing_execution_requests WHERE expires_at IS NOT NULL AND request_id IN ('host','charged','task:902')`)
		check(`SELECT count(*)=2 FROM routing_execution_requests WHERE expires_at>now()`)
		check(`SELECT count(*)=2 FROM routing_execution_attempts WHERE request_id='task:902'`)
		if err := lock.Rollback(); err != nil {
			t.Fatal(err)
		}
		exec(`UPDATE monitor_chains SET expires_at=now()-interval '1 minute' WHERE request_id='host'`)
		exec(`UPDATE usage_logs SET routing_receipt=(SELECT receipt FROM routing_task_receipts WHERE request_id='task:902') WHERE billing_event_id='routing:task:902'`)
		exec(`UPDATE routing_execution_requests SET expires_at=now()-interval '1 minute' WHERE request_id IN ('host','task:902')`)
		if n, err := store.PruneExpired(ctx, 100); err != nil || n != (attempt.PruneResult{Removed: 3}) {
			t.Fatal(n, err)
		}
		check(`SELECT count(*)=0 FROM routing_execution_requests WHERE state IN ('settled','not_executed')`)
		check(`SELECT count(*)=0 FROM routing_execution_attempts WHERE request_id IN ('host','charged','partial','fee-only','task:902')`)
		check(`SELECT count(*)=1 FROM routing_execution_requests WHERE request_id='active' AND state='started'`)
		check(`SELECT count(*)=2 FROM routing_execution_attempts WHERE request_id='repair'`)
		after, err := j.PendingStats(ctx)
		if err != nil || after.Requests != before.Requests || after.UnpostedDebit != before.UnpostedDebit || after.Provisional != before.Provisional {
			t.Fatal("cleanup changed outstanding settlements", before, after, err)
		}
		for _, r := range []billing.RequestRecord{host, never, retry, active} {
			if err := j.BeginRequest(ctx, r); !errors.Is(err, attempt.ErrJournalConflict) {
				t.Fatal("duplicate admission", r.RequestID, err)
			}
		}
		if err := j.FinishRequest(ctx, host, []string{"host-1"}, true, nil); err != nil {
			t.Fatal(err)
		}
		if err := j.FinishRequest(ctx, never, nil, false, attempt.ErrNoCandidate); err != nil {
			t.Fatal(err)
		}
		if err := j.FinishRequest(ctx, retry, []string{"wrong"}, true, nil); !errors.Is(err, attempt.ErrJournalConflict) {
			t.Fatal("conflicting intent", err)
		}
		host.UserID++
		if err := j.FinishRequest(ctx, host, []string{"host-1"}, true, nil); !errors.Is(err, attempt.ErrJournalConflict) {
			t.Fatal("changed owner", err)
		}
		if _, err := review.ConfirmAdjustment(ctx, "fee-only", 4, other); err != nil {
			t.Fatal("lost confirmation replay", err)
		}
		if _, err := review.ConfirmAdjustment(ctx, "fee-only", 5, other); !errors.Is(err, billing.ErrAdjustmentConflict) {
			t.Fatal("wrong version", err)
		}
		check(`SELECT identity->>'UserID'='1' AND original_settlement->>'user_debit'='0.00100000' AND final_settlement->>'user_debit'='0.00400000' FROM routing_adjustments WHERE request_id='fee-only'`)
		check(`SELECT balance=9.92027599 FROM users WHERE id=1`)
		check(`SELECT count(*)=1 AND sum(actual_cost)=0.01336 FROM usage_logs WHERE billing_event_id='routing:host'`)
		check(`SELECT sum(actual_cost)=(SELECT sum(actual_cost) FROM usage_logs) FROM usage_hourly_rollups`)
		check(`SELECT sum(billed_cost)=(SELECT sum(billed_cost) FROM usage_logs) FROM usage_api_key_hourly_rollups`)

		// A backlog is drained in bounded transactions, not one DELETE over
		// the whole table. Include child rows to exercise the FK index.
		exec(`WITH roots AS (
 INSERT INTO routing_execution_requests(request_id,bundle_id,identity,state,completion_digest,created_at,completed_at,expires_at)
 SELECT 'batch-'||n,4,'{}','not_executed',sha256(n::text::bytea),now()-interval '9 days',now()-interval '9 days',now()-interval '2 days'
 FROM generate_series(1,1250) n RETURNING request_id,bundle_id,created_at,completed_at,completion_digest
)
INSERT INTO routing_execution_attempts(attempt_id,request_id,bundle_id,route_id,identity,state,created_at,completed_at,completion_digest)
SELECT request_id,request_id,bundle_id,'primary','{}','not_executed',created_at,completed_at,completion_digest FROM roots`)
		for _, want := range []int{500, 500, 250, 0} {
			start := time.Now()
			n, err := store.PruneExpired(ctx, 500)
			if err != nil || n != (attempt.PruneResult{Removed: want}) {
				t.Fatalf("cleanup batch: %+v, want %d: %v", n, want, err)
			}
			t.Logf("pruned %d roots and their attempts in %s", n.Removed, time.Since(start))
		}
		check(`SELECT count(*)=0 FROM routing_execution_attempts WHERE request_id LIKE 'batch-%'`)
	})
	t.Run("host failover keeps one task receipt and charges only the serving plan", func(t *testing.T) {
		id, err := repo.CreateDraft(ctx, nil, "first-group", raw, "test")
		if err != nil {
			t.Fatal(err)
		}
		if _, err = pub.PublishDraft(ctx, repo, id, 1, uuid.NewString()); err != nil {
			t.Fatal(err)
		}
		first := billing.RequestRecord{RequestID: "task:9801", HostPlugin: "gateway-openai", OriginName: "Studio", UserID: 1, GroupID: 20, BundleID: id, RequestedModel: plan.RequestedModel, ChargePriceKey: plan.ChargePriceKey(), SellRate: "1", Policy: plan.Policy}
		first.Policy.ChargeMultiplier = "9"
		second := first
		second.GroupID, second.BundleID, second.Policy = 19, plan.BundleID, plan.Policy
		if err := j.BeginRequest(ctx, first); err != nil {
			t.Fatal(err)
		}
		a := attempt.AttemptRecord{RequestID: first.RequestID, AttemptID: "auto-a", Platform: "openai", GroupID: first.GroupID, BundleID: id, RouteID: priced.RouteID, RequestedModel: first.RequestedModel, ExecutionModel: upstream, EffectiveModel: upstream, AccountID: "656", Interface: endpoint.Interface}
		if err := j.Begin(ctx, a); err != nil {
			t.Fatal(err)
		}
		if err := j.MoveHostRequest(ctx, first, second); !errors.Is(err, attempt.ErrJournalConflict) {
			t.Fatal("moved in-flight attempt", err)
		}
		if err := j.Finish(ctx, a, execution.Result{Status: execution.Failed, Evidence: execution.NotSent, Failure: &execution.Failure{Class: execution.Authentication}}, nil, nil); err != nil {
			t.Fatal(err)
		}
		wrong := second
		wrong.UserID = 2
		if err := j.MoveHostRequest(ctx, first, wrong); !errors.Is(err, attempt.ErrJournalConflict) {
			t.Fatal("changed payer", err)
		}
		if err := j.MoveHostRequest(ctx, first, second); err != nil {
			t.Fatal(err)
		}
		if err := j.MoveHostRequest(ctx, first, second); !errors.Is(err, attempt.ErrJournalConflict) {
			t.Fatal("stale transition", err)
		}
		a.AttemptID, a.GroupID, a.BundleID = "auto-b", second.GroupID, second.BundleID
		if err := j.Begin(ctx, a); err != nil {
			t.Fatal(err)
		}
		if err := j.Finish(ctx, a, execution.Result{Status: execution.Completed, Evidence: execution.Executed, Usage: usage}, &priced, nil); err != nil {
			t.Fatal(err)
		}
		if err := j.MoveHostRequest(ctx, second, first); !errors.Is(err, attempt.ErrJournalConflict) {
			t.Fatal("replayed completed attempt", err)
		}
		for range 2 {
			if err := j.FinishRequest(ctx, second, []string{a.AttemptID}, true, nil); err != nil {
				t.Fatal(err)
			}
		}
		assertStored(t, `SELECT count(*)=1 FROM routing_task_receipts WHERE request_id='task:9801'`)
		assertStored(t, `SELECT count(*)=2 AND count(DISTINCT bundle_id)=2 FROM routing_execution_attempts WHERE request_id='task:9801'`)
		assertStored(t, `SELECT count(*)=1 FROM usage_logs WHERE billing_event_id='routing:task:9801' AND api_key_usage_logs IS NULL AND group_usage_logs=19 AND actual_cost=0.00618 AND usage_metadata->>'routing.plugin_name'='Studio'`)
		assertStored(t, `SELECT balance=9.91409599 FROM users WHERE id=1`)
	})
}
