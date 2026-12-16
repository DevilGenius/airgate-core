package store

import (
	"context"
	"encoding/json/v2"
	"sort"
	"time"

	"entgo.io/ent/dialect/sql"

	"github.com/DevilGenius/airgate-core/ent"
	entmonitorevent "github.com/DevilGenius/airgate-core/ent/monitorevent"
	"github.com/DevilGenius/airgate-core/ent/predicate"
	appmonitor "github.com/DevilGenius/airgate-core/internal/app/monitor"
	"github.com/DevilGenius/airgate-core/internal/monitoring"
)

const (
	monitorSummaryTopLimit    = 5
	monitorSummaryRecentLimit = 10
	monitorSummaryShortWindow = 5 * time.Minute
	monitorSummaryLongWindow  = time.Hour
)

// MonitorStore persists temporary monitor events with Ent.
type MonitorStore struct {
	db *ent.Client
}

// NewMonitorStore creates a monitor event store.
func NewMonitorStore(db *ent.Client) *MonitorStore {
	return &MonitorStore{db: db}
}

// InsertBatch records monitor events. Active rows are coalesced by hash so a
// persistent fault updates one row instead of producing repeated active alerts.
func (s *MonitorStore) InsertBatch(ctx context.Context, events []appmonitor.QueuedEvent) error {
	if s == nil || s.db == nil || len(events) == 0 {
		return nil
	}
	for _, event := range events {
		if event.Hash == "" {
			continue
		}
		// The partial unique index serializes concurrent writers across nodes.
		// A recovery closes that occurrence; the next failure opens a new one.
		const upsert = `INSERT INTO monitor_incidents AS i
 (type,severity,status,recovery_mode,source,subject_type,subject_id,hash,title,message,account_id,account_name_snapshot,platform,plugin_id,task_type,error_code,created_at,updated_at,auto_resolve_at,expires_at,detail)
 VALUES ($1,$2,'active',$3,$4,$5,$6,$7,$8,$9,$10,$11,$12,$13,$14,$15,$16,$17,$18,$19,$20)
 ON CONFLICT (hash) WHERE status='active' DO UPDATE SET
 occurrences=i.occurrences+1,
 created_at=CASE WHEN excluded.created_at<i.created_at THEN excluded.created_at ELSE i.created_at END,
 updated_at=CASE WHEN excluded.updated_at>i.updated_at THEN excluded.updated_at ELSE i.updated_at END,
 expires_at=CASE WHEN excluded.expires_at>i.expires_at THEN excluded.expires_at ELSE i.expires_at END,
 severity=excluded.severity,recovery_mode=excluded.recovery_mode,title=excluded.title,
 message=excluded.message,account_name_snapshot=excluded.account_name_snapshot,
 auto_resolve_at=excluded.auto_resolve_at,detail=excluded.detail`
		detail, err := json.Marshal(event.Detail)
		if err != nil {
			return err
		}
		args := []any{event.Type, event.Severity, defaultMonitorRecoveryMode(event.RecoveryMode), event.Source, event.SubjectType, event.SubjectID, event.Hash, event.Title, event.Message, event.AccountID, event.AccountNameSnapshot, event.Platform, event.PluginID, event.TaskType, event.ErrorCode, event.CreatedAt, event.UpdatedAt, event.AutoResolveAt, event.ExpiresAt, string(detail)}
		var result sql.Result
		if err := s.db.Driver().Exec(ctx, upsert, args, &result); err != nil {
			return err
		}
	}
	return nil
}

// ResolveBySubject marks matching active events as resolved.
func (s *MonitorStore) ResolveBySubject(ctx context.Context, query monitoring.ResolveQuery) error {
	if s == nil || s.db == nil {
		return nil
	}
	preds := monitorResolvePredicates(query)
	if len(preds) == 0 {
		return nil
	}
	preds = append([]predicate.MonitorEvent{entmonitorevent.StatusEQ(entmonitorevent.StatusActive)}, preds...)
	preds = append(preds,
		entmonitorevent.SeverityIn(entmonitorevent.SeverityError, entmonitorevent.SeverityCritical),
		entmonitorevent.RecoveryModeIn(entmonitorevent.RecoveryModeManual, entmonitorevent.RecoveryModeSuccess),
	)
	_, err := s.db.MonitorEvent.Update().
		Where(preds...).
		SetStatus(entmonitorevent.StatusResolved).
		SetResolvedAt(time.Now()).
		ClearAutoResolveAt().
		Save(ctx)
	return err
}

