package store

import (
	"database/sql"
	"os"
	"testing"
	"time"

	"entgo.io/ent/dialect"
	entsql "entgo.io/ent/dialect/sql"
	"github.com/DevilGenius/airgate-core/ent"
	appmonitor "github.com/DevilGenius/airgate-core/internal/app/monitor"
	_ "github.com/lib/pq"
)

// setupMonitorPostgres only creates session-local tables. Pin the session
// and use pg_temp as the entire search path so reconnects cannot hit real data.
func setupMonitorPostgres(b *testing.B) (*MonitorStore, *sql.DB) {
	dsn := os.Getenv("AIRGATE_BENCH_POSTGRES")
	if dsn == "" {
		b.Skip("set AIRGATE_BENCH_POSTGRES to a disposable PostgreSQL instance")
	}
	db, err := sql.Open("postgres", dsn+" search_path=pg_temp")
	if err != nil {
		b.Fatal(err)
	}
	db.SetMaxOpenConns(1)
	client := ent.NewClient(ent.Driver(entsql.OpenDB(dialect.Postgres, db)))
	b.Cleanup(func() { _ = client.Close() })
	exec := func(q string) {
		b.Helper()
		if _, err := db.ExecContext(b.Context(), q); err != nil {
			b.Fatal(err)
		}
	}
	// 100k requests, 10k in the last hour. Every tenth request uses three
	// attempts. Identity, outcome and usage follow the native journal wire shape.
	exec(`CREATE TEMP TABLE monitor_request_events (
 id bigserial PRIMARY KEY, type text NOT NULL,severity text NOT NULL,source text NOT NULL,hash text NOT NULL,
 trace_hash text DEFAULT '',fingerprint text DEFAULT '',title text DEFAULT '',message text DEFAULT '',request_id text NOT NULL,
 api_key_id bigint,api_key_name_snapshot text DEFAULT '',user_id bigint,user_email_snapshot text DEFAULT '',group_id bigint,
 account_id bigint,account_name_snapshot text DEFAULT '',platform text DEFAULT 'openai',plugin_id text DEFAULT '',method text DEFAULT 'POST',
 endpoint text DEFAULT '/v1/responses',model text DEFAULT 'gpt-test',http_status bigint,upstream_status bigint,error_code text DEFAULT '',
 duration_ms bigint DEFAULT 1500,created_at timestamptz NOT NULL,expires_at timestamptz NOT NULL,detail jsonb);
 CREATE TEMP TABLE routing_execution_requests (request_id text PRIMARY KEY,state text);
 CREATE TEMP TABLE routing_execution_attempts (attempt_id text PRIMARY KEY,request_id text,state text,identity jsonb,outcome jsonb);
 INSERT INTO routing_execution_requests SELECT 'r'||i,'settled' FROM generate_series(1,100000) i;
 INSERT INTO routing_execution_attempts SELECT 'a'||i||'-'||j,'r'||i,'priced',
 '{"RouteID":"main","Layer":0,"Platform":"openai","AccountID":"3","EffectiveModel":"selected","ExecutionModel":"wire","Interface":{"protocol":"responses"}}',
 CASE WHEN j=1 THEN '{"status":"completed","evidence":"executed","timing":{"first_event_ms":120},"usage":{"scheme":"tokens","items":[{"dimensions":{"input":"200","output":"40"}}]}}'::jsonb ELSE '{"status":"failed","evidence":"rejected_before_execution","failure":{"Class":"rate_limited","http_status":429}}'::jsonb END
 FROM generate_series(1,100000) i CROSS JOIN LATERAL generate_series(1,CASE WHEN i%10=0 THEN 3 ELSE 1 END) j;
 INSERT INTO monitor_request_events(type,severity,source,hash,request_id,account_id,http_status,created_at,expires_at,detail)
 SELECT 'succeeded','info','http',repeat('f',64),'r'||i,3,200,
 now()-CASE WHEN i<=90000 THEN interval '2 days' ELSE interval '10 minutes' END +i*interval '1 millisecond',now()+interval '7 days',
 jsonb_build_object('stage','execution','journal_started',true,'protocol','responses','first_event_ms',120,'attempt_count',n,'retry_count',n-1,'completed_count',1,'repair_count',0,'blocked_count',0,'attempt_refs',
 (SELECT jsonb_agg(jsonb_build_object('attempt_id','a'||i||'-'||j,'kind',CASE WHEN j=n THEN 'initial' ELSE 'retry' END,'completed',j=1,'committed',j=1,'duration_ms',500) ORDER BY j DESC) FROM generate_series(1,n) j))
 FROM (SELECT i, CASE WHEN i%10=0 THEN 3 ELSE 1 END AS n FROM generate_series(1,100000) i) fixture;
 CREATE INDEX ON routing_execution_attempts(request_id);
 CREATE INDEX ON monitor_request_events(created_at);
 CREATE INDEX ON monitor_request_events(expires_at);
 CREATE INDEX ON monitor_request_events(type,created_at);
 CREATE INDEX ON monitor_request_events(api_key_id,created_at);
 CREATE INDEX ON monitor_request_events(http_status,created_at);
 CREATE INDEX ON monitor_request_events(request_id);
 ANALYZE monitor_request_events; ANALYZE routing_execution_requests; ANALYZE routing_execution_attempts;`)
	return NewMonitorStore(client), db
}

func BenchmarkMonitorPostgres(b *testing.B) {
	store, db := setupMonitorPostgres(b)
	b.Run("Summary", func(b *testing.B) {
		b.ReportAllocs()
		for b.Loop() {
			if _, err := store.RequestSummary(b.Context()); err != nil {
				b.Fatal(err)
			}
		}
	})
	b.Run("List50", func(b *testing.B) {
		b.ReportAllocs()
		for b.Loop() {
			page, err := store.ListRequests(b.Context(), appmonitor.RequestListFilter{Limit: 50})
			if err != nil || len(page.List) != 50 || !page.HasMore {
				b.Fatalf("short page or query failure: %v", err)
			}
		}
	})
	b.Run("Insert100", func(b *testing.B) {
		batch := make([]appmonitor.QueuedRequestEvent, 100)
		for i := range batch {
			batch[i].RequestEvent = appmonitor.RequestEvent{
				Type: "succeeded", Severity: "info", Source: "http", Hash: "test", RequestID: "benchmark",
				CreatedAt: time.Now(), ExpiresAt: time.Now().Add(time.Hour), Method: "POST", Endpoint: "/v1/responses", Model: "gpt-test",
				Detail: map[string]any{"stage": "execution", "protocol": "responses", "attempt_count": 1, "completed_count": 1,
					"retry_count": 0, "blocked_count": 0, "repair_count": 0, "first_event_ms": 120, "journal_started": true,
					"attempt_refs": []map[string]any{{"attempt_id": "a1-1", "kind": "initial", "duration_ms": 500, "committed": true, "completed": true}}},
			}
		}
		b.ReportAllocs()
		for b.Loop() {
			if err := store.InsertRequestBatch(b.Context(), batch); err != nil {
				b.Fatal(err)
			}
		}
		var count int
		if err := db.QueryRow(`SELECT count(*) FROM pg_temp.monitor_request_events WHERE request_id='benchmark'`).Scan(&count); err != nil || count != 100*b.N {
			b.Fatalf("expected %d inserted rows, got %d: %v", 100*b.N, count, err)
		}
	})
}
