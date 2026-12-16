package server

import (
	"cmp"
	"database/sql"
	"encoding/json/jsontext"
	"encoding/json/v2"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/lib/pq"

	"github.com/DevilGenius/airgate-core/internal/attempt"
	"github.com/DevilGenius/airgate-core/internal/billing"
	"github.com/DevilGenius/airgate-core/internal/httpjson"
	"github.com/DevilGenius/airgate-core/internal/routegraph"
	"github.com/DevilGenius/airgate-core/internal/routingbundle"
	"github.com/DevilGenius/airgate-core/internal/server/middleware"
	"github.com/DevilGenius/airgate-core/internal/server/response"
	"github.com/DevilGenius/airgate-sdk/protocol"
)

type routingPreviewCandidate struct {
	AccountID        int         `json:"account_id"`
	AccountName      string      `json:"account_name"`
	CostMeter        string      `json:"cost_meter"`
	UpstreamProtocol protocol.ID `json:"upstream_protocol"`
	Effort           string      `json:"effort,omitempty"`
	CredentialType   string      `json:"credential_type"`
	Model            string      `json:"model"`
	Platform         string      `json:"platform"`
	RouteID          string      `json:"route_id"`
	Pool             string      `json:"pool"`
	Layer            int         `json:"layer"`
	LayerAttempts    int         `json:"layer_attempts"`
	Priority         int         `json:"priority"`
}

