package httpjson

import (
	"encoding/json/jsontext"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"
)

func TestBindingUsesSingleStrictValueAndGinValidation(t *testing.T) {
	type input struct {
		ID int `json:"id" binding:"required"`
	}
	for _, body := range []string{`{"id":1,"id":2}`, `{"id":1} {}`, `{"ID":1}`, `{"id":0}`, "{\"id\":1,\"s\":\"\xff\"}"} {
		request := httptest.NewRequest(http.MethodPost, "/", strings.NewReader(body))
		var b Binding
		if b.Bind(request, new(input)) == nil || b.BindBody([]byte(body), new(input)) == nil {
			t.Fatalf("accepted invalid input %q", body)
		}
	}
	c, _ := gin.CreateTestContext(httptest.NewRecorder())
	c.Request = httptest.NewRequest(http.MethodPost, "/", strings.NewReader(`{"id":7}`))
	for range 2 {
		var got input
		if err := c.ShouldBindBodyWith(&got, Binding{}); err != nil || got.ID != 7 {
			t.Fatalf("cached body: %+v, %v", got, err)
		}
	}
}

func TestInvalidResponseDoesNotCommitPartialJSON(t *testing.T) {
	w := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(w)
	Write(c, http.StatusOK, map[string]any{"invalid": jsontext.Value(`{"incomplete":`)})
	if w.Code != http.StatusInternalServerError || !c.IsAborted() || w.Body.Len() != 0 {
		t.Fatalf("invalid response committed: %d %q", w.Code, w.Body.String())
	}
}
