package schema

import (
	"entgo.io/ent"
	"entgo.io/ent/dialect"
	"entgo.io/ent/schema/edge"
	"entgo.io/ent/schema/field"
)

// APIKey API 密钥
type APIKey struct {
	ent.Schema
}

func (APIKey) Fields() []ent.Field {
	return []ent.Field{
		field.String("name").NotEmpty(),
		field.String("key_hint").Default(""),
		field.String("key_hash").NotEmpty().Sensitive(),
		field.String("key_encrypted").Optional().Sensitive(),
		field.JSON("ip_whitelist", []string{}).Optional(),
		field.JSON("ip_blacklist", []string{}).Optional(),
		field.Float("quota_usd").Default(0).SchemaType(map[string]string{dialect.Postgres: "decimal(20,8)"}),
		field.Float("used_quota").Default(0).
			SchemaType(map[string]string{dialect.Postgres: "decimal(20,8)"}).
			Comment("账面已用：累加 billed_cost（含 sell_rate markup）。end customer 看到的就是这个数字。"),
		field.Float("used_quota_actual").Default(0).
			SchemaType(map[string]string{dialect.Postgres: "decimal(20,8)"}).
			Comment("真实成本已用：累加 actual_cost。reseller 用于成本核算/利润计算，end customer 不可见。"),
		field.Float("sell_rate").Default(1).Min(0).Max(100).
			Comment("销售倍率：0 表示客户侧免费，1 表示不加价；billed_cost = actual_cost × sell_rate，不影响余额扣费"),
		field.Int("max_concurrency").Default(0).Min(0).
			Comment("API Key 级并发上限：同一把 key 同时在途的请求数。0 表示不限制（默认）。达到上限时返回 429 + apikey_concurrency_limit，保护单个客户端不因并发过高被自己打死或耗光上游账号的并发预算。"),
		field.Int("max_rpm").Default(0).Min(0).
			Comment("API Key 级总 RPM 上限：按固定分钟窗口统计所有请求数。0 表示不限制（默认）。"),
		field.Int("max_non_responses_rpm").Default(0).Min(0).
			Comment("API Key 级非 Responses 接口 RPM 上限：按固定分钟窗口统计非 Responses 请求数。0 表示不限制（默认）。"),
		field.Bool("balance_alert_enabled").Default(false).
			Comment("API Key 剩余额度邮件提醒开关。"),
		field.String("balance_alert_email").Default("").MaxLen(255).
			Comment("API Key 剩余额度提醒接收邮箱。"),
		field.Float("balance_alert_threshold").Default(0).
			Comment("API Key 剩余额度提醒阈值；0 表示关闭阈值触发。"),
		field.Bool("balance_alert_notified").Default(false).
			Comment("API Key 剩余额度提醒是否已发送，用于避免重复通知。"),
		field.Time("expires_at").Optional().Nillable(),
		field.Enum("status").Values("active", "disabled").Default("active"),
		field.Time("deleted_at").Optional().Nillable(),
		field.Time("created_at").Default(timeNow).Immutable(),
		field.Time("updated_at").Default(timeNow).UpdateDefault(timeNow),
	}
}

func (APIKey) Edges() []ent.Edge {
	return []ent.Edge{
		edge.From("user", User.Type).Ref("api_keys").Unique().Required(),
		edge.From("group", Group.Type).Ref("api_keys").Unique(),
		edge.To("usage_logs", UsageLog.Type),
	}
}
