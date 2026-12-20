package store

import (
	"context"
	stdsql "database/sql"
	"encoding/json/v2"
	"time"

	"github.com/lib/pq"

	"entgo.io/ent/dialect"
	"entgo.io/ent/dialect/sql"
	"entgo.io/ent/dialect/sql/sqljson"

	"github.com/DevilGenius/airgate-core/ent"
	entmonitorrequestevent "github.com/DevilGenius/airgate-core/ent/monitorrequestevent"
	appmonitor "github.com/DevilGenius/airgate-core/internal/app/monitor"
)

// InsertRequestBatch appends request monitor events. Hashes are
// classification keys only, not uniqueness keys.
func (s *MonitorStore) InsertRequestBatch(ctx context.Context, events []appmonitor.QueuedRequestEvent) error {
	if s == nil || s.db == nil || len(events) == 0 {
		return nil
	}
	// Keep small batches to a single statement. Amortize the transaction
	// and COPY handshake for larger flushes on the production pq driver.
	driver := s.db.Driver()
	if d, ok := driver.(*sql.Driver); ok && len(events) >= 32 && d.Dialect() == dialect.Postgres {
		if _, ok := d.DB().Driver().(*pq.Driver); ok {
			return copyMonitorRequests(ctx, d.DB(), events)
		}
	}
	insert := sql.Dialect(driver.Dialect()).Insert(entmonitorrequestevent.Table).Columns(requestColumns...)
	count := 0
	for i := range events {
		if events[i].Hash == "" {
			continue
		}
		values, err := requestValues(&events[i])
		if err != nil {
			return err
		}
		insert.Values(values...)
		count++
	}
	if count == 0 {
		return nil
	}
	query, args := insert.Query()
	var result sql.Result
	return driver.Exec(ctx, query, args, &result)
}

var requestColumns = []string{
	"type", "severity", "source", "hash", "trace_hash", "fingerprint", "title", "message", "request_id",
	"api_key_id", "api_key_name_snapshot", "user_id", "user_email_snapshot", "group_id", "account_id", "account_name_snapshot",
	"platform", "plugin_id", "method", "endpoint", "model", "http_status", "upstream_status", "error_code", "duration_ms", "started_at", "finished_at", "updated_at", "retry_count", "events", "expires_at", "detail"}

func requestValues(e *appmonitor.QueuedRequestEvent) ([]any, error) {
	if err := entmonitorrequestevent.SeverityValidator(entmonitorrequestevent.Severity(e.Severity)); err != nil {
		return nil, err
	}
	events, err := json.Marshal(e.Events)
	if err != nil {
		return nil, err
	}
	raw, err := json.Marshal(e.Detail)
	if err != nil {
		return nil, err
	}
	return []any{e.Type, e.Severity, e.Source, e.Hash, e.TraceHash, e.Fingerprint, e.Title, e.Message, e.RequestID,
		e.APIKeyID, e.APIKeyNameSnapshot, e.UserID, e.UserEmailSnapshot, e.GroupID, e.AccountID, e.AccountNameSnapshot,
		e.Platform, e.PluginID, e.Method, e.Endpoint, e.Model, e.HTTPStatus, e.UpstreamStatus, e.ErrorCode, e.DurationMS, e.StartedAt, e.CreatedAt, e.UpdatedAt, e.RetryCount, string(events), e.ExpiresAt, string(raw)}, nil
}

func copyMonitorRequests(ctx context.Context, db *stdsql.DB, events []appmonitor.QueuedRequestEvent) error {
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	stmt, err := tx.PrepareContext(ctx, pq.CopyIn(entmonitorrequestevent.Table, requestColumns...))
	if err != nil {
		return err
	}
	defer func() { _ = stmt.Close() }()
	for i := range events {
		if events[i].Hash == "" {
			continue
		}
		values, err := requestValues(&events[i])
		if err != nil {
			return err
		}
		if _, err = stmt.ExecContext(ctx, values...); err != nil {
			return err
		}
	}
	if _, err = stmt.ExecContext(ctx); err != nil {
		return err
	}
	if err = stmt.Close(); err != nil {
		return err
	}
	return tx.Commit()
}

