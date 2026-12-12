package attempt

import (
	"database/sql"
	"errors"
	"math/big"
	"os"
	"testing"

	"github.com/DevilGenius/airgate-core/internal/pricing"
	"github.com/DevilGenius/airgate-core/internal/routingbundle"
	"github.com/DevilGenius/airgate-sdk/execution"
	"github.com/DevilGenius/airgate-sdk/metering"
	"github.com/DevilGenius/airgate-sdk/protocol"
)

// Separate from the routing publication fixture: this exercises PostgreSQL row
// locks, the existing usage schema, CTE rollups and exact decimal debits.
func TestPostgresRoutingUsage(t *testing.T) {
	dsn := os.Getenv("AIRGATE_USAGE_EPHEMERAL_DSN")
	if dsn == "" {
		t.Skip("requires an empty disposable airgate_usage_test database")
	}
	db, err := sql.Open("postgres", dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	var empty bool
	if err = db.QueryRow(`SELECT current_database()='airgate_usage_test' AND NOT EXISTS (SELECT FROM pg_tables WHERE schemaname='public')`).Scan(&empty); err != nil || !empty {
		t.Fatal("requires an empty disposable database", err)
	}
	_, err = db.Exec(`CREATE TABLE users(id bigint PRIMARY KEY,status text,balance numeric(20,8));
CREATE TABLE api_keys(id bigint PRIMARY KEY,user_api_keys bigint,status text,quota_usd numeric,used_quota numeric(20,8),used_quota_actual numeric(20,8),expires_at timestamptz);
CREATE TABLE accounts(id bigint PRIMARY KEY,deleted_at timestamptz,last_used_at timestamptz);
INSERT INTO users VALUES(1,'active',10); INSERT INTO api_keys VALUES(3,1,'active',0,0,0,NULL); INSERT INTO accounts(id) VALUES(656);
CREATE TABLE routing_execution_requests(request_id text PRIMARY KEY,bundle_id bigint,identity jsonb,state text DEFAULT 'started',completion_digest text,settlement jsonb,failure text,created_at timestamptz DEFAULT now(),completed_at timestamptz);
CREATE TABLE routing_execution_attempts(attempt_id text PRIMARY KEY,request_id text,bundle_id bigint,target_key text,identity jsonb,state text DEFAULT 'started',outcome jsonb,base_cost jsonb,completion_digest text,failure text,created_at timestamptz DEFAULT now(),completed_at timestamptz);
CREATE TABLE usage_logs(id bigserial PRIMARY KEY,billing_event_id text UNIQUE NOT NULL,platform text,model text,input_tokens bigint,output_tokens bigint,cached_input_tokens bigint,cache_creation_tokens bigint,reasoning_output_tokens bigint,
 input_price numeric(20,8),output_price numeric(20,8),cached_input_price numeric(20,8),cache_creation_price numeric(20,8),input_cost numeric(20,8),output_cost numeric(20,8),cached_input_cost numeric(20,8),cache_creation_cost numeric(20,8),total_cost numeric(20,8),actual_cost numeric(20,8),billed_cost numeric(20,8),account_cost numeric(20,8),
 rate_multiplier float8,sell_rate float8,account_rate_multiplier float8,service_tier text,stream boolean,duration_ms bigint,first_event_ms bigint,first_token_ms bigint,ws_dial_ms bigint,user_agent text,ip_address text,endpoint text,reasoning_effort text,usage_metadata jsonb,user_id_snapshot bigint,user_email_snapshot text,created_at timestamptz,user_usage_logs bigint,api_key_usage_logs bigint,account_usage_logs bigint,group_usage_logs bigint);`)
	if err != nil {
		t.Fatal(err)
	}
	for _, file := range []string{"20260701012000_usage_hourly_rollups.sql", "20260825090000_usage_api_key_hourly_rollups.sql"} {
		data, err := os.ReadFile("../bootstrap/migrations/" + file)
		if err != nil {
			t.Fatal(err)
		}
		if _, err = db.Exec(string(data)); err != nil {
			t.Fatal(err)
		}
	}
	if _, err = db.Exec(`ALTER TABLE usage_hourly_rollups ADD COLUMN first_event_requests bigint NOT NULL DEFAULT 0, ADD COLUMN first_event_ms bigint NOT NULL DEFAULT 0`); err != nil {
		t.Fatal(err)
	}
	ctx := t.Context()
	j := SQLJournal{DB: db, LogContext: UsageContext{Endpoint: "/v1/responses", Stream: true, Effort: "high"}}
	scheme := metering.Scheme{ID: "openai.api.tokens", Version: 1, Dimensions: metering.TokenDimensions(), Attributes: map[string]metering.Attribute{"service_tier": {Values: []string{"priority", "default"}, Default: new("default")}}, Observations: []string{"reasoning_tokens"}}
	const upstream = "qwen3.8-flash-next"
	sale := routingbundle.Price{Currency: "USD", Scheme: scheme.ID, Version: 1}
	base := sale
	for dim, amount := range map[string]string{"input": "2", "output": "10", "cache_read": "0.1", "cache_write": "2.5"} {
		base.Rates = append(base.Rates, pricing.Rate{Dimension: dim, Amount: "1", Per: "1000000"})
		sale.Rates = append(sale.Rates, pricing.Rate{Dimension: dim, Amount: amount, Per: "1000000", When: map[string]string{"service_tier": "default"}}, pricing.Rate{Dimension: dim, Amount: "20", Per: "1000000", When: map[string]string{"service_tier": "priority"}})
	}
	endpoint := execution.Endpoint{Interface: protocol.Interface{Protocol: "responses", Operation: "generate", Transport: "http"}, HTTPPaths: []string{"/v1/responses"}, MeterScheme: scheme.ID, MeterVersion: 1}
	discovery, err := routingbundle.NewDiscovery(map[string]execution.Description{"openai": {ContractVersion: 1, MeterSchemes: []metering.Scheme{scheme}, Templates: []execution.Template{{ID: "api_key", AccountType: "apikey", Interfaces: []execution.Endpoint{endpoint}}}}})
	if err != nil {
		t.Fatal(err)
	}
	shot, err := routingbundle.Compile(routingbundle.Catalog{ID: 4,
		Models:   []routingbundle.Model{{Key: "gpt-6.2-sol", Enabled: true, Pricing: sale}, {Key: upstream, Enabled: true, Pricing: base}},
		Targets:  []routingbundle.Target{{Key: "line-1", Enabled: true, Model: upstream, Platform: "openai", ExecutionTemplate: "api_key", UpstreamModel: upstream}},
		Requests: []routingbundle.RequestModel{{Key: "gpt-6.2-sol", Models: []string{upstream}}},
	}, discovery)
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
	root := RequestRecord{BundleID: 4, GroupID: 19, UserID: 1, APIKeyID: 3, RequestedModel: plan.RequestedModel, ChargePriceKey: plan.ChargePriceKey(), SellRate: "0", Policy: plan.Policy}
	cost := &priced
	begin := func(id string, u *metering.Measurement, c *routingbundle.BaseCost) []string {
		t.Helper()
		root.RequestID = id
		if err := j.BeginRequest(ctx, root); err != nil {
			t.Fatal(err)
		}
		a := AttemptRecord{RequestID: id, AttemptID: id + "-1", BundleID: root.BundleID, TargetKey: cost.TargetKey, Platform: "openai", RequestedModel: root.RequestedModel, ExecutionModel: upstream, EffectiveModel: upstream, AccountID: "656", Interface: endpoint.Interface}
		if err := j.Begin(ctx, a); err != nil {
			t.Fatal(err)
		}
		if err := j.Finish(ctx, a, execution.Result{Status: execution.Completed, Evidence: execution.Executed, Usage: u}, c, nil); err != nil {
			t.Fatal(err)
		}
		return []string{a.AttemptID}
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
	assert := func(query string) {
		t.Helper()
		var ok bool
		if err := db.QueryRow(query).Scan(&ok); err != nil || !ok {
			t.Fatal(query, err)
		}
	}
	assert(`SELECT count(*)=1 AND min(input_tokens)=2645 AND min(output_tokens)=89 AND min(reasoning_output_tokens)=50 AND min(input_price)=2 AND min(input_cost)=0.00529 AND min(actual_cost)=0.00618 AND min(billed_cost)=0 AND min(account_cost)=0.002734 FROM usage_logs`)
	assert(`SELECT base_cost->'charge'->>'price_key'='model:gpt-6.2-sol' AND base_cost->'actual'->>'price_key'='model:qwen3.8-flash-next' FROM routing_execution_attempts WHERE request_id='charged'`)
	assert(`SELECT balance=9.99382 FROM users`)
	assert(`SELECT used_quota=0 AND used_quota_actual=0.00618 FROM api_keys`)
	assert(`SELECT model='qwen3.8-flash-next' AND account_usage_logs=656 AND stream AND endpoint='/v1/responses' AND usage_metadata->>'routing.billing_state'='settled' FROM usage_logs`)
	assert(`SELECT last_used_at IS NOT NULL FROM accounts`)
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
	assert(`SELECT balance=9.99382 FROM users`)
	assert(`SELECT state='pending_reconciliation' FROM routing_execution_requests WHERE request_id='owner-changed'`)
	assert(`SELECT count(*)=4 AND sum(actual_cost)=0.00618 FROM usage_logs`)
	assert(`SELECT sum(requests)=4 AND sum(actual_cost)=0.00618 FROM usage_hourly_rollups`)
	assert(`SELECT sum(requests)=4 AND sum(actual_cost)=0.00618 FROM usage_api_key_hourly_rollups`)
	if err := j.FinishRequest(ctx, root, nil, false, nil); !errors.Is(err, ErrJournalConflict) {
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
		adj, err := j.PreviewAdjustment(ctx, root.RequestID, root.BundleID, base)
		if err != nil || adj.UserDebit != tc.debit || adj.KeyBilled != tc.billed {
			t.Fatal(tc, adj, err)
		}
	}
	if _, err = j.PreviewAdjustment(ctx, root.RequestID, root.BundleID+1, partialCost.Charge.Amount); err == nil {
		t.Fatal("wrong bundle accepted")
	}
	assert(`SELECT balance=9.98782 FROM users`)
	ids = begin("fee-only", nil, nil)
	if err = j.FinishRequest(ctx, root, ids, true, pricing.ErrIncompleteUsage); err != nil {
		t.Fatal(err)
	}
	assert(`SELECT actual_cost=0.001 AND billed_cost=0.0005 AND usage_metadata->>'routing.billing_state'='provisional' FROM usage_logs WHERE billing_event_id='routing:fee-only'`)
	assert(`SELECT balance=9.98682 FROM users`)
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
	a := AttemptRecord{RequestID: root.RequestID, AttemptID: "repair-1", BundleID: root.BundleID, TargetKey: cost.TargetKey, Platform: "openai", RequestedModel: root.RequestedModel, ExecutionModel: upstream, EffectiveModel: upstream, AccountID: "656", Interface: endpoint.Interface}
	if err := j.Begin(ctx, a); err != nil {
		t.Fatal(err)
	}
	if err := j.Finish(ctx, a, execution.Result{Status: execution.RepairRequired, Evidence: execution.Executed, Usage: usage}, cost, nil); err != nil {
		t.Fatal(err)
	}
	a.AttemptID = "repair-2"
	if err := j.Begin(ctx, a); err != nil {
		t.Fatal(err)
	}
	if err := j.Finish(ctx, a, execution.Result{Status: execution.Completed, Evidence: execution.Executed}, nil, pricing.ErrIncompleteUsage); err != nil {
		t.Fatal(err)
	}
	if err := j.FinishRequest(ctx, root, []string{"repair-1", "repair-2"}, true, pricing.ErrIncompleteUsage); err != nil {
		t.Fatal(err)
	}
	assert(`SELECT actual_cost=0.01336 AND billed_cost=0.00668 AND input_tokens=2645 AND usage_metadata->>'routing.billing_state'='provisional' FROM usage_logs WHERE billing_event_id='routing:repair'`)
	assert(`SELECT balance=9.97346 FROM users`)
	wrong := *cost
	wrong.Charge = cost.Actual
	ids = begin("wrong-price", usage, &wrong)
	if err := j.FinishRequest(ctx, root, ids, true, nil); err != nil {
		t.Fatal(err)
	}
	assert(`SELECT state='pending_reconciliation' AND settlement IS NULL FROM routing_execution_requests WHERE request_id='wrong-price'`)
	assert(`SELECT balance=9.97346 FROM users`)
}
