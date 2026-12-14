package bridge

import (
	"encoding/json/jsontext"
	"encoding/json/v2"
	"slices"
	"strings"
	"testing"

	"github.com/DevilGenius/airgate-sdk/protocol"
)

func TestResponsesContentAndToolRequirements(t *testing.T) {
	for _, tc := range []struct {
		fields   string
		features []string
	}{
		{`"input":[{"role":"user","content":[{"type":"input_text","text":"image_generation input_audio"}]}],"tools":[{"type":"function","parameters":{"type":"image_generation"}}]`, []string{"tools"}},
		{`"input":[{"type":"custom_tool_call_output","output":[{"type":"input_\u0069mage"},{"type":"input_image"}]}]`, []string{"image"}},
		{`"input":[{"role":"user","content":[{"type":"input_file"},{"type":"input_video"},{"type":"input_audio"}]}],"modalities":["audio"]`, []string{"file", "video", "audio"}},
		{`"tools":[{"type":"function","strict":true},{"type":"web_search_preview"},{"type":"image_generation"}]`, []string{"tools", "strict_tools", "search", "image_generation"}},
		{`"tools":[{"type":"namespace","tools":[{"type":"image_generation"}]}]`, []string{"tools", "image_generation"}},
		{`"tool_choice":{"type":"image_generation"}`, []string{"tool_choice", "image_generation"}},
		{`"input":[{"type":"additional_tools","tools":[{"type":"image_generation"}]}]`, []string{"image_generation"}},
	} {
		var fields map[string]jsontext.Value
		if err := json.Unmarshal([]byte(`{"model":"x",`+tc.fields+`}`), &fields); err != nil {
			t.Fatal(err)
		}
		_, _, r, err := Inspect(fields)
		if err != nil || !slices.Equal(r.Features, tc.features) {
			t.Errorf("%s: %v %v", tc.fields, r.Features, err)
		}
	}
}

func TestResponsesChatAliasWithImages(t *testing.T) {
	data := []byte(`{"model":"m","instructions":"after","messages":[{"role":"system","content":"before"},{"role":"user","content":[{"type":"text","text":"check"},{"type":"image_url","image_url":{"url":"data:image/png;base64,QUJD","detail":"high"}}]}],"vendor":9007199254740993}`)
	var fields map[string]jsontext.Value
	if err := json.Unmarshal(data, &fields); err != nil {
		t.Fatal(err)
	}
	out, err := Normalize("responses", data, fields)
	if err != nil {
		t.Fatal(err)
	}
	for _, expected := range []string{`"before\n\nafter"`, `"input_image"`, `"detail":"high"`, `9007199254740993`, `"input_text"`} {
		if !strings.Contains(string(out), expected) {
			t.Error(expected, string(out))
		}
	}
	wire, err := Convert("chat", "responses", protocol.RawRequest{Body: []byte(`{"model":"m","messages":[{"role":"user","content":[{"type":"image_url","image_url":{"url":"https://example.test/a","detail":"low"}}]}]}`)}, Conversion{})
	if err != nil || !strings.Contains(string(wire.Body), `"detail":"low"`) {
		t.Fatal(string(wire.Body), err)
	}
}