// ListRequests orders by chain finish (or start) and breaks ties by ID.
func (s *MonitorStore) ListRequests(ctx context.Context, filter appmonitor.RequestListFilter) (appmonitor.RequestListResult, error) {
	if s == nil || s.db == nil {
		return appmonitor.RequestListResult{}, nil
	}
	limit := filter.Limit
	if limit <= 0 {
		limit = 50
	}
	if limit > 100 {
		limit = 100
	}
	query := s.db.MonitorRequestEvent.Query().Where(entmonitorrequestevent.TypeIn("succeeded", "failed", "rejected", "canceled"))
	if filter.ID > 0 {
		query = query.Where(entmonitorrequestevent.IDEQ(filter.ID))
	}
	if filter.RequestID != "" {
		query = query.Where(entmonitorrequestevent.RequestIDEQ(filter.RequestID))
	}
	query = applyMonitorRequestListFilter(query, filter)
	orderField := entmonitorrequestevent.FieldCreatedAt
	if filter.Sort == "started_at" {
		orderField = entmonitorrequestevent.FieldStartedAt
	}
	if filter.Cursor != nil && !filter.Cursor.CreatedAt.IsZero() && filter.Cursor.ID > 0 {
		stamp, id := filter.Cursor.CreatedAt, filter.Cursor.ID
		query = query.Where(func(s *sql.Selector) {
			col := s.C(orderField)
			s.Where(sql.Or(sql.LT(col, stamp), sql.And(sql.EQ(col, stamp), sql.LT(s.C("id"), id))))
		})
	}
	if filter.Compact {
		// Select the columns rendered by the monitor request table without loading the execution journal.
		query.Select("type", "severity", "source", "trace_hash", "fingerprint", "title", "message", "request_id", "api_key_id", "api_key_name_snapshot", "user_id", "user_email_snapshot", "group_id", "account_id", "account_name_snapshot", "platform", "plugin_id", "method", "endpoint", "model", "http_status", "upstream_status", "error_code", "duration_ms", "started_at", "finished_at", "updated_at", "retry_count", "events", "expires_at")
		query.Order(func(sel *sql.Selector) {
			const fields = `('attempt_count',detail->'attempt_count','retry_count',detail->'retry_count','total_attempts',coalesce(detail->'total_attempts',detail->'attempt_count'),'total_retries',coalesce(detail->'total_retries',detail->'retry_count'),'stage',detail->'stage','protocol',detail->'protocol','execution_model',detail->'execution_model','outcome_kind',detail->'outcome_kind','reason',detail->'reason','group_name',detail->'group_name','errors',detail->'errors','steps',detail->'steps','trace_dropped',detail->'trace_dropped')`
			detail := `json_object` + fields
			if sel.Dialect() == dialect.Postgres {
				detail = `json_build_object` + fields
			}
			sel.AppendSelectExprAs(sql.Raw(detail), "detail")
		})
	}
	rows, err := query.
		Order(ent.Desc(orderField), ent.Desc(entmonitorrequestevent.FieldID)).
		Limit(limit + 1).
		All(ctx)
	if err != nil {
		return appmonitor.RequestListResult{}, err
	}
	hasMore := len(rows) > limit
	if hasMore {
		rows = rows[:limit]
	}
	items := make([]appmonitor.RequestEvent, 0, len(rows))
	for _, row := range rows {
		items = append(items, mapMonitorRequestEvent(row))
	}
	if !filter.Compact {
		if err := s.loadExecutions(ctx, items); err != nil {
			return appmonitor.RequestListResult{}, err
		}
	}
	var next *appmonitor.RequestListCursor
	if hasMore && len(rows) > 0 {
		last := rows[len(rows)-1]
		stamp := last.CreatedAt
		if filter.Sort == "started_at" {
			stamp = last.StartedAt
		}
		next = &appmonitor.RequestListCursor{
			CreatedAt: stamp,
			ID:        last.ID,
		}
	}
	return appmonitor.RequestListResult{
		List:       items,
		HasMore:    hasMore,
		NextCursor: next,
	}, nil
}

