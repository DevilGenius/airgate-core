package bridge

import (
	"bytes"
	"encoding/json/jsontext"
	"encoding/json/v2"
	"strings"
	"testing"

	"github.com/DevilGenius/airgate-sdk/protocol"
)

func TestDecodeFieldsViews(t *testing.T) {
	body := []byte(` { "model":"m", "in\u0070ut" : [ {"content":"escaped \""} ], "count":9007199254740993, "options":null } `)
	var want map[string]jsontext.Value
	if err := json.Unmarshal(body, &want); err != nil {
		t.Fatal(err)
	}
	got, err := DecodeFields(body)
	if err != nil || len(got) != len(want) {
		t.Fatal(err, got)
	}
	for k, value := range want {
		v := got[k]
		if !bytes.Equal(v, value) || cap(v) != len(v) || &v[0] != &body[bytes.Index(body, value)] {
			t.Fatalf("%s not a bounded view: %s", k, v)
		}
	}
	for _, invalid := range []string{`{"x":1,"\u0078":2}`, `{"input":[{"x":1,"x":2}]}`, `{"input":[]} true`, `{"a":[}`} {
		if _, err := DecodeFields([]byte(invalid)); err == nil {
			t.Fatal(invalid)
		}
	}
}

func TestLongResponsesEnvelopeProjection(t *testing.T) {
	body := []byte(`{"model":"m","input":[{"type":"reasoning","encrypted_content":"` + strings.Repeat("s", 1<<20) + `"},{"role":"user","content":"hello"}],"tools":[{"type":"function","name":"read","parameters":{"type":"object","properties":{"x":{"const":9007199254740993}}}}],"max_output_tokens":1234}`)
	for _, to := range []protocol.ID{"chat", "messages", "gemini"} {
		wire, err := Convert("responses", to, protocol.RawRequest{Body: body}, Conversion{})
		if err != nil || len(wire.Body) > 1024 || !bytes.Contains(wire.Body, []byte("hello")) || !bytes.Contains(wire.Body, []byte("9007199254740993")) || !bytes.Contains(wire.Body, []byte("1234")) {
			t.Fatalf("%s: length=%d err=%v", to, len(wire.Body), err)
		}
	}
	for _, bad := range []string{`{"input":"x","in\u0070ut":[]}`, `{"input":"x"} trailing`, `{"input":[{"type":"reasoning","hidden":{"x":1,"x":2}}]}`, `{"input":"x","previous_response_id":"private"}`} {
		if _, err := Convert("responses", "messages", protocol.RawRequest{Body: []byte(bad)}, Conversion{}); err == nil {
			t.Fatal(bad)
		}
	}
}

func TestHistoryToolFilterRetainsEscapedDeclarations(t *testing.T) {
	for _, key := range []string{`"tools"`, `"t\u006fols"`} {
		body := []byte(`{"input":[{"type":"additional_tools",` + key + `:[{"type":"web_search"}]},{"role":"user","content":"tools"}]}`)
		original := bytes.Clone(body)
		fields, err := DecodeFields(body)
		if err != nil {
			t.Fatal(err)
		}
		out, err := ApplyToolPolicy(body, fields, func(string) string { return "strip" })
		if err != nil || !bytes.Equal(original, body) || bytes.Contains(out, []byte("web_search")) || !bytes.Contains(out, []byte(`"content":"tools"`)) {
			t.Fatal(string(out), err)
		}
	}
}

func BenchmarkLongNativeInspection(b *testing.B) {
	body := []byte(`{"model":"m","input":[` + strings.Repeat(`{"role":"user","content":[{"type":"input_text","text":"use tools to read this file `+strings.Repeat("x", 925)+`"}]},`, 1940) + `{"role":"user","content":"end"}]}`)
	b.ReportAllocs()
	for b.Loop() {
		fields, err := DecodeFields(body)
		if err != nil {
			b.Fatal(err)
		}
		if _, err := ApplyToolPolicy(body, fields, func(string) string { return "allow" }); err != nil {
			b.Fatal(err)
		}
		if _, _, _, err := Inspect(fields); err != nil {
			b.Fatal(err)
		}
	}
}

func BenchmarkResponsesLongContext(b *testing.B) {
	for _, tc := range []struct{ name, turn string }{
		{"text", `{"role":"user","content":"` + strings.Repeat("x", 970) + `"}`},
		{"sealed", `{"type":"reasoning","summary":[],"encrypted_content":"` + strings.Repeat("s", 900) + `"},{"type":"message","role":"assistant","content":"answer"}`},
	} {
		body := []byte(`{"store":false,"input":[` + strings.Repeat(tc.turn+`,`, 1940) + `{"role":"user","content":"end"}]}`)
		for _, out := range []protocol.ID{"messages", "gemini"} {
			b.Run(tc.name+"/"+string(out), func(b *testing.B) {
				b.ReportAllocs()
				for b.Loop() {
					if _, err := Convert("responses", out, protocol.RawRequest{Body: body}, Conversion{}); err != nil {
						b.Fatal(err)
					}
				}
			})
		}
	}
}
