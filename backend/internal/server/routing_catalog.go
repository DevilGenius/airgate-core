package server

import (
	"cmp"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"slices"
	"strconv"
	"time"

	"github.com/DevilGenius/airgate-core/internal/attempt"
	"github.com/DevilGenius/airgate-core/internal/billing"
	"github.com/DevilGenius/airgate-core/internal/routegraph"
	"github.com/DevilGenius/airgate-core/internal/routingbundle"
	"github.com/DevilGenius/airgate-core/internal/server/middleware"
	"github.com/DevilGenius/airgate-core/internal/server/response"
	"github.com/DevilGenius/airgate-sdk/protocol"
	"github.com/gin-gonic/gin"
	"github.com/lib/pq"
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
	Target           string      `json:"target"`
	Layer            int         `json:"layer"`
	BasePriority     int         `json:"base_priority"`
	Override         *int        `json:"override"`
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
		if err := c.ShouldBindJSON(&req); err != nil {
			response.BindError(c, err)
			return
		}
		items, err := s.routingCatalog.ChangeBindings(c.Request.Context(), id, req.Changes, routingActor(c), s.routingRuntime.Validated)
		if err != nil {
			routingCatalogError(c, err)
			return
		}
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
	routes.GET("/groups/:id/priorities", func(c *gin.Context) {
		id, ok := routingID(c)
		if !ok {
			return
		}
		items, err := s.routingCatalog.CredentialPriorities(c.Request.Context(), id)
		if err != nil {
			routingCatalogError(c, err)
			return
		}
		response.Success(c, gin.H{"items": items})
	})
	routes.PUT("/groups/:id/priorities", func(c *gin.Context) {
		group, ok := routingID(c)
		if !ok {
			return
		}
		var req struct {
			Changes []struct {
				AccountID int64           `json:"account_id"`
				Priority  json.RawMessage `json:"priority"`
			} `json:"changes"`
		}
		if err := c.ShouldBindJSON(&req); err != nil {
			response.BindError(c, err)
			return
		}
		changes := make([]routingbundle.CredentialPriorityChange, 0, len(req.Changes))
		for _, item := range req.Changes {
			var priority *int
			if json.Unmarshal(item.Priority, &priority) != nil {
				response.BadRequest(c, "each change requires an integer or null priority")
				return
			}
			changes = append(changes, routingbundle.CredentialPriorityChange{AccountID: item.AccountID, Priority: priority})
		}
		if err := s.routingCatalog.SaveCredentialPriorities(c.Request.Context(), group, changes); err != nil {
			routingCatalogError(c, err)
			return
		}
		loaded := s.routingPublisher != nil && s.routingRuntime != nil && s.routingPublisher.Reconcile(c.Request.Context()) == nil
		if loaded {
			_, err := s.routingRuntime.CaptureGroup(group, 0)
			loaded = err == nil
		}
		response.Success(c, gin.H{"snapshot_loaded": loaded})
	})
	routes.POST("/requests/:request_id/adjustment/preview", s.routingAdjustment(false))
	routes.POST("/requests/:request_id/adjustment/confirm", s.routingAdjustment(true))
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
		pending, err := s.executionJournal.Pending(c.Request.Context(), before, limit)
		if err != nil {
			routingCatalogError(c, err)
			return
		}
		response.Success(c, gin.H{"items": pending, "before": before, "limit": limit})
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
		if err := c.ShouldBindJSON(&req); err != nil {
			response.BindError(c, err)
			return
		}
		if s.routingPublisher == nil {
			response.Error(c, 503, 503, "publication service unavailable")
			return
		}
		req.Actor = routingActor(c)
		result, err := s.routingPublisher.ReplacePublished(c.Request.Context(), s.routingCatalog, id, req)
		if err != nil {
			routingCatalogError(c, err)
			return
		}
		response.Success(c, gin.H{"id": id, "revision": req.Revision + 1, "title": req.Title, "state": "published", "event_id": result.EventID})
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
			Catalog      json.RawMessage       `json:"catalog"`
		}
		if err := c.ShouldBindJSON(&request); err != nil {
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
		priorities, err := s.routingCatalog.CredentialPriorities(c.Request.Context(), request.GroupID)
		if err != nil {
			routingCatalogError(c, err)
			return
		}
		byID := map[int]routingbundle.CredentialPriority{}
		for _, item := range priorities {
			byID[item.ID] = item
		}
		group := routegraph.Group(int(request.GroupID))
		resolver := attempt.NativeResolver{Filter: s.UpstreamFilter, GroupID: int(request.GroupID), Scheduler: s.scheduler, Interface: iface, Requirements: &request.Requirements}
		for _, binding := range plan.Candidates {
			accounts, endpoint := resolver.EligibleAccounts(group, binding)
			for _, account := range accounts {
				item, ok := byID[account.ID]
				if !ok {
					continue
				}
				candidates = append(candidates, routingPreviewCandidate{CostMeter: binding.CostMeter(), UpstreamProtocol: endpoint.Protocol, Effort: binding.Effort, AccountID: account.ID, AccountName: item.Name, CredentialType: account.Type, Model: binding.RegisteredModel, Platform: binding.Platform, Target: binding.TargetKey, Layer: binding.Layer, BasePriority: item.Base, Override: item.Override, Priority: item.Effective()})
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
			BaseBundleID *int64          `json:"base_bundle_id"`
			Payload      json.RawMessage `json:"payload"`
		}
		if err := c.ShouldBindJSON(&req); err != nil {
			response.BindError(c, err)
			return
		}
		id, err := s.routingCatalog.CreateDraft(c.Request.Context(), req.BaseBundleID, req.Payload, routingActor(c))
		if err != nil {
			routingCatalogError(c, err)
			return
		}
		response.Success(c, gin.H{"id": id, "revision": 1, "state": "draft"})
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
			Revision int64           `json:"revision"`
			Title    string          `json:"title"`
			Payload  json.RawMessage `json:"payload"`
		}
		if err := c.ShouldBindJSON(&req); err != nil {
			response.BindError(c, err)
			return
		}
		revision, err := s.routingCatalog.SaveDraft(c.Request.Context(), id, req.Revision, req.Title, req.Payload, routingActor(c))
		if err != nil {
			routingCatalogError(c, err)
			return
		}
		response.Success(c, gin.H{"id": id, "revision": revision, "state": "draft"})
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
			Revision int64 `json:"revision"`

			OperationID string `json:"operation_id"`
		}
		if err := c.ShouldBindJSON(&req); err != nil {
			response.BindError(c, err)
			return
		}
		if req.Revision <= 0 || req.OperationID == "" {
			response.BadRequest(c, "revision and operation_id required")
			return
		}
		if s.routingPublisher == nil {
			response.Error(c, 503, 503, "publication service unavailable")
			return
		}
		result, err := s.routingPublisher.PublishDraft(c.Request.Context(), s.routingCatalog, id, req.Revision, req.OperationID)
		if err != nil {
			routingCatalogError(c, err)
			return
		}
		response.Success(c, gin.H{"id": id, "state": "published", "bundle_id": result.BundleID, "event_id": result.EventID})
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