// Get returns one monitor event by id.
func (s *MonitorStore) Get(ctx context.Context, id int) (appmonitor.Event, error) {
	if s == nil || s.db == nil || id <= 0 {
		return appmonitor.Event{}, appmonitor.ErrEventNotFound
	}
	row, err := s.db.MonitorEvent.Get(ctx, id)
	if ent.IsNotFound(err) {
		return appmonitor.Event{}, appmonitor.ErrEventNotFound
	}
	if err != nil {
		return appmonitor.Event{}, err
	}
	return mapMonitorEvent(row), nil
}

// Resolve marks one monitor event resolved.
func (s *MonitorStore) Resolve(ctx context.Context, id int) error {
	if s == nil || s.db == nil || id <= 0 {
		return appmonitor.ErrEventNotFound
	}
	now := time.Now()
	err := s.db.MonitorEvent.UpdateOneID(id).
		Where(
			entmonitorevent.StatusEQ(entmonitorevent.StatusActive),
			entmonitorevent.SeverityIn(entmonitorevent.SeverityError, entmonitorevent.SeverityCritical),
			entmonitorevent.RecoveryModeIn(entmonitorevent.RecoveryModeManual, entmonitorevent.RecoveryModeSuccess),
		).
		SetStatus(entmonitorevent.StatusResolved).
		SetResolvedAt(now).
		ClearAutoResolveAt().
		Exec(ctx)
	if ent.IsNotFound(err) {
		return appmonitor.ErrEventNotFound
	}
	return err
}

// AutoResolveDue resolves active events whose quiet window has expired.
func (s *MonitorStore) AutoResolveDue(ctx context.Context, now time.Time, batchSize int) (int, error) {
	if s == nil || s.db == nil {
		return 0, nil
	}
	if batchSize <= 0 {
		batchSize = 500
	}
	events, err := s.db.MonitorEvent.Query().
		Where(
			entmonitorevent.StatusEQ(entmonitorevent.StatusActive),
			entmonitorevent.SeverityIn(entmonitorevent.SeverityError, entmonitorevent.SeverityCritical),
			entmonitorevent.RecoveryModeIn(entmonitorevent.RecoveryModeManual, entmonitorevent.RecoveryModeSuccess),
			entmonitorevent.AutoResolveAtNotNil(),
			entmonitorevent.AutoResolveAtLTE(now),
		).
		Order(ent.Asc(entmonitorevent.FieldAutoResolveAt), ent.Asc(entmonitorevent.FieldID)).
		Limit(batchSize).
		All(ctx)
	if err != nil {
		return 0, err
	}
	resolved := 0
	for _, event := range events {
		resolvedAt := now
		if event.AutoResolveAt != nil {
			resolvedAt = *event.AutoResolveAt
		}
		err := s.db.MonitorEvent.UpdateOneID(event.ID).
			Where(
				entmonitorevent.StatusEQ(entmonitorevent.StatusActive),
				entmonitorevent.SeverityIn(entmonitorevent.SeverityError, entmonitorevent.SeverityCritical),
				entmonitorevent.RecoveryModeIn(entmonitorevent.RecoveryModeManual, entmonitorevent.RecoveryModeSuccess),
			).
			SetStatus(entmonitorevent.StatusResolved).
			SetResolvedAt(resolvedAt).
			Exec(ctx)
		if err != nil {
			if ent.IsNotFound(err) {
				continue
			}
			return resolved, err
		}
		resolved++
	}
	return resolved, nil
}

