package server

import (
	"encoding/json/v2"
	"math/big"
	"regexp"
	"strings"

	"github.com/gin-gonic/gin"
	"github.com/google/uuid"

	"github.com/DevilGenius/airgate-core/internal/billing"
	"github.com/DevilGenius/airgate-core/internal/server/middleware"
	"github.com/DevilGenius/airgate-core/internal/server/response"
)

var adjustmentBase = regexp.MustCompile(`^(0|[1-9][0-9]{0,11})(\.[0-9]{1,12})?$`)

// This handler is only mounted on the admin group. The reviewer attests the
// base amount, not an arbitrary debit or seller rate. Recompute both amounts
// under the original policy and compare against the accepted preview.
func (s *Server) routingAdjustment(confirm bool) gin.HandlerFunc {
	return func(c *gin.Context) {
		if c.GetInt(middleware.CtxKeyUserID) <= 0 {
			response.Error(c, 403, 403, "a named administrator is required")
			return
		}
		var req struct {
			Version     int64               `json:"bundle_version_id"`
			Base        string              `json:"corrected_base"`
			OperationID string              `json:"operation_id"`
			Reason      string              `json:"reason"`
			Expected    *billing.Adjustment `json:"expected_delta"`
		}
		id := c.Param("request_id")
		if json.UnmarshalRead(c.Request.Body, &req, json.RejectUnknownMembers(true)) != nil || req.Version <= 0 || len(id) == 0 || len(id) > 128 || !adjustmentBase.MatchString(req.Base) {
			response.BadRequest(c, "invalid adjustment identity or decimal amount")
			return
		}
		var delta billing.Adjustment
		var err error
		if confirm {
			op, parseErr := uuid.Parse(req.OperationID)
			if parseErr != nil || op == uuid.Nil || req.Expected == nil || strings.TrimSpace(req.Reason) == "" || len(req.Reason) > 1024 {
				response.BadRequest(c, "operation_id, reason and expected_delta required")
				return
			}
			delta, err = s.reconciliation.ConfirmAdjustment(c.Request.Context(), id, req.Version, billing.Correction{Actor: routingActor(c), OperationID: op.String(), Base: req.Base, Expected: *req.Expected, Reason: req.Reason})
		} else {
			base, _ := new(big.Rat).SetString(req.Base)
			delta, err = s.reconciliation.PreviewAdjustment(c.Request.Context(), id, req.Version, base)
		}
		if err != nil {
			if confirm {
				s.adjustmentFailures.Add(1)
			}
			routingCatalogError(c, err)
			return
		}
		response.Success(c, gin.H{"request_id": id, "bundle_version_id": req.Version, "corrected_base": req.Base, "delta": delta, "confirmed": confirm})
	}
}
