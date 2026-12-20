package server

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"

	"github.com/DevilGenius/airgate-core/internal/infra/store/catalog"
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

func TestPendingRoutingCursorRequiresTimestampAndID(t *testing.T) {
	s := &Server{routingCatalog: catalog.New(nil)}
	r := gin.New()
	s.registerRoutingCatalogRoutes(r.Group("/admin"))
	for _, query := range []string{"after_id=attempt:1", "after=2026-01-01T00:00:00Z", "after=bad&after_id=request:1", "before=2026-01-01T00:00:00Z&after=2026-01-02T00:00:00Z&after_id=request:1"} {
		w := httptest.NewRecorder()
		r.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/admin/routing/attempts/pending?"+query, nil))
		if w.Code != http.StatusBadRequest {
			t.Fatalf("%s: %d %s", query, w.Code, w.Body.String())
		}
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

func TestRoutingDraftRequiresTitleOnFirstSave(t *testing.T) {
	s := &Server{routingCatalog: catalog.New(nil)}
	r := gin.New()
	s.registerRoutingCatalogRoutes(r.Group("/admin"))
	for _, body := range []string{`{"payload":{"requests":[]}}`, `{"title":"   ","payload":{"requests":[]}}`} {
		w := httptest.NewRecorder()
		r.ServeHTTP(w, httptest.NewRequest(http.MethodPost, "/admin/routing/drafts", strings.NewReader(body)))
		if w.Code != http.StatusBadRequest || !strings.Contains(w.Body.String(), "title required") {
			t.Fatal(w.Code, w.Body.String())
		}
	}
}

func TestRoutingPublicationRejectsInvalidOperationAndRemovesOldRoutes(t *testing.T) {
	s := &Server{routingCatalog: catalog.New(nil)}
	s.initRoutingRuntime()
	r := gin.New()
	s.registerRoutingCatalogRoutes(r.Group("/admin"))
	w := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, "/admin/routing/drafts/1/publish", strings.NewReader(`{"draft_version":1,"generation":0,"operation_id":"test"}`))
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

func TestRoutingBindingRejectsDuplicateGroupsAndRemovesGroupCentricRoute(t *testing.T) {
	s := &Server{routingCatalog: catalog.New(nil)}
	router := gin.New()
	s.registerRoutingCatalogRoutes(router.Group("/admin"))
	for _, test := range []struct {
		path string
		body string
		code int
	}{
		{"/admin/routing/bundles/1/bindings", `{"changes":[{"group_id":1,"action":"bind"},{"group_id":1,"action":"unbind"}]}`, http.StatusBadRequest},
		{"/admin/routing/bundles/1/bindings", `{"changes":[{"group_id":1}]}`, http.StatusBadRequest},
		{"/admin/routing/bindings/1", `{"bundle_id":2,"revision":0}`, http.StatusNotFound},
	} {
		request := httptest.NewRequest(http.MethodPut, test.path, strings.NewReader(test.body))
		request.Header.Set("Content-Type", "application/json")
		writer := httptest.NewRecorder()
		router.ServeHTTP(writer, request)
		if writer.Code != test.code {
			t.Fatalf("%s: got %d, want %d: %s", test.path, writer.Code, test.code, writer.Body.String())
		}
	}
}

func TestRoutingMemberPriorityRequiresOneValidOperation(t *testing.T) {
	s := &Server{routingCatalog: catalog.New(nil)}
	router := gin.New()
	s.registerRoutingCatalogRoutes(router.Group("/admin"))
	for _, body := range []string{
		`{"account_ids":[],"priority":0}`,
		`{"account_ids":[1,1],"priority":0}`,
		`{"account_ids":[1],"priority":null}`,
		`{"account_ids":[1],"priority":100000}`,
		`{"account_ids":[1],"priority":0,"priority_offset":3}`,
		`{"account_ids":[1],"priority_offset":0}`,
		`{"account_ids":[1],"priority_offset":1.5}`,
		`{"account_ids":[1],"priority_offset":-199999}`,
		`{"account_ids":[1],"priority_sequence":{"step":1,"group_size":2}}`,
		`{"account_ids":[1],"priority_sequence":{"initial":0,"step":0,"group_size":2}}`,
		`{"account_ids":[1],"priority_sequence":{"initial":0,"step":1,"group_size":0}}`,
		`{"account_ids":[1],"priority":1,"group_ids":[1]}`,
		`{"account_ids":[1],"priority":1} {}`,
	} {
		request := httptest.NewRequest(http.MethodPost, "/admin/routing/groups/1/members/priority", strings.NewReader(body))
		writer := httptest.NewRecorder()
		router.ServeHTTP(writer, request)
		if writer.Code != http.StatusBadRequest {
			t.Fatalf("%s: got %d: %s", body, writer.Code, writer.Body.String())
		}
	}
}

func TestRoutingMemberChangesRejectInvalidBatches(t *testing.T) {
	s := &Server{routingCatalog: catalog.New(nil)}
	router := gin.New()
	s.registerRoutingCatalogRoutes(router.Group("/admin"))
	for _, test := range []struct {
		path string
		body string
		code int
	}{
		{"/admin/routing/groups/1/members", `{"changes":[]}`, http.StatusBadRequest},
		{"/admin/routing/groups/1/members", `{"changes":[{"account_id":1}]}`, http.StatusBadRequest},
		{"/admin/routing/groups/1/members", `{"changes":[{"account_id":1,"priority":1.5}]}`, http.StatusBadRequest},
		{"/admin/routing/groups/1/members", `{"changes":[{"account_id":1,"priority":-100000}]}`, http.StatusBadRequest},
		{"/admin/routing/groups/1/members", `{"changes":[{"account_id":1,"priority":0},{"account_id":1,"priority":null}]}`, http.StatusBadRequest},
		{"/admin/routing/groups/1/members", `{"changes":[{"account_id":1,"pool":"*"}]}`, http.StatusBadRequest},
		{"/admin/routing/groups/1/members", `{"changes":[{"account_id":1,"priority":50,"weight":100}]}`, http.StatusBadRequest},
		{"/admin/routing/groups/1/priorities", `{"changes":[]}`, http.StatusNotFound},
		{"/admin/routing/groups/1/priorities/1", `{"priority":0}`, http.StatusNotFound},
	} {
		request := httptest.NewRequest(http.MethodPut, test.path, strings.NewReader(test.body))
		request.Header.Set("Content-Type", "application/json")
		writer := httptest.NewRecorder()
		router.ServeHTTP(writer, request)
		if writer.Code != test.code {
			t.Fatalf("%s %s: got %d, want %d: %s", test.path, test.body, writer.Code, test.code, writer.Body.String())
		}
	}
}
