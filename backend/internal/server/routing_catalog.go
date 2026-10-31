package server

import (
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"strconv"

	"github.com/DevilGenius/airgate-core/internal/routingbundle"
	"github.com/DevilGenius/airgate-core/internal/server/middleware"
	"github.com/DevilGenius/airgate-core/internal/server/response"
	"github.com/gin-gonic/gin"
	"github.com/lib/pq"
)

// These editor endpoints cannot activate configuration. Publishing will only be
// exposed after execution-contract discovery and the ingress barrier are wired.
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
	routes.GET("/active", func(c *gin.Context) {
		a, err := s.routingCatalog.Active(c.Request.Context())
		if err != nil {
			routingCatalogError(c, err)
			return
		}
		response.Success(c, a)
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
	routes.POST("/drafts/:id/build", func(c *gin.Context) {
		id, ok := routingID(c)
		if !ok {
			return
		}
		var req struct {
			Revision int64 `json:"revision"`
		}
		if err := c.ShouldBindJSON(&req); err != nil {
			response.BindError(c, err)
			return
		}
		if err := s.routingCatalog.Build(c.Request.Context(), id, req.Revision); err != nil {
			routingCatalogError(c, err)
			return
		}
		response.Success(c, gin.H{"id": id, "state": "sealed", "published": false})
	})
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
			response.Error(c, 503, 503, "routing schema or permissions not provisioned")
			return
		}
	}
	slog.Warn("routing_catalog_operation_failed", "error", err)
	response.InternalError(c, "routing operation failed; inspect server diagnostics")
}