// ClearEvents deletes monitor incident/event rows. A nil before value clears all rows.
func (s *MonitorStore) ClearEvents(ctx context.Context, before *time.Time) (int, error) {
	if s == nil || s.db == nil {
		return 0, nil
	}
	del := s.db.MonitorEvent.Delete()
	if before != nil && !before.IsZero() {
		del = del.Where(entmonitorevent.CreatedAtLT(*before))
	}
	return del.Exec(ctx)
}

// CleanupExpired deletes expired monitor events.
func (s *MonitorStore) CleanupExpired(ctx context.Context, cutoff time.Time, batchSize int) (int, error) {
	if s == nil || s.db == nil {
		return 0, nil
	}
	if batchSize <= 0 {
		batchSize = 500
	}
	ids, err := s.db.MonitorEvent.Query().
		Where(entmonitorevent.ExpiresAtLT(cutoff)).
		Order(ent.Asc(entmonitorevent.FieldExpiresAt), ent.Asc(entmonitorevent.FieldID)).
		Limit(batchSize).
		IDs(ctx)
	if err != nil {
		return 0, err
	}
	if len(ids) == 0 {
		return 0, nil
	}
	return s.db.MonitorEvent.Delete().
		Where(entmonitorevent.IDIn(ids...)).
		Exec(ctx)
}

// List returns a stable cursor page ordered by updated_at desc, id desc.
func (s *MonitorStore) List(ctx context.Context, filter appmonitor.ListFilter) (appmonitor.ListResult, error) {
	if s == nil || s.db == nil {
		return appmonitor.ListResult{}, nil
	}
	limit := filter.Limit
	if limit <= 0 {
		limit = 50
	}
	if limit > 100 {
		limit = 100
	}
	query := s.db.MonitorEvent.Query()
	query = applyMonitorListFilter(query, filter)
	if filter.Cursor != nil && !filter.Cursor.UpdatedAt.IsZero() && filter.Cursor.ID > 0 {
		query = query.Where(entmonitorevent.Or(
			entmonitorevent.UpdatedAtLT(filter.Cursor.UpdatedAt),
			entmonitorevent.And(
				entmonitorevent.UpdatedAtEQ(filter.Cursor.UpdatedAt),
				entmonitorevent.IDLT(filter.Cursor.ID),
			),
		))
	}
	rows, err := query.
		Order(ent.Desc(entmonitorevent.FieldUpdatedAt), ent.Desc(entmonitorevent.FieldID)).
		Limit(limit + 1).
		All(ctx)
	if err != nil {
		return appmonitor.ListResult{}, err
	}
	hasMore := len(rows) > limit
	if hasMore {
		rows = rows[:limit]
	}
	items := make([]appmonitor.Event, 0, len(rows))
	for _, row := range rows {
		items = append(items, mapMonitorEvent(row))
	}
	var next *appmonitor.ListCursor
	if hasMore && len(rows) > 0 {
		last := rows[len(rows)-1]
		next = &appmonitor.ListCursor{
			UpdatedAt: last.UpdatedAt,
			ID:        last.ID,
		}
	}
	return appmonitor.ListResult{
		List:       items,
		HasMore:    hasMore,
		NextCursor: next,
	}, nil
}

