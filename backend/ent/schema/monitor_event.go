package schema

import (
	"entgo.io/ent"
	"entgo.io/ent/dialect/entsql"
	"entgo.io/ent/schema"
	"entgo.io/ent/schema/field"
	"entgo.io/ent/schema/index"
)

// MonitorEvent records short-lived operational monitoring events.
type MonitorEvent struct {
	ent.Schema
}

func (MonitorEvent) Annotations() []schema.Annotation {
	return []schema.Annotation{entsql.Table("monitor_incidents")}
}

func (MonitorEvent) Fields() []ent.Field {
	return []ent.Field{
		field.Enum("type").
			Values("scheduler_error", "upstream_account_error", "plugin_error", "task_error", "system_error"),
		field.Enum("severity").
			Values("info", "warning", "error", "critical").
			Default("warning"),
		field.Enum("status").
			Values("active", "resolved").
			Default("active"),
		field.Enum("recovery_mode").
			Values("none", "manual", "success", "external").
			Default("none"),
		field.String("source").Default("").MaxLen(64),
		field.String("subject_type").Default("").MaxLen(64),
		field.String("subject_id").Default("").MaxLen(128),
		field.String("hash").NotEmpty().MaxLen(64),
		field.String("title").Default("").MaxLen(160),
		field.String("message").Default("").MaxLen(500),
		field.Int("account_id").Optional().Nillable(),
		field.String("account_name_snapshot").Default("").MaxLen(255),
		field.String("platform").Default("").MaxLen(128),
		field.String("plugin_id").Default("").MaxLen(128),
		field.String("task_type").Default("").MaxLen(128),
		field.String("error_code").Default("").MaxLen(64),
		field.Int64("occurrences").Default(1),
		field.Time("created_at").Default(timeNow),
		field.Time("updated_at").Default(timeNow),
		field.Time("resolved_at").Optional().Nillable(),
		field.Time("auto_resolve_at").Optional().Nillable(),
		field.Time("expires_at").Default(timeNow),
		field.JSON("detail", map[string]interface{}{}).
			Optional().
			Default(map[string]interface{}{}),
	}
}

// Only background incidents are mutable. Repeated observations retain first_seen.
func (MonitorEvent) Indexes() []ent.Index {
	return []ent.Index{
		index.Fields("updated_at", "id").StorageKey("incident_recent"),
		index.Fields("status", "severity").StorageKey("incident_status_severity"),
		index.Fields("source", "updated_at").StorageKey("incident_source_recent"),
		index.Fields("hash").Unique().StorageKey("incident_active_hash").Annotations(entsql.IndexWhere("status = 'active'")),
		index.Fields("status", "auto_resolve_at").StorageKey("incident_recovery"),
		index.Fields("expires_at").StorageKey("incident_expiry"),
	}
}
