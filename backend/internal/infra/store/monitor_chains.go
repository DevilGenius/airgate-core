package store

import (
	"encoding/json/v2"

	"entgo.io/ent/dialect"
	"entgo.io/ent/dialect/sql"

	"github.com/DevilGenius/airgate-core/ent"
	chain "github.com/DevilGenius/airgate-core/ent/monitorrequestevent"
	appmonitor "github.com/DevilGenius/airgate-core/internal/app/monitor"
)

func filterChains(query *ent.MonitorRequestEventQuery, filter appmonitor.RequestListFilter) *ent.MonitorRequestEventQuery {
	if filter.Sort == "started_at" {
		if filter.From != nil {
			query.Where(chain.StartedAtGTE(*filter.From))
		}
		if filter.To != nil {
			query.Where(chain.StartedAtLTE(*filter.To))
		}
	}
	if filter.Retried || filter.Execution == "retried" {
		query.Where(chain.RetryCountGT(0))
	}
	switch filter.Execution {
	case "not_retried":
		query.Where(chain.RetryCountEQ(0), func(s *sql.Selector) {
			s.Where(sql.P(func(b *sql.Builder) {
				if s.Dialect() == dialect.Postgres {
					b.WriteString("coalesce((detail->>'attempt_count')::int, 0) > 0")
				} else {
					b.WriteString("coalesce(CAST(json_extract(detail, '$.attempt_count') AS INTEGER), 0) > 0")
				}
			}))
		})
	case "no_upstream":
		query.Where(func(s *sql.Selector) {
			s.Where(sql.P(func(b *sql.Builder) {
				if s.Dialect() == dialect.Postgres {
					b.WriteString("coalesce((detail->>'attempt_count')::int, 0) = 0")
				} else {
					b.WriteString("coalesce(CAST(json_extract(detail, '$.attempt_count') AS INTEGER), 0) = 0")
				}
			}))
		})
	}
	if kind := filter.EventKind; kind != "" {
		query.Where(func(s *sql.Selector) {
			s.Where(sql.P(func(b *sql.Builder) {
				if kind == "none" {
					if s.Dialect() == dialect.Postgres {
						b.WriteString("events = '[]'::jsonb")
					} else {
						b.WriteString("json_array_length(events) = 0")
					}
				} else if s.Dialect() == dialect.Postgres {
					value, _ := json.Marshal([]map[string]string{{"kind": kind}})
					b.WriteString("events @> ").Arg(string(value)).WriteString("::jsonb")
				} else {
					b.WriteString("EXISTS (SELECT 1 FROM json_each(events) e WHERE json_extract(e.value,'$.kind') = ").Arg(kind).WriteString(")")
				}
			}))
		})
	}
	if text := filter.Search; text != "" {
		query.Where(chain.Or(chain.ModelContainsFold(text), chain.RequestIDContainsFold(text), chain.APIKeyNameSnapshotContainsFold(text), chain.AccountNameSnapshotContainsFold(text), chain.ErrorCodeContainsFold(text), chain.MessageContainsFold(text), func(s *sql.Selector) {
			s.Where(sql.P(func(b *sql.Builder) {
				b.WriteString("lower(cast(detail->'steps' as text)) LIKE lower(").Arg("%" + text + "%").WriteString(")")
			}))
		}))
	}
	return query
}
