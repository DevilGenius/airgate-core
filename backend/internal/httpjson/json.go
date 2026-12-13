// Package httpjson binds and renders JSON using the same v2 semantics as the
// gateway, while keeping Gin's validator and cached request bodies.
package httpjson

import (
	"encoding/json/v2"
	"errors"
	"net/http"

	"github.com/gin-gonic/gin"
	"github.com/gin-gonic/gin/binding"
)

type Binding struct{}

func (Binding) Name() string { return "json" }

func (Binding) Bind(req *http.Request, dst any) error {
	if req == nil || req.Body == nil {
		return errors.New("missing JSON request body")
	}
	if err := json.UnmarshalRead(req.Body, dst); err != nil {
		return err
	}
	return binding.Validator.ValidateStruct(dst)
}

func (Binding) BindBody(body []byte, dst any) error {
	if err := json.Unmarshal(body, dst); err != nil {
		return err
	}
	return binding.Validator.ValidateStruct(dst)
}

func Write(c *gin.Context, status int, value any) {
	// Encode before committing the response, so a malformed raw value cannot
	// turn into a partial HTTP 200.
	body, err := json.Marshal(value)
	if err != nil {
		_ = c.Error(err)
		c.AbortWithStatus(http.StatusInternalServerError)
		return
	}
	c.Data(status, "application/json; charset=utf-8", body)
}

func Abort(c *gin.Context, status int, value any) {
	c.Abort()
	Write(c, status, value)
}