// ClearRequestEvents deletes request monitor rows. A nil before value clears all rows.
func (s *MonitorStore) ClearRequestEvents(ctx context.Context, before *time.Time) (int, error) {
	if s == nil || s.db == nil {
		return 0, nil
	}
	delete := s.db.MonitorRequestEvent.Delete()
	if before != nil && !before.IsZero() {
		delete = delete.Where(entmonitorrequestevent.CreatedAtLT(*before))
	}
	return delete.Exec(ctx)
}

// CleanupExpiredRequests deletes expired request monitor events.
func (s *MonitorStore) CleanupExpiredRequests(ctx context.Context, cutoff time.Time, batchSize int) (int, error) {
	if s == nil || s.db == nil {
		return 0, nil
	}
	if batchSize <= 0 {
		batchSize = 500
	}
	ids, err := s.db.MonitorRequestEvent.Query().
		Where(entmonitorrequestevent.ExpiresAtLT(cutoff)).
		Order(ent.Asc(entmonitorrequestevent.FieldExpiresAt), ent.Asc(entmonitorrequestevent.FieldID)).
		Limit(batchSize).
		IDs(ctx)
	if err != nil {
		return 0, err
	}
	if len(ids) == 0 {
		return 0, nil
	}
	return s.db.MonitorRequestEvent.Delete().
		Where(entmonitorrequestevent.IDIn(ids...)).
		Exec(ctx)
}

func applyMonitorRequestListFilter(query *ent.MonitorRequestEventQuery, filter appmonitor.RequestListFilter) *ent.MonitorRequestEventQuery {
	if values := splitMonitorFilterValues(filter.Severity); len(values) > 0 {
		if len(values) == 1 {
			query = query.Where(entmonitorrequestevent.SeverityEQ(entmonitorrequestevent.Severity(values[0])))
		} else {
			severities := make([]entmonitorrequestevent.Severity, 0, len(values))
			for _, value := range values {
				severities = append(severities, entmonitorrequestevent.Severity(value))
			}
			query = query.Where(entmonitorrequestevent.SeverityIn(severities...))
		}
	}
	if values := splitMonitorFilterValues(filter.Type); len(values) > 0 {
		if len(values) == 1 {
			query = query.Where(entmonitorrequestevent.TypeEQ(values[0]))
		} else {
			query = query.Where(entmonitorrequestevent.TypeIn(values...))
		}
	}
	if values := splitMonitorFilterValues(filter.Source); len(values) > 0 {
		query = query.Where(entmonitorrequestevent.SourceIn(values...))
	}
	if filter.APIKeyID != nil {
		query = query.Where(entmonitorrequestevent.APIKeyIDEQ(*filter.APIKeyID))
	}
	if filter.UserID != nil {
		query = query.Where(entmonitorrequestevent.UserIDEQ(*filter.UserID))
	}
	if filter.GroupID != nil {
		query = query.Where(entmonitorrequestevent.GroupIDEQ(*filter.GroupID))
	}
	if filter.AccountID != nil {
		query = query.Where(entmonitorrequestevent.Or(entmonitorrequestevent.AccountIDEQ(*filter.AccountID), func(s *sql.Selector) {
			s.Where(sqljson.ValueContains(entmonitorrequestevent.FieldDetail, *filter.AccountID, sqljson.Path("prior_accounts")))
		}))
	}
	if filter.Platform != "" {
		query = query.Where(entmonitorrequestevent.PlatformEQ(filter.Platform))
	}
	if filter.PluginID != "" {
		query = query.Where(entmonitorrequestevent.PluginIDEQ(filter.PluginID))
	}
	if filter.Method != "" {
		query = query.Where(entmonitorrequestevent.MethodEQ(filter.Method))
	}
	if filter.Endpoint != "" {
		query = query.Where(entmonitorrequestevent.EndpointEQ(filter.Endpoint))
	}
	if filter.Model != "" {
		query = query.Where(entmonitorrequestevent.ModelEQ(filter.Model))
	}
	if filter.HTTPStatus != "" {
		query = applyMonitorHTTPStatusFilter(query, filter.HTTPStatus)
	}
	if filter.UpstreamStatus != nil {
		query = query.Where(entmonitorrequestevent.Or(entmonitorrequestevent.UpstreamStatusEQ(*filter.UpstreamStatus), func(s *sql.Selector) {
			s.Where(sqljson.ValueContains(entmonitorrequestevent.FieldDetail, *filter.UpstreamStatus, sqljson.Path("prior_statuses")))
		}))
	}
	if filter.ErrorCode != "" {
		query = query.Where(entmonitorrequestevent.ErrorCodeEQ(filter.ErrorCode))
	}
	query = filterChains(query, filter)
	if filter.From != nil && filter.Sort != "started_at" {
		query = query.Where(entmonitorrequestevent.CreatedAtGTE(*filter.From))
	}
	if filter.To != nil && filter.Sort != "started_at" {
		query = query.Where(entmonitorrequestevent.CreatedAtLTE(*filter.To))
	}
	return query
}

