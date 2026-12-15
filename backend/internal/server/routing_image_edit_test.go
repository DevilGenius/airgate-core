package server

import (
	"bytes"
	"encoding/json/jsontext"
	"encoding/json/v2"
	"mime/multipart"
	"net/http"
	"slices"
	"strings"
	"testing"

	"github.com/DevilGenius/airgate-core/internal/auth"
	"github.com/DevilGenius/airgate-core/internal/bridge"
	"github.com/DevilGenius/airgate-core/internal/routingbundle"
	"github.com/DevilGenius/airgate-sdk/execution"
	"github.com/DevilGenius/airgate-sdk/metering"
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

func TestNativeImageToolPolicy(t *testing.T) {
	const function = `{"type":"function","name":"image_generation","parameters":{"type":"object","properties":{"z":{"const":9007199254740993},"a":{"type":"string"}}}}`
	for _, tc := range []struct {
		name, input, want string
		enabled           bool
		features          []string
	}{
		{"only tool", `"tools":[{"type":"image_generation","strict":true}],"tool_choice":"image_generation"`, ``, false, nil},
		{"mixed", `"tools":[{"type":" IMAGE_GENERATION "},` + function + `,{"type":"image_generation"}],"tool_choice":{"type":"image_generation"}`, `"tools":[` + function + `]`, false, []string{"tools"}},
		{"other choice", `"tools":[{"type":"web_search"},{"type":"image_generation"}],"tool_choice":"auto"`, `"tool_choice":"auto","tools":[{"type":"web_search"}]`, false, []string{"tools", "tool_choice", "search"}},
		{"choice alone", `"tool_choice":{"type":"image_generation"}`, ``, false, nil},
		{"nested", `"tools":[{"type":"namespace","tools":[{"type":"image_generation"}]}],"tool_choice":{"type":"allowed_tools","tools":[{"type":"image_generation"}]}`, ``, false, nil},
		{"history", `"input":[{"type":"additional_tools","tools":[{"type":"image_generation"}]},{"type":"tool_search_output","tools":[{"type":"image_generation"}]},{"type":"input_image"},{"type":"image_generation_call"}]`, `"input":[{"tools":[],"type":"tool_search_output"},{"type":"input_image"},{"type":"image_generation_call"}]`, false, []string{"image"}},
		{"enabled", `"tools":[{"type":"image_generation"}]`, `"tools":[{"type":"image_generation"}]`, true, []string{"tools", "image_generation"}},
		{"unrelated", `"input":"image_generation","tools":[` + function + `]`, `"input":"image_generation","tools":[` + function + `]`, false, []string{"tools"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			body := []byte(`{"model":"alias",` + tc.input + `}`)
			var fields map[string]jsontext.Value
			if err := json.Unmarshal(body, &fields); err != nil {
				t.Fatal(err)
			}
			wire, err := bridge.ApplyToolPolicy(body, fields, func(name string) string {
				if name == "image_generation" && !tc.enabled {
					return "strip"
				}
				return ""
			})
			if err != nil {
				t.Fatal(err)
			}
			_, _, req, err := bridge.Inspect(fields)
			if err != nil || !slices.Equal(req.Features, tc.features) {
				t.Fatal(string(wire), req.Features, err)
			}
			var sent map[string]jsontext.Value
			if err := json.Unmarshal(wire, &sent); err != nil || string(sent["model"]) != `"alias"` {
				t.Fatal(string(wire), err)
			}
			delete(sent, "model")
			got, err := json.Marshal(sent, json.Deterministic(true))
			if err != nil || string(got) != `{`+tc.want+`}` {
				t.Fatal(string(wire), err)
			}
		})
	}
}

func TestNativeImageEndpointsUseModelRoutes(t *testing.T) {
	catalog, err := routingbundle.DecodeCatalog([]byte(`{
		"bundle_id":1,
		"models":[{"key":"image","enabled":true,"pricing":{
			"currency":"USD","meter_scheme":"openai.images.outputs","meter_scheme_version":1,
			"rates":[{"dimension":"output_images","amount":"0.04","per":"1"}]}}],
		"requests":[{"key":"image","layers":[{"max_attempts":1,"routes":[{
			"pool":"default","model":"image","platform":"openai","execution_template":"api_key","protocol":"images"}]}]}]
	}`))
	if err != nil {
		t.Fatal(err)
	}
	paths := map[string]protocol.Operation{"/v1/images/generations": "image.generate", "/v1/images/edits": "image.edit"}
	template := execution.Template{ID: "api_key", AccountType: "apikey"}
	for path, op := range paths {
		template.Interfaces = append(template.Interfaces, execution.Endpoint{
			Interface: protocol.Interface{Protocol: "images", Operation: op, Transport: "http"},
			HTTPPaths: []string{path}, MeterScheme: "openai.images.outputs", MeterVersion: 1,
		})
	}
	discovery, err := routingbundle.NewDiscovery(map[string]execution.Description{"openai": {
		ContractVersion: execution.ContractVersion, Templates: []execution.Template{template},
		MeterSchemes: []metering.Scheme{{ID: "openai.images.outputs", Version: 1, Dimensions: []string{metering.OutputImages}}},
	}})
	if err != nil {
		t.Fatal(err)
	}
	snapshot, err := routingbundle.Compile(catalog, discovery)
	if err != nil {
		t.Fatal(err)
	}
	// A matching request reaches the balance check without an endpoint grant,
	// even if the group denies the image_generation tool.
	for path := range paths {
		iface, ok := snapshot.NativeHTTP(path)
		if !ok {
			t.Fatalf("missing endpoint %s", path)
		}
		for _, policies := range []map[string]bool{nil, {"tools.deny.image_generation": true}} {
			call := nativeCall{info: &auth.APIKeyInfo{GroupOperationPolicies: policies}, snapshot: snapshot, iface: iface, path: path, writer: &hostWriter{}}
			for model, want := range map[string]int{"image": http.StatusPaymentRequired, "unrouted": http.StatusForbidden} {
				status, message := (&Server{}).executeNative(t.Context(), &nativeObservation{}, call, []byte(`{"model":"`+model+`","prompt":"test"}`))
				if status != want {
					t.Fatalf("%s model=%s policies=%v: got %d %s, want %d", path, model, policies, status, message, want)
				}
			}
		}
	}
}

func TestNativeTrustedHeaders(t *testing.T) {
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
