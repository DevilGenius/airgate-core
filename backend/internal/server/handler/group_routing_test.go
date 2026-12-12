package handler

import (
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/DevilGenius/airgate-core/internal/server/dto"
	"github.com/gin-gonic/gin"
)

func TestGroupMutationsRejectRemovedRouteFields(t *testing.T) {
	for _, field := range []string{"platform", "dispatch_dsl", "model_routing", "model_policy", "account_type_model_policies"} {
		for _, v := range []any{new(dto.CreateGroupReq), new(dto.UpdateGroupReq)} {
			c, _ := gin.CreateTestContext(httptest.NewRecorder())
			c.Request = httptest.NewRequest("POST", "/", strings.NewReader(`{"name":"group","subscription_type":"standard","`+field+`":{}}`))
			if err := bindGroupJSON(c, v); err == nil || !strings.Contains(err.Error(), "unknown field") {
				t.Fatalf("%T: %s not rejected: %v", v, field, err)
			}
		}
	}
}