// Publication seals an immutable execution version. Replacing a configuration
// advances its head without editing any group bindings.
// No standalone materialize/compile endpoints may leave frozen draft states.
func (s *Server) registerRoutingCatalogRoutes(admin *gin.RouterGroup) {
	routes := admin.Group("/routing")
	routes.Use(func(c *gin.Context) {
		if s.routingCatalog == nil {
			response.Error(c, http.StatusServiceUnavailable, 503, "routing repository unavailable")
			c.Abort()
			return
		}
		c.Request.Body = http.MaxBytesReader(c.Writer, c.Request.Body, 16<<20)
		c.Next()
	})
	routes.GET("/bindings", func(c *gin.Context) {
		items, err := s.routingCatalog.Bindings(c.Request.Context())
		if err != nil {
			routingCatalogError(c, err)
			return
		}
		response.Success(c, gin.H{"items": items})
	})
	routes.PUT("/bundles/:id/bindings", func(c *gin.Context) {
		id, ok := routingID(c)
		if !ok {
			return
		}
		var req struct {
			Changes []routingbundle.BindingChange `json:"changes"`
		}
		if err := c.ShouldBindWith(&req, httpjson.Binding{}); err != nil {
			response.BindError(c, err)
			return
		}
		items, err := s.routingCatalog.ChangeBindings(c.Request.Context(), id, req.Changes, routingActor(c), s.routingRuntime.Validated)
		if err != nil {
			routingCatalogError(c, err)
			return
		}
		s.routingRuntime.InvalidateBindings(items)
		applied := s.routingPublisher != nil && s.routingRuntime != nil && s.routingPublisher.Reconcile(c.Request.Context()) == nil
		if applied {
			for _, item := range items {
				_, captureErr := s.routingRuntime.CaptureGroup(item.GroupID, item.BundleID)
				if (item.BundleID == 0 && !errors.Is(captureErr, routingbundle.ErrDenied)) || (item.BundleID != 0 && captureErr != nil) {
					applied = false
					break
				}
			}
		}
		response.Success(c, gin.H{"items": items, "snapshot_loaded": applied, "generation_ingress_attached": s.routingRuntime != nil})
	})
	routes.GET("/runtime", func(c *gin.Context) {
		response.Success(c, gin.H{"generation_ingress_attached": s.routingRuntime != nil})
	})
	routes.GET("/pools", func(c *gin.Context) {
		var groupID int64
		if ids := c.QueryArray("group_id"); len(ids) > 0 {
			id, err := strconv.ParseInt(ids[0], 10, 64)
			if len(ids) != 1 || err != nil || id <= 0 {
				response.BadRequest(c, "select one positive group_id")
				return
			}
			groupID = id
		}
		items, err := s.routingCatalog.PoolScopes(c.Request.Context(), groupID)
		if err != nil {
			routingCatalogError(c, err)
			return
		}
		response.Success(c, gin.H{"items": items})
	})
	routes.GET("/groups/:id/members", func(c *gin.Context) {
		id, ok := routingID(c)
		if !ok {
			return
		}
		items, err := s.routingCatalog.GroupMembers(c.Request.Context(), id)
		if err != nil {
			routingCatalogError(c, err)
			return
		}
		response.Success(c, gin.H{"items": items})
	})
	routes.PUT("/groups/:id/members", func(c *gin.Context) {
		group, ok := routingID(c)
		if !ok {
			return
		}
		var req struct {
			Changes []routingbundle.MemberChange `json:"changes"`
		}
		if json.UnmarshalRead(c.Request.Body, &req, json.RejectUnknownMembers(true)) != nil {
			response.BadRequest(c, "invalid group member changes; only account_id, pool and priority are supported")
			return
		}
		if err := s.routingCatalog.SaveGroupMembers(c.Request.Context(), group, req.Changes); err != nil {
			routingCatalogError(c, err)
			return
		}
		loaded := s.db != nil && routegraph.RefreshGroup(c.Request.Context(), s.db, int(group)) == nil
		response.Success(c, gin.H{"snapshot_loaded": loaded})
	})
	routes.POST("/groups/:id/members/priority", func(c *gin.Context) {
		group, ok := routingID(c)
		if !ok {
			return
		}
		var req routingbundle.MemberPriorityBatch
		if json.UnmarshalRead(c.Request.Body, &req, json.RejectUnknownMembers(true)) != nil {
			response.BadRequest(c, "invalid group priority batch")
			return
		}
		if err := s.routingCatalog.ApplyMemberPriorities(c.Request.Context(), group, req); err != nil {
			routingCatalogError(c, err)
			return
		}
		loaded := s.db != nil && routegraph.RefreshGroup(c.Request.Context(), s.db, int(group)) == nil
		response.Success(c, gin.H{"snapshot_loaded": loaded})
	})
	routes.POST("/requests/:request_id/adjustment/preview", s.routingAdjustment(false))
	routes.POST("/requests/:request_id/adjustment/confirm", s.routingAdjustment(true))
	routes.GET("/requests/pending/stats", func(c *gin.Context) {
		stats, err := s.executionJournal.PendingStats(c.Request.Context())
		if err != nil {
			routingCatalogError(c, err)
			return
		}
		response.Success(c, struct {
			attempt.PendingStats
			LocalFailures uint64 `json:"local_adjustment_failures_since_start"`
		}{stats, s.adjustmentFailures.Load()})
	})
	routes.GET("/attempts/pending", func(c *gin.Context) {
		limit := 100
		if raw := c.Query("limit"); raw != "" {
			value, err := strconv.Atoi(raw)
			if err != nil || value < 1 || value > 1000 {
				response.BadRequest(c, "limit must be between 1 and 1000")
				return
			}
			limit = value
		}
		before := time.Now().Add(-5 * time.Minute)
		if raw := c.Query("before"); raw != "" {
			value, err := time.Parse(time.RFC3339Nano, raw)
			if err != nil {
				response.BadRequest(c, "before must be RFC3339")
				return
			}
			before = value
		}
		var after attempt.PendingCursor
		if raw, id := c.Query("after"), c.Query("after_id"); raw != "" || id != "" {
			at, err := time.Parse(time.RFC3339Nano, raw)
			if err != nil || at.IsZero() || !at.Before(before) || id == "" || len(id) > 256 || strings.ContainsRune(id, 0) {
				response.BadRequest(c, "invalid after / after_id cursor")
				return
			}
			after = attempt.PendingCursor{CreatedAt: at, ID: id}
		}
		pending, err := s.executionJournal.Pending(c.Request.Context(), before, limit, after)
		if err != nil {
			routingCatalogError(c, err)
			return
		}
		page := gin.H{"items": pending, "before": before, "limit": limit}
		if len(pending) == limit {
			next := pending[limit-1].Cursor()
			page["next_after"], page["next_after_id"] = next.CreatedAt, next.ID
		}
		response.Success(c, page)
	})
	routes.GET("/bundles", func(c *gin.Context) {
		var before int64
		if raw := c.Query("before"); raw != "" {
			value, err := strconv.ParseInt(raw, 10, 64)
			if err != nil || value <= 0 {
				response.BadRequest(c, "invalid bundle cursor")
				return
			}
			before = value
		}
		items, err := s.routingCatalog.Bundles(c.Request.Context(), before, 51)
		if err != nil {
			routingCatalogError(c, err)
			return
		}
		var next int64
		if len(items) > 50 {
			items = items[:50]
			next = items[49].ID
		}
		if s.routingRuntime != nil {
			s.routingRuntime.Annotate(items)
		}
		response.Success(c, gin.H{"items": items, "next_before": next})
	})
	routes.GET("/bundles/:id", func(c *gin.Context) {
		id, ok := routingID(c)
		if !ok {
			return
		}
		item, catalog, err := s.routingCatalog.PublishedConfig(c.Request.Context(), id)
		if err != nil {
			routingCatalogError(c, err)
			return
		}
		response.Success(c, gin.H{"state": item.State, "revision": item.Revision, "title": item.Title, "catalog": catalog})
	})
	routes.PUT("/bundles/:id", func(c *gin.Context) {
		id, ok := routingID(c)
		if !ok {
			return
		}
		var req routingbundle.Replacement
		if err := c.ShouldBindWith(&req, httpjson.Binding{}); err != nil {
			response.BindError(c, err)
			return
		}
		if s.routingPublisher == nil {
			response.Error(c, 503, 503, "publication service unavailable")
			return
		}
		req.Actor = routingActor(c)
		req.Title = strings.TrimSpace(req.Title)
		result, err := s.routingPublisher.ReplacePublished(c.Request.Context(), s.routingCatalog, id, req)
		if err != nil {
			routingCatalogError(c, err)
			return
		}
		response.Success(c, gin.H{"id": id, "revision": result.Revision, "title": req.Title, "state": "published", "event_id": result.EventID})
	})
	routes.POST("/bundles/:id/preview", func(c *gin.Context) {
		id, parseErr := strconv.ParseInt(c.Param("id"), 10, 64)
		if parseErr != nil || id < 0 {
			response.BadRequest(c, "invalid preview identity")
			return
		}
		var request struct {
			GroupID      int64                 `json:"group_id"`
			Model        string                `json:"model"`
			Path         string                `json:"path"`
			Requirements protocol.Requirements `json:"requirements"`
			Effort       string                `json:"effort"`
			Catalog      jsontext.Value        `json:"catalog"`
		}
		if err := c.ShouldBindWith(&request, httpjson.Binding{}); err != nil {
			response.BindError(c, err)
			return
		}
		if err := request.Requirements.Validate(); err != nil {
			response.BadRequest(c, err.Error())
			return
		}
		if request.GroupID <= 0 || request.Model == "" || request.Path == "" || routingbundle.EffortLevel(request.Effort) < 0 {
			response.BadRequest(c, "select a credential group, request model and native entrypoint with a valid effort")
			return
		}
		var catalog routingbundle.Catalog
		var err error
		if request.Catalog != nil {
			catalog, err = routingbundle.DecodeCatalog(request.Catalog)
			catalog.ID = max(1, id)
		} else if id > 0 {
			_, catalog, err = s.routingCatalog.PublishedConfig(c.Request.Context(), id)
		} else {
			response.BadRequest(c, "draft payload required")
			return
		}
		if err != nil {
			routingCatalogError(c, err)
			return
		}
		validation, ok := s.routingValidation(c, catalog)
		if !ok {
			return
		}
		snapshot, err := routingbundle.Compile(catalog, validation)
		if err != nil {
			response.BadRequest(c, err.Error())
			return
		}
		iface, found := snapshot.NativeHTTP(request.Path)
		candidates := []routingPreviewCandidate{}
		if !found {
			response.Success(c, gin.H{"candidates": candidates, "reason": "此配置没有可用的协议入口"})
			return
		}
		plan, err := snapshot.Resolve(routingbundle.Request{Operation: iface.Operation, Model: request.Model, Protocol: iface.Protocol, Method: http.MethodPost, Path: request.Path, Effort: request.Effort})
		if err != nil {
			response.Success(c, gin.H{"candidates": candidates, "reason": "请求名、入口或推理档位不匹配"})
			return
		}
		group := routegraph.Group(int(request.GroupID))
		resolver := attempt.NativeResolver{Filter: s.UpstreamFilter, GroupID: int(request.GroupID), Scheduler: s.scheduler, Interface: iface, Requirements: &request.Requirements}
		for _, binding := range plan.Candidates {
			accounts, endpoint := resolver.EligibleAccounts(group, binding)
			for _, account := range accounts {
				candidates = append(candidates, routingPreviewCandidate{CostMeter: binding.CostMeter(), UpstreamProtocol: endpoint.Protocol, Effort: binding.Effort, AccountID: account.ID, AccountName: account.Name, CredentialType: account.Type, Model: binding.RegisteredModel, Platform: binding.Platform, RouteID: binding.RouteID, Pool: binding.Pool, Layer: binding.Layer, LayerAttempts: binding.LayerAttempts, Priority: account.Priority})
			}
		}
		slices.SortStableFunc(candidates, func(left, right routingPreviewCandidate) int {
			if left.Layer != right.Layer {
				return cmp.Compare(left.Layer, right.Layer)
			}
			return cmp.Compare(right.Priority, left.Priority)
		})
		response.Success(c, gin.H{"bundle_id": id, "requested_model": plan.RequestedModel, "charge_price": plan.ChargePriceKey(), "charge_meter": plan.ChargeMeter(), "candidates": candidates, "scope": "group_candidates_without_admission"})
	})
	routes.POST("/drafts", func(c *gin.Context) {
		var req struct {
			BaseBundleID *int64         `json:"base_bundle_id"`
			BaseRevision int64          `json:"base_revision"`
			Title        string         `json:"title"`
			Payload      jsontext.Value `json:"payload"`
		}
		if err := c.ShouldBindWith(&req, httpjson.Binding{}); err != nil {
			response.BindError(c, err)
			return
		}
		req.Title = strings.TrimSpace(req.Title)
		var id int64
		var err error
		if req.BaseRevision != 0 {
			if req.BaseBundleID == nil || *req.BaseBundleID <= 0 || req.BaseRevision < 0 {
				response.BadRequest(c, "invalid base bundle or revision")
				return
			}
			id, err = s.routingCatalog.CreateUpdateDraft(c.Request.Context(), *req.BaseBundleID, routingbundle.Replacement{
				Revision: req.BaseRevision, Title: req.Title, Payload: req.Payload, Actor: routingActor(c),
			})
		} else {
			id, err = s.routingCatalog.CreateDraft(c.Request.Context(), req.BaseBundleID, req.Title, req.Payload, routingActor(c))
		}
		if err != nil {
			routingCatalogError(c, err)
			return
		}
		response.Success(c, gin.H{"id": id, "base_bundle_id": req.BaseBundleID, "revision": req.BaseRevision, "draft_version": 1, "title": req.Title, "state": "draft"})
	})
	routes.GET("/drafts", func(c *gin.Context) {
		limit := 50
		if raw := c.Query("limit"); raw != "" {
			value, err := strconv.Atoi(raw)
			if err != nil || value < 1 || value > 200 {
				response.BadRequest(c, "limit must be between 1 and 200")
				return
			}
			limit = value
		}
		drafts, err := s.routingCatalog.Drafts(c.Request.Context(), limit)
		if err != nil {
			routingCatalogError(c, err)
			return
		}
		if drafts == nil {
			drafts = []routingbundle.DraftSummary{}
		}
		response.Success(c, gin.H{"items": drafts})
	})
	routes.GET("/drafts/:id", func(c *gin.Context) {
		id, ok := routingID(c)
		if !ok {
			return
		}
		d, err := s.routingCatalog.Draft(c.Request.Context(), id)
		if err != nil {
			routingCatalogError(c, err)
			return
		}
		response.Success(c, d)
	})
	routes.PUT("/drafts/:id", func(c *gin.Context) {
		id, ok := routingID(c)
		if !ok {
			return
		}
		var req struct {
			DraftVersion int64          `json:"draft_version"`
			Title        string         `json:"title"`
			Payload      jsontext.Value `json:"payload"`
		}
		if err := c.ShouldBindWith(&req, httpjson.Binding{}); err != nil {
			response.BindError(c, err)
			return
		}
		req.Title = strings.TrimSpace(req.Title)
		saved, err := s.routingCatalog.SaveDraft(c.Request.Context(), id, req.DraftVersion, req.Title, req.Payload, routingActor(c))
		if err != nil {
			routingCatalogError(c, err)
			return
		}
		response.Success(c, gin.H{"id": id, "base_bundle_id": saved.BaseBundleID, "revision": saved.Revision, "draft_version": saved.DraftVersion, "title": saved.Title, "state": saved.State})
	})
	routes.DELETE("/bundles/:id", func(c *gin.Context) {
		id, ok := routingID(c)
		if !ok {
			return
		}
		if err := s.routingCatalog.DeleteBundle(c.Request.Context(), id, routingActor(c)); err != nil {
			routingCatalogError(c, err)
			return
		}
		response.Success(c, gin.H{"id": id, "deleted": true})
	})
	routes.POST("/drafts/:id/publish", func(c *gin.Context) {
		id, ok := routingID(c)
		if !ok {
			return
		}
		var req struct {
			DraftVersion int64  `json:"draft_version"`
			OperationID  string `json:"operation_id"`
		}
		if err := c.ShouldBindWith(&req, httpjson.Binding{}); err != nil {
			response.BindError(c, err)
			return
		}
		if req.DraftVersion <= 0 || req.OperationID == "" {
			response.BadRequest(c, "draft_version and operation_id required")
			return
		}
		if s.routingPublisher == nil {
			response.Error(c, 503, 503, "publication service unavailable")
			return
		}
		result, err := s.routingPublisher.PublishDraft(c.Request.Context(), s.routingCatalog, id, req.DraftVersion, req.OperationID)
		if err != nil {
			routingCatalogError(c, err)
			return
		}
		response.Success(c, gin.H{"id": id, "state": "published", "revision": result.Revision, "bundle_id": result.BundleID, "event_id": result.EventID})
	})
}

