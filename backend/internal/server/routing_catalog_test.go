package server

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/DevilGenius/airgate-core/internal/routingbundle"
	"github.com/gin-gonic/gin"
)

func TestRoutingCatalogUnavailableDoesNotPanic(t *testing.T) {
	r := gin.New()
	s := &Server{}
	s.registerRoutingCatalogRoutes(r.Group("/admin"))
	w := httptest.NewRecorder()
	r.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/admin/routing/bindings", nil))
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

func TestRoutingCompileAndPreviewRoutesAreRegistered(t *testing.T) {
	r := gin.New()
	s := &Server{}
	s.registerRoutingCatalogRoutes(r.Group("/admin"))
	for _, path := range []string{"/admin/routing/drafts/1/publish", "/admin/routing/bundles/1/preview"} {
		w := httptest.NewRecorder()
		r.ServeHTTP(w, httptest.NewRequest(http.MethodPost, path, nil))
		if w.Code != http.StatusServiceUnavailable {
			t.Fatalf("%s: %d", path, w.Code)
		}
	}
}

func TestRoutingPublicationRejectsInvalidOperationAndRemovesOldRoutes(t *testing.T) {
	s := &Server{routingCatalog: &routingbundle.Repository{}}
	s.initRoutingRuntime()
	r := gin.New()
	s.registerRoutingCatalogRoutes(r.Group("/admin"))
	w := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, "/admin/routing/drafts/1/publish", strings.NewReader(`{"revision":1,"generation":0,"operation_id":"test"}`))
	req.Header.Set("Content-Type", "application/json")
	r.ServeHTTP(w, req)
	if w.Code != http.StatusBadRequest || !strings.Contains(w.Body.String(), "invalid operation_id") {
		t.Fatal(w.Code, w.Body.String())
	}
	for _, path := range []string{"/admin/routing/drafts/1/build", "/admin/routing/bundles/1/prepare"} {
		w := httptest.NewRecorder()
		r.ServeHTTP(w, httptest.NewRequest(http.MethodPost, path, nil))
		if w.Code != http.StatusNotFound {
			t.Fatalf("obsolete endpoint retained: %s", path)
		}
	}
}