// Summary returns monitor event aggregates.
func (s *MonitorStore) Summary(ctx context.Context) (appmonitor.Summary, error) {
	if s == nil || s.db == nil {
		return appmonitor.Summary{}, nil
	}
	base := s.db.MonitorEvent.Query()
	activeBase := base.Clone().
		Where(entmonitorevent.StatusEQ(entmonitorevent.StatusActive))

	severityCounts, err := s.summarySeverityCounts(ctx, base.Clone())
	if err != nil {
		return appmonitor.Summary{}, err
	}
	now := time.Now()
	shortSeverityCounts, err := s.summarySeverityCounts(ctx, base.Clone().
		Where(entmonitorevent.UpdatedAtGTE(now.Add(-monitorSummaryShortWindow))))
	if err != nil {
		return appmonitor.Summary{}, err
	}
	longSeverityCounts, err := s.summarySeverityCounts(ctx, base.Clone().
		Where(entmonitorevent.UpdatedAtGTE(now.Add(-monitorSummaryLongWindow))))
	if err != nil {
		return appmonitor.Summary{}, err
	}
	byType, err := s.summaryByType(ctx, activeBase.Clone())
	if err != nil {
		return appmonitor.Summary{}, err
	}
	topAccounts, err := s.summaryTopAccounts(ctx, activeBase.Clone())
	if err != nil {
		return appmonitor.Summary{}, err
	}
	recentRows, err := activeBase.Clone().
		Order(ent.Desc(entmonitorevent.FieldUpdatedAt), ent.Desc(entmonitorevent.FieldID)).
		Limit(monitorSummaryRecentLimit).
		All(ctx)
	if err != nil {
		return appmonitor.Summary{}, err
	}
	recent := make([]appmonitor.Event, 0, len(recentRows))
	for _, row := range recentRows {
		recent = append(recent, mapMonitorEvent(row))
	}

	checks, err := activeBase.Clone().Where(entmonitorevent.SourceIn(monitoring.SourceAccountChecker, monitoring.SourceTokenRefresh)).Count(ctx)
	if err != nil {
		return appmonitor.Summary{}, err
	}
	service, err := activeBase.Clone().Where(entmonitorevent.SourceEQ(monitoring.SourceMonitorWorker)).Count(ctx)
	if err != nil {
		return appmonitor.Summary{}, err
	}
	return appmonitor.Summary{
		ChecksActive: int64(checks), ServiceActive: int64(service),
		ActiveTotal:         severityCounts.ActiveTotal,
		CriticalTotal:       severityCounts.CriticalTotal,
		CriticalActiveTotal: severityCounts.CriticalActiveTotal,
		ErrorTotal:          severityCounts.ErrorTotal,
		ErrorActiveTotal:    severityCounts.ErrorActiveTotal,
		WarningTotal:        severityCounts.WarningTotal,
		WarningActiveTotal:  severityCounts.WarningActiveTotal,
		Warning5MTotal:      shortSeverityCounts.WarningTotal,
		Warning1HTotal:      longSeverityCounts.WarningTotal,
		InfoTotal:           severityCounts.InfoTotal,
		InfoActiveTotal:     severityCounts.InfoActiveTotal,
		Info5MTotal:         shortSeverityCounts.InfoTotal,
		Info1HTotal:         longSeverityCounts.InfoTotal,
		ByType:              byType,
		TopAccounts:         topAccounts,
		Recent:              recent,
	}, nil
}

func (s *MonitorStore) summarySeverityCounts(ctx context.Context, query *ent.MonitorEventQuery) (appmonitor.Summary, error) {
	var rows []struct {
		Severity string `json:"severity"`
		Status   string `json:"status"`
		Count    int    `json:"count"`
	}
	err := query.GroupBy(entmonitorevent.FieldSeverity, entmonitorevent.FieldStatus).
		Aggregate(ent.Count()).
		Scan(ctx, &rows)
	if err != nil {
		return appmonitor.Summary{}, err
	}

	var out appmonitor.Summary
	for _, row := range rows {
		count := int64(row.Count)
		switch row.Severity {
		case string(entmonitorevent.SeverityCritical):
			out.CriticalTotal += count
			if row.Status == string(entmonitorevent.StatusActive) {
				out.CriticalActiveTotal += count
			}
		case string(entmonitorevent.SeverityError):
			out.ErrorTotal += count
			if row.Status == string(entmonitorevent.StatusActive) {
				out.ErrorActiveTotal += count
			}
		case string(entmonitorevent.SeverityWarning):
			out.WarningTotal += count
			if row.Status == string(entmonitorevent.StatusActive) {
				out.WarningActiveTotal += count
			}
		case string(entmonitorevent.SeverityInfo):
			out.InfoTotal += count
			if row.Status == string(entmonitorevent.StatusActive) {
				out.InfoActiveTotal += count
			}
		}
		if row.Status == string(entmonitorevent.StatusActive) {
			out.ActiveTotal += count
		}
	}
	return out, nil
}