func (s *Server) routingValidation(c *gin.Context, catalog routingbundle.Catalog) (*routingbundle.Discovery, bool) {
	if s.pluginMgr == nil {
		response.Error(c, 503, 503, "plugin discovery unavailable")
		return nil, false
	}
	discovery, _, err := s.pluginMgr.DiscoverExecution(c.Request.Context(), catalog)
	if err != nil {
		// Diagnostics contain object/platform identities, never account secrets.
		slog.Warn("routing_discovery_failed", "error", err)
		response.Error(c, 503, 503, "execution capability discovery unavailable; inspect server diagnostics")
		return nil, false
	}
	return discovery, true
}

func routingActor(c *gin.Context) string {
	return fmt.Sprintf("admin:%d", c.GetInt(middleware.CtxKeyUserID))
}
func routingID(c *gin.Context) (int64, bool) {
	id, err := strconv.ParseInt(c.Param("id"), 10, 64)
	if err != nil || id <= 0 {
		response.BadRequest(c, "invalid bundle id")
		return 0, false
	}
	return id, true
}

func routingCatalogError(c *gin.Context, err error) {
	if errors.Is(err, attempt.ErrJournalConflict) || errors.Is(err, billing.ErrAdjustmentConflict) {
		response.Error(c, 409, 409, "settlement identity or expected delta changed")
		return
	}
	var draftErr *routingbundle.DraftError
	if errors.As(err, &draftErr) {
		response.BadRequest(c, draftErr.Error())
		return
	}
	if errors.Is(err, sql.ErrNoRows) {
		response.NotFound(c, "routing object not found")
		return
	}
	var dbErr *pq.Error
	if errors.As(err, &dbErr) {
		switch string(dbErr.Code) {
		case "40001", "23505", "55000":
			response.Error(c, 409, 409, dbErr.Message)
			return
		case "23503", "23514", "22023", "23502", "22P02":
			response.BadRequest(c, dbErr.Message)
			return
		case "P0002":
			response.NotFound(c, "routing object not found")
			return
		case "42P01", "3F000", "42883", "42501":
			slog.Warn("routing_catalog_unavailable", "error", err)
			response.Error(c, 503, 503, "routing tables or permissions not provisioned")
			return
		}
	}
	slog.Warn("routing_catalog_operation_failed", "error", err)
	response.InternalError(c, "routing operation failed; inspect server diagnostics")
}