func setMonitorRequestCreateFields(create *ent.MonitorRequestEventCreate, event appmonitor.QueuedRequestEvent) *ent.MonitorRequestEventCreate {
	return create.
		SetType(event.Type).
		SetSeverity(entmonitorrequestevent.Severity(event.Severity)).
		SetSource(event.Source).
		SetHash(event.Hash).
		SetTraceHash(event.TraceHash).
		SetFingerprint(event.Fingerprint).
		SetTitle(event.Title).
		SetMessage(event.Message).
		SetRequestID(event.RequestID).
		SetNillableAPIKeyID(event.APIKeyID).
		SetAPIKeyNameSnapshot(event.APIKeyNameSnapshot).
		SetNillableUserID(event.UserID).
		SetUserEmailSnapshot(event.UserEmailSnapshot).
		SetNillableGroupID(event.GroupID).
		SetNillableAccountID(event.AccountID).
		SetAccountNameSnapshot(event.AccountNameSnapshot).
		SetPlatform(event.Platform).
		SetPluginID(event.PluginID).
		SetMethod(event.Method).
		SetEndpoint(event.Endpoint).
		SetModel(event.Model).
		SetNillableHTTPStatus(event.HTTPStatus).
		SetNillableUpstreamStatus(event.UpstreamStatus).
		SetErrorCode(event.ErrorCode).
		SetDurationMs(event.DurationMS).
		SetStartedAt(event.StartedAt).
		SetUpdatedAt(event.UpdatedAt).
		SetRetryCount(event.RetryCount).
		SetEvents(event.Events).
		SetCreatedAt(event.CreatedAt).
		SetExpiresAt(event.ExpiresAt).
		SetDetail(event.Detail)
}

func mapMonitorRequestEvent(row *ent.MonitorRequestEvent) appmonitor.RequestEvent {
	if row == nil {
		return appmonitor.RequestEvent{}
	}
	detail := row.Detail
	if detail == nil {
		detail = map[string]interface{}{}
	}
	return appmonitor.RequestEvent{
		StartedAt: row.StartedAt, UpdatedAt: row.UpdatedAt, RetryCount: row.RetryCount, Events: row.Events,
		ID:                  row.ID,
		Type:                row.Type,
		Severity:            string(row.Severity),
		Source:              row.Source,
		Hash:                row.Hash,
		TraceHash:           row.TraceHash,
		Fingerprint:         row.Fingerprint,
		Title:               row.Title,
		Message:             row.Message,
		RequestID:           row.RequestID,
		APIKeyID:            row.APIKeyID,
		APIKeyNameSnapshot:  row.APIKeyNameSnapshot,
		UserID:              row.UserID,
		UserEmailSnapshot:   row.UserEmailSnapshot,
		GroupID:             row.GroupID,
		AccountID:           row.AccountID,
		AccountNameSnapshot: row.AccountNameSnapshot,
		Platform:            row.Platform,
		PluginID:            row.PluginID,
		Method:              row.Method,
		Endpoint:            row.Endpoint,
		Model:               row.Model,
		HTTPStatus:          row.HTTPStatus,
		UpstreamStatus:      row.UpstreamStatus,
		ErrorCode:           row.ErrorCode,
		DurationMS:          row.DurationMs,
		CreatedAt:           row.CreatedAt,
		ExpiresAt:           row.ExpiresAt,
		Detail:              detail,
	}
}