func (s *MonitorStore) summaryByType(ctx context.Context, query *ent.MonitorEventQuery) ([]appmonitor.TypeCount, error) {
	var rows []struct {
		Type  string `json:"type"`
		Count int    `json:"count"`
	}
	err := query.GroupBy(entmonitorevent.FieldType).
		Aggregate(ent.Count()).
		Scan(ctx, &rows)
	if err != nil {
		return nil, err
	}
	out := make([]appmonitor.TypeCount, 0, len(rows))
	for _, row := range rows {
		out = append(out, appmonitor.TypeCount{Type: row.Type, Count: int64(row.Count)})
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Count == out[j].Count {
			return out[i].Type < out[j].Type
		}
		return out[i].Count > out[j].Count
	})
	return out, nil
}

func (s *MonitorStore) summaryTopAccounts(ctx context.Context, query *ent.MonitorEventQuery) ([]appmonitor.SubjectCount, error) {
	var rows []struct {
		AccountID           int    `json:"account_id"`
		AccountNameSnapshot string `json:"account_name_snapshot"`
		Count               int    `json:"count"`
	}
	err := query.
		Where(entmonitorevent.AccountIDNotNil()).
		GroupBy(entmonitorevent.FieldAccountID, entmonitorevent.FieldAccountNameSnapshot).
		Aggregate(ent.As(ent.Count(), "count")).
		Scan(ctx, &rows)
	if err != nil {
		return nil, err
	}
	out := make([]appmonitor.SubjectCount, 0, len(rows))
	for _, row := range rows {
		out = append(out, appmonitor.SubjectCount{
			ID:    row.AccountID,
			Name:  row.AccountNameSnapshot,
			Count: int64(row.Count),
		})
	}
	sortSubjectCounts(out)
	return limitSubjectCounts(out, monitorSummaryTopLimit), nil
}

func applyMonitorListFilter(query *ent.MonitorEventQuery, filter appmonitor.ListFilter) *ent.MonitorEventQuery {
	if values := splitMonitorFilterValues(filter.Status); len(values) > 0 {
		if len(values) == 1 {
			query = query.Where(entmonitorevent.StatusEQ(entmonitorevent.Status(values[0])))
		} else {
			statuses := make([]entmonitorevent.Status, 0, len(values))
			for _, value := range values {
				statuses = append(statuses, entmonitorevent.Status(value))
			}
			query = query.Where(entmonitorevent.StatusIn(statuses...))
		}
	}
	if values := splitMonitorFilterValues(filter.Severity); len(values) > 0 {
		if len(values) == 1 {
			query = query.Where(entmonitorevent.SeverityEQ(entmonitorevent.Severity(values[0])))
		} else {
			severities := make([]entmonitorevent.Severity, 0, len(values))
			for _, value := range values {
				severities = append(severities, entmonitorevent.Severity(value))
			}
			query = query.Where(entmonitorevent.SeverityIn(severities...))
		}
	}
	if values := splitMonitorFilterValues(filter.Type); len(values) > 0 {
		if len(values) == 1 {
			query = query.Where(entmonitorevent.TypeEQ(entmonitorevent.Type(values[0])))
		} else {
			types := make([]entmonitorevent.Type, 0, len(values))
			for _, value := range values {
				types = append(types, entmonitorevent.Type(value))
			}
			query = query.Where(entmonitorevent.TypeIn(types...))
		}
	}
	if values := splitMonitorFilterValues(filter.Source); len(values) > 0 {
		if len(values) == 1 {
			query = query.Where(entmonitorevent.SourceEQ(values[0]))
		} else {
			query = query.Where(entmonitorevent.SourceIn(values...))
		}
	}
	if filter.SubjectType != "" {
		query = query.Where(entmonitorevent.SubjectTypeEQ(filter.SubjectType))
	}
	if filter.AccountID != nil {
		query = query.Where(entmonitorevent.AccountIDEQ(*filter.AccountID))
	}
	if filter.Platform != "" {
		query = query.Where(entmonitorevent.PlatformEQ(filter.Platform))
	}
	if filter.PluginID != "" {
		query = query.Where(entmonitorevent.PluginIDEQ(filter.PluginID))
	}
	if filter.TaskType != "" {
		query = query.Where(entmonitorevent.TaskTypeEQ(filter.TaskType))
	}
	if filter.ErrorCode != "" {
		query = query.Where(entmonitorevent.ErrorCodeEQ(filter.ErrorCode))
	}
	if text := filter.Search; text != "" {
		query = query.Where(entmonitorevent.Or(
			entmonitorevent.TitleContainsFold(text),
			entmonitorevent.MessageContainsFold(text),
			entmonitorevent.ErrorCodeContainsFold(text),
			entmonitorevent.AccountNameSnapshotContainsFold(text),
			entmonitorevent.PlatformContainsFold(text),
			entmonitorevent.PluginIDContainsFold(text),
			entmonitorevent.TaskTypeContainsFold(text),
			entmonitorevent.SubjectIDContainsFold(text),
		))
	}
	if filter.From != nil {
		query = query.Where(entmonitorevent.UpdatedAtGTE(*filter.From))
	}
	if filter.To != nil {
		query = query.Where(entmonitorevent.UpdatedAtLTE(*filter.To))
	}
	return query
}

