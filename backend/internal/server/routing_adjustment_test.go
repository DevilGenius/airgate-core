package server

import (
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"

	"github.com/DevilGenius/airgate-core/internal/server/middleware"
)

func TestOnlyFailedAdjustmentConfirmationsIncrementCounter(t *testing.T) {
	s := &Server{} // no ledger: valid review requests reach the conflict path
	for _, confirm := range []bool{false, true} {
		w := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(w)
		c.Request = httptest.NewRequest("POST", "/", strings.NewReader(`{"bundle_version_id":1,"corrected_base":"1","operation_id":"10000000-0000-0000-0000-000000000001","expected_delta":{},"reason":"review"}`))
		c.Set(middleware.CtxKeyUserID, 42)
		c.Params = gin.Params{{Key: "request_id", Value: "root"}}
		s.routingAdjustment(confirm)(c)
		if w.Code != 409 || (s.adjustmentFailures.Load() == 1) != confirm {
			t.Fatalf("confirm=%v status=%d failures=%d", confirm, w.Code, s.adjustmentFailures.Load())
		}
	}
}

func TestAdjustmentRejectsUnauditedOrAmbiguousRequests(t *testing.T) {
	for _, tc := range []struct {
		actor  int
		body   string
		status int
	}{
		{0, `{}`, 403},
		{42, `{"bundle_version_id":1,"corrected_base":0.2}`, 400},
		{42, `{"bundle_version_id":1,"corrected_base":"-1"}`, 400},
		{42, `{"bundle_version_id":1,"corrected_base":"1","actor":"admin:1"}`, 400},
		{42, `{"bundle_version_id":1,"corrected_base":"1"} {}`, 400},
		{42, `{"bundle_version_id":1,"corrected_base":"1"}`, 400},
	} {
		w := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(w)
		c.Request = httptest.NewRequest("POST", "/", strings.NewReader(tc.body))
		c.Set(middleware.CtxKeyUserID, tc.actor)
		c.Params = gin.Params{{Key: "request_id", Value: "root"}}
		(&Server{}).routingAdjustment(true)(c)
		if w.Code != tc.status {
			t.Fatalf("%s: HTTP %d", tc.body, w.Code)
		}
	}
}
