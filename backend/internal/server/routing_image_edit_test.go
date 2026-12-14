package server

import (
	"bytes"
	"encoding/json/v2"
	"mime/multipart"
	"net/http"
	"strings"
	"testing"

	"github.com/DevilGenius/airgate-core/internal/auth"
	"github.com/DevilGenius/airgate-sdk/protocol"
)

func TestNativeImageEditMultipart(t *testing.T) {
	var body bytes.Buffer
	w := multipart.NewWriter(&body)
	for k, v := range map[string]string{"model": "alias", "prompt": "edit", "n": "1", "stream": "true"} {
		if err := w.WriteField(k, v); err != nil {
			t.Fatal(err)
		}
	}
	for _, k := range []string{"image[]", "image[]", "mask"} {
		part, err := w.CreateFormFile(k, "input.png")
		if err != nil {
			t.Fatal(err)
		}
		_, _ = part.Write([]byte("\x89PNG\r\n\x1a\n"))
	}
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
	data, err := nativeImageEditJSON(body.Bytes(), w.Boundary())
	if err != nil {
		t.Fatal(err)
	}
	var msg struct {
		Model  string   `json:"model"`
		Images []string `json:"image"`
		Mask   string   `json:"mask"`
		N      int      `json:"n"`
		Stream bool     `json:"stream"`
	}
	if err := json.Unmarshal(data, &msg); err != nil || msg.Model != "alias" || len(msg.Images) != 2 || !strings.HasPrefix(msg.Mask, "data:image/png;base64,") || msg.N != 1 || !msg.Stream {
		t.Fatal(string(data), err)
	}
	if _, err := nativeImageEditJSON(body.Bytes(), "wrong"); err == nil {
		t.Fatal("accepted invalid boundary")
	}
}

func TestNativeGroupOperationsAndTrustedHeaders(t *testing.T) {
	for operation, permission := range map[protocol.Operation]string{"image.generate": "images.generate", "image.edit": "images.edit", "generate": "responses.image_generation"} {
		iface := protocol.Interface{Protocol: "images", Operation: operation}
		var req protocol.Requirements
		if operation == "generate" {
			iface.Protocol = "responses"
			req.Features = []string{"tools", "image_generation"}
		}
		if nativeOperationAllowed(nil, iface, req) || !nativeOperationAllowed(map[string]bool{permission: true}, iface, req) {
			t.Error(operation)
		}
	}
	src := make(http.Header)
	src.Set("x-airgate-session-scope", "spoof")
	src.Set("x-airgate-service-tier", "priority")
	src.Set("x-codex-beta-features", "keep")
	src.Set("Authorization", "secret")
	h := nativeInputHeaders(src, &auth.APIKeyInfo{UserID: 1, KeyID: 2, GroupID: 3, GroupServiceTier: "flex"}, "responses")
	if h["x-airgate-session-scope"] == "spoof" || h["x-airgate-session-scope"] == "" || h["x-airgate-service-tier"] != "flex" || h["authorization"] != "" || h["x-codex-beta-features"] != "keep" {
		t.Fatal(h)
	}
}