func monitorResolvePredicates(query monitoring.ResolveQuery) []predicate.MonitorEvent {
	preds := make([]predicate.MonitorEvent, 0, 8)
	if query.Hash != "" {
		preds = append(preds, entmonitorevent.HashEQ(query.Hash))
	}
	if query.Type != "" {
		preds = append(preds, entmonitorevent.TypeEQ(entmonitorevent.Type(query.Type)))
	}
	if query.SubjectType != "" {
		preds = append(preds, entmonitorevent.SubjectTypeEQ(query.SubjectType))
	}
	if query.SubjectID != "" {
		preds = append(preds, entmonitorevent.SubjectIDEQ(query.SubjectID))
	}
	if query.AccountID != nil {
		preds = append(preds, entmonitorevent.AccountIDEQ(*query.AccountID))
	}
	if query.PluginID != "" {
		preds = append(preds, entmonitorevent.PluginIDEQ(query.PluginID))
	}
	if query.TaskType != "" {
		preds = append(preds, entmonitorevent.TaskTypeEQ(query.TaskType))
	}
	if query.ErrorCode != "" {
		preds = append(preds, entmonitorevent.ErrorCodeEQ(query.ErrorCode))
	}
	return preds
}

func defaultMonitorRecoveryMode(value string) string {
	if value == "" {
		return monitoring.RecoveryModeNone
	}
	return value
}

func mapMonitorEvent(row *ent.MonitorEvent) appmonitor.Event {
	if row == nil {
		return appmonitor.Event{}
	}
	detail := row.Detail
	if detail == nil {
		detail = map[string]interface{}{}
	}
	return appmonitor.Event{
		Occurrences:         row.Occurrences,
		ID:                  row.ID,
		Type:                string(row.Type),
		Severity:            string(row.Severity),
		Status:              string(row.Status),
		RecoveryMode:        string(row.RecoveryMode),
		Source:              row.Source,
		SubjectType:         row.SubjectType,
		SubjectID:           row.SubjectID,
		Hash:                row.Hash,
		Title:               row.Title,
		Message:             row.Message,
		AccountID:           row.AccountID,
		AccountNameSnapshot: row.AccountNameSnapshot,
		Platform:            row.Platform,
		PluginID:            row.PluginID,
		TaskType:            row.TaskType,
		ErrorCode:           row.ErrorCode,
		CreatedAt:           row.CreatedAt,
		UpdatedAt:           row.UpdatedAt,
		ResolvedAt:          row.ResolvedAt,
		AutoResolveAt:       row.AutoResolveAt,
		ExpiresAt:           row.ExpiresAt,
		Detail:              detail,
	}
}

func sortSubjectCounts(items []appmonitor.SubjectCount) {
	sort.Slice(items, func(i, j int) bool {
		if items[i].Count == items[j].Count {
			return items[i].ID < items[j].ID
		}
		return items[i].Count > items[j].Count
	})
}

func limitSubjectCounts(items []appmonitor.SubjectCount, limit int) []appmonitor.SubjectCount {
	if limit <= 0 || len(items) <= limit {
		return items
	}
	return items[:limit]
}
