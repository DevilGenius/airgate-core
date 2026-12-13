package handler

import (
	"encoding/json/v2"
	"errors"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"

	"github.com/DevilGenius/airgate-core/internal/server/dto"
)

func TestGroupMutationsRejectRemovedRouteFields(t *testing.T) {
	for _, field := range []string{"platform", "dispatch_dsl", "model_routing", "model_policy", "account_type_model_policies"} {
		for _, v := range []any{new(dto.CreateGroupReq), new(dto.UpdateGroupReq)} {
			c, _ := gin.CreateTestContext(httptest.NewRecorder())
			c.Request = httptest.NewRequest("POST", "/", strings.NewReader(`{"name":"group","subscription_type":"standard","`+field+`":{}}`))
			if err := bindGroupJSON(c, v); !errors.Is(err, json.ErrUnknownName) {
				t.Fatalf("%T: %s not rejected: %v", v, field, err)
			}
		}
	}
}
