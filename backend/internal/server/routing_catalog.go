package server

import (
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"strconv"
	"time"

	"github.com/DevilGenius/airgate-core/internal/attempt"
	"github.com/DevilGenius/airgate-core/internal/routingbundle"
	"github.com/DevilGenius/airgate-core/internal/server/middleware"
	"github.com/DevilGenius/airgate-core/internal/server/response"
	"github.com/DevilGenius/airgate-sdk/protocol"
	"github.com/gin-gonic/gin"
	"github.com/lib/pq"
)

// Publishing creates a selectable immutable bundle; binding is a separate CAS.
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
	routes.PUT("/bindings/:id", func(c *gin.Context) {
		id, ok := routingID(c)
		if !ok {
			return
		}
		var req struct {
			BundleID int64 `json:"bundle_id"`
			Revision int64 `json:"revision"`
		}
		if err := c.ShouldBindJSON(&req); err != nil {
			response.BindError(c, err)
			return
		}
		if req.BundleID < 0 || req.Revision < 0 {
			response.BadRequest(c, "invalid binding")
			return
		}
		next, err := s.routingCatalog.BindGroup(c.Request.Context(), id, req.BundleID, req.Revision, routingActor(c))
		if err != nil {
			routingCatalogError(c, err)
			return
		}
		applied := false
		if s.routingPublisher != nil {
			applied = s.routingPublisher.Reconcile(c.Request.Context()) == nil
			if applied && req.BundleID != 0 {
				_, captureErr := s.routingRuntime.CaptureGroup(id, req.BundleID)
				applied = captureErr == nil
			}
		}
		response.Success(c, gin.H{"group_id": id, "bundle_id": req.BundleID, "revision": next, "snapshot_loaded": applied, "generation_ingress_attached": s.routingRuntime != nil})
	})
	routes.GET("/runtime", func(c *gin.Context) {
		response.Success(c, gin.H{"generation_ingress_attached": s.routingRuntime != nil})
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
		journal := attempt.SQLJournal{DB: s.routingCatalog.DB}
		pending, err := journal.Pending(c.Request.Context(), before, limit)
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
		response.Success(c, gin.H{"items": items, "next_before": next})
	})
	routes.GET("/bundles/:id", func(c *gin.Context) {
		id, ok := routingID(c)
		if !ok {
			return
		}
		catalog, state, err := s.routingCatalog.LoadSource(c.Request.Context(), id)
		if err != nil {
			routingCatalogError(c, err)
			return
		}
		response.Success(c, gin.H{"state": state, "catalog": catalog})
	})
	routes.POST("/bundles/:id/preview", func(c *gin.Context) {
		id, ok := routingID(c)
		if !ok {
			return
		}
		var request struct {
			GroupID      int64                 `json:"group_id"`
			Model        string                `json:"model"`
			Interface    protocol.Interface    `json:"interface"`
			Method       string                `json:"method"`
			Path         string                `json:"path"`
			Requirements protocol.Requirements `json:"requirements"`
		}
		if err := c.ShouldBindJSON(&request); err != nil {
			response.BindError(c, err)
			return
		}
		if err := request.Interface.Validate(); err != nil {
			response.BadRequest(c, err.Error())
			return
		}
		if err := request.Requirements.Validate(); err != nil {
			response.BadRequest(c, err.Error())
			return
		}
		catalog, _, err := s.routingCatalog.LoadSource(c.Request.Context(), id)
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
		plan, err := snapshot.Resolve(routingbundle.Request{Operation: request.Interface.Operation, Model: request.Model, Protocol: request.Interface.Protocol, Method: request.Method, Path: request.Path})
		if err != nil {
			response.BadRequest(c, err.Error())
			return
		}
		candidates := make([]gin.H, 0, len(plan.Candidates))
		for _, binding := range plan.Candidates {
			reason := "native interface unavailable; protocol bridge required"
			for _, endpoint := range binding.ExecutionProfile().Endpoints {
				if endpoint.Interface != request.Interface {
					continue
				}
				reason = ""
				if err := endpoint.Capabilities.Supports(request.Requirements); err != nil {
					reason = err.Error()
				}
				break
			}
			candidates = append(candidates, gin.H{"target": binding.TargetKey, "channel": binding.ChannelKey, "platform": binding.Platform, "execution_model": binding.UpstreamModel, "priority": binding.Priority, "actual_price": binding.ActualPrice.Key(), "eligible": reason == "", "reason": reason})
		}
		response.Success(c, gin.H{"bundle_id": plan.BundleID, "requested_model": plan.RequestedModel, "mapped_model": plan.MappedModel, "effective_model": plan.EffectiveModel, "charge_price": plan.ChargePrice.Key(), "candidates": candidates, "scope": "static_native_capabilities_only"})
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
	discovery, _, err := s.pluginMgr.DiscoverExecution(c.Request.Context(), catalogPlatforms(catalog))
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
