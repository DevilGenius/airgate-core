package server

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/gin-gonic/gin"
)

func TestRoutingCatalogUnavailableDoesNotPanic(t *testing.T) {
	r := gin.New()
	s := &Server{}
	s.registerRoutingCatalogRoutes(r.Group("/admin"))
	w := httptest.NewRecorder()
	r.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/admin/routing/active", nil))
	if w.Code != http.StatusServiceUnavailable {
		t.Fatalf("got %d: %s", w.Code, w.Body.String())
	}
}

func TestRoutingEditorHasNoActivationEndpoint(t *testing.T) {
	r := gin.New()
	s := &Server{}
	s.registerRoutingCatalogRoutes(r.Group("/admin"))
	for _, route := range r.Routes() {
		if route.Path == "/admin/routing/publish" {
			t.Fatal("unsafe publication endpoint exposed")
		}
	}
}
