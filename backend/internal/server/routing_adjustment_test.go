package server

import (
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/DevilGenius/airgate-core/internal/server/middleware"
	"github.com/gin-gonic/gin"
)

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
