package store

import (
	"context"
	"encoding/json/v2"
	"fmt"
	"strings"
	"time"

	"entgo.io/ent/dialect"
	entsql "entgo.io/ent/dialect/sql"

	appmonitor "github.com/DevilGenius/airgate-core/internal/app/monitor"
	"github.com/DevilGenius/airgate-core/internal/requestmonitoring"
	"github.com/DevilGenius/airgate-sdk/metering"
)

// Aggregate the bounded projection, not a join which multiplies ingress calls
// by their number of attempts. No per-request ledger lookup on the hot path.
func (s *MonitorStore) RequestSummary(ctx context.Context) (out appmonitor.RequestSummary, err error) {
	if s == nil || s.db == nil {
		return out, nil
	}
	arrayLength := "jsonb_array_length"
	if s.db.Driver().Dialect() == dialect.SQLite {
		arrayLength = "json_array_length"
	}
	query := `SELECT count(*),
 count(*) FILTER (WHERE type='succeeded'), count(*) FILTER (WHERE type='failed'),
 count(*) FILTER (WHERE type='rejected'), count(*) FILTER (WHERE type='canceled'),
 coalesce(sum(CAST(detail->>'attempt_count' AS bigint)),0),
 coalesce(sum(CAST(detail->>'completed_count' AS bigint)),0),
 coalesce(sum(CAST(detail->>'retry_count' AS bigint)),0),
 coalesce(sum(CAST(detail->>'repair_count' AS bigint)),0),
 coalesce(sum(CAST(detail->>'blocked_count' AS bigint)),0),
 coalesce(sum(` + arrayLength + `(events)),0)
 FROM monitor_chains WHERE finished_at >= $1 AND type IN ('succeeded','failed','rejected','canceled')`
	var rows entsql.Rows
	if err = s.db.Driver().Query(ctx, query, []any{time.Now().UTC().Add(-time.Hour)}, &rows); err != nil {
		return out, err
	}
	defer func() { _ = rows.Close() }()
	if rows.Next() {
		err = rows.Scan(&out.Requests, &out.Succeeded, &out.Failed, &out.Rejected, &out.Canceled, &out.Attempts, &out.Completed, &out.Retries, &out.Repairs, &out.Blocked, &out.Events)
	}
	if err != nil {
		return out, err
	}
	return out, rows.Err()
}

// loadExecutions reads one page in one query. The journal is authoritative for
// outcomes and current settlement (including subsequent reconciliation).
func (s *MonitorStore) loadExecutions(ctx context.Context, items []appmonitor.RequestEvent) error {
	roots := make(map[string]*appmonitor.RequestEvent, len(items))
	refs := make(map[string]*appmonitor.ExecutionAttempt, len(items))
	args := make([]any, 0, len(items))
	params := make([]string, 0, len(items))
	for i := range items {
		e := &items[i]
		raw := e.Detail["attempt_refs"]
		delete(e.Detail, "attempt_refs")
		if e.Detail["journal_started"] != true || e.RequestID == "" {
			continue
		}
		// Ent already decoded detail. Do not marshal and parse the same data
		// again for each row. A root without a dispatch has null references.
		links, ok := raw.([]any)
		if raw != nil && !ok || len(links) > 32 {
			return fmt.Errorf("invalid monitor attempt list for event %d", e.ID)
		}
		e.Attempts = make([]appmonitor.ExecutionAttempt, len(links))
		for j, value := range links {
			fields, _ := value.(map[string]any)
			id, _ := fields["attempt_id"].(string)
			kind, _ := fields["kind"].(string)
			duration, durationOK := fields["duration_ms"].(float64)
			committed, committedOK := fields["committed"].(bool)
			completed, completedOK := fields["completed"].(bool)
			if id == "" || kind == "" || !durationOK || !committedOK || !completedOK {
				return fmt.Errorf("invalid monitor attempt for event %d", e.ID)
			}
			e.Attempts[j].AttemptRef = requestmonitoring.AttemptRef{ID: id, Kind: kind, DurationMS: int64(duration), Committed: committed, Completed: completed}
			refs[id] = &e.Attempts[j]
		}
		roots[e.RequestID] = e
		args = append(args, e.RequestID)
		params = append(params, fmt.Sprintf("$%d", len(args)))
	}
	if len(args) == 0 {
		return nil
	}
	query := `SELECT r.request_id,r.state,coalesce(a.attempt_id,''),coalesce(a.state,''),
 coalesce(a.identity->>'RouteID',''),coalesce(a.identity->>'Layer','0'),
 coalesce(a.identity->>'Platform',''),coalesce(a.identity->>'AccountID',''),
 coalesce(a.identity->'Interface'->>'protocol',''),coalesce(a.identity->>'EffectiveModel',''),coalesce(a.identity->>'ExecutionModel',''),
 coalesce(a.outcome->>'status',''),coalesce(a.outcome->>'evidence',''),
 coalesce(a.outcome->'failure'->>'Class',''),coalesce(a.outcome->'failure'->>'Scope',''),
 coalesce(a.outcome->'failure'->>'http_status','0'),coalesce(a.outcome->>'timing','{}'),coalesce(a.outcome->>'usage','{}')
 FROM routing_execution_requests r LEFT JOIN routing_execution_attempts a ON a.request_id=r.request_id
 WHERE r.request_id IN (` + strings.Join(params, ",") + ")"
	var rows entsql.Rows
	if err := s.db.Driver().Query(ctx, query, args, &rows); err != nil {
		return err
	}
	defer func() { _ = rows.Close() }()
	for rows.Next() {
		var id, state string
		var a appmonitor.ExecutionAttempt
		var timing, usage []byte
		if err := rows.Scan(&id, &state, &a.ID, &a.MeterState, &a.RouteID, &a.Layer, &a.Platform, &a.AccountID, &a.Protocol, &a.EffectiveModel, &a.ExecutionModel, &a.Status, &a.Evidence, &a.FailureClass, &a.FailureScope, &a.HTTPStatus, &timing, &usage); err != nil {
			return err
		}
		roots[id].Settlement = state
		ref := refs[a.ID]
		if ref == nil {
			continue
		} // account admission, not an Execute
		a.AttemptRef = ref.AttemptRef
		if err := json.Unmarshal(timing, &a.Timing); err != nil {
			return err
		}
		var measurement metering.Measurement
		if err := json.Unmarshal(usage, &measurement); err != nil {
			return err
		}
		a.MeterScheme = measurement.Scheme
		for _, item := range measurement.Items {
			a.Usage = append(a.Usage, item.Dimensions)
		}
		*ref = a
	}
	return rows.Err()
}
