package server

import (
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"testing"

	"github.com/DevilGenius/airgate-core/internal/infra/store/catalog"
	"github.com/DevilGenius/airgate-core/internal/routingbundle"
	"github.com/gin-gonic/gin"
)

func TestRoutingIngressIsAttachedButEmptyRuntimeRemainsUnready(t *testing.T) {
	s := &Server{routingCatalog: catalog.New(nil)}
	s.initRoutingRuntime()
	if _, err := s.routingRuntime.CaptureGroup(1, 0); err == nil {
		t.Fatal("empty runtime ready")
	}
	r := gin.New()
	s.registerRoutingCatalogRoutes(r.Group("/admin"))
	w := httptest.NewRecorder()
	r.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/admin/routing/runtime", nil))
	if w.Code != 200 || !strings.Contains(w.Body.String(), `"generation_ingress_attached":true`) {
		t.Fatal(w.Code, w.Body.String())
	}
}

func TestCatalogPlatformsSortedAndDeduplicated(t *testing.T) {
	got := (routingbundle.Catalog{Targets: []routingbundle.Target{{Platform: "b", Enabled: true}, {Platform: "a", Enabled: true}, {Platform: "b", Enabled: true}, {Platform: "inactive"}}}).ExecutionPlatforms()
	if !reflect.DeepEqual(got, []string{"a", "b"}) {
		t.Fatal(got)
	}
}
