package schema

import (
	"entgo.io/ent"
	"entgo.io/ent/dialect/entsql"
	"entgo.io/ent/schema"
	"entgo.io/ent/schema/field"
	"entgo.io/ent/schema/index"

	"github.com/DevilGenius/airgate-core/internal/monitoring"
)

// MonitorRequestEvent records request-level monitoring events. It is append-only
// and intentionally independent from system monitor resolve/notification state.
type MonitorRequestEvent struct {
	ent.Schema
}

func (MonitorRequestEvent) Annotations() []schema.Annotation {
	return []schema.Annotation{entsql.Table("monitor_chains")}
}

func (MonitorRequestEvent) Fields() []ent.Field {
	return []ent.Field{
		field.String("type").Default("").MaxLen(64),
		field.Enum("severity").
			Values("info", "warning").
			Default("info"),
		field.String("source").Default("").MaxLen(64),
		field.String("hash").NotEmpty().MaxLen(64),
		field.String("trace_hash").Default("").MaxLen(64),
		field.String("fingerprint").Default("").MaxLen(128),
		field.String("title").Default("").MaxLen(160),
		field.String("message").Default("").MaxLen(500),
		field.String("request_id").Default("").MaxLen(128),
		field.Int("api_key_id").Optional().Nillable(),
		field.String("api_key_name_snapshot").Default("").MaxLen(255),
		field.Int("user_id").Optional().Nillable(),
		field.String("user_email_snapshot").Default("").MaxLen(255),
		field.Int("group_id").Optional().Nillable(),
		field.Int("account_id").Optional().Nillable(),
		field.String("account_name_snapshot").Default("").MaxLen(255),
		field.String("platform").Default("").MaxLen(128),
		field.String("plugin_id").Default("").MaxLen(128),
		field.String("method").Default("").MaxLen(64),
		field.String("endpoint").Default("").MaxLen(256),
		field.String("model").Default("").MaxLen(128),
		field.Int("http_status").Optional().Nillable(),
		field.Int("upstream_status").Optional().Nillable(),
		field.String("error_code").Default("").MaxLen(64),
		field.Int64("duration_ms").Default(0),
		field.Time("started_at").Default(timeNow),
		field.Time("created_at").StorageKey("finished_at").Default(timeNow),
		field.Time("updated_at").Default(timeNow),
		field.Int("retry_count").Default(0),
		field.JSON("events", []monitoring.ChainEvent{}).Default([]monitoring.ChainEvent{}),
		field.Time("expires_at").Default(timeNow),
		field.JSON("detail", map[string]interface{}{}).
			Optional().
			Default(map[string]interface{}{}),
	}
}

// This is the highest-volume monitor table, so every index is paid on each
// insert. Only the listing order, the retention sweep and the filters that are
// actually exercised keep an index; the rest fall back to a sequential scan,
// which is acceptable for infrequent admin queries.
//
// Payloads are looked up by hash in monitor_traces. Each chain is one
// immutable observation; even reused task request IDs are not unique.
func (MonitorRequestEvent) Indexes() []ent.Index {
	return []ent.Index{
		index.Fields("created_at", "id").StorageKey("chain_finished_id"),
		index.Fields("started_at", "id").StorageKey("chain_started_id"),
		index.Fields("expires_at").StorageKey("chain_expiry"),
		index.Fields("request_id").StorageKey("chain_request_id"),
		index.Fields("api_key_id", "created_at").StorageKey("chain_key_finished"),
	}
}
