package bridge

import (
	"errors"
	"strings"
	"testing"

	"github.com/DevilGenius/airgate-sdk/protocol"
)

func TestResponsesImageURLForms(t *testing.T) {
	const prefix = `{"input":[{"role":"user","content":[{"type":"input_image",`
	const suffix = `}]},{"role":"user","content":"describe"}]}`
	for _, fields := range []string{
		`"image_url":"https://example.org/a.png","detail":"high"`,
		`"image_url":{"url":"https://example.org/a.png","detail":"high"}`,
		`"image_url":{"url":"https://example.org/a.png"},"detail":"high"`,
	} {
		raw := protocol.RawRequest{Body: []byte(prefix + fields + suffix)}
		for _, target := range []protocol.ID{"chat", "messages", "gemini"} {
			got, err := Convert("responses", target, raw, Conversion{})
			body := string(got.Body)
			if err != nil || !strings.Contains(body, "https://example.org/a.png") || target == "chat" && !strings.Contains(body, `"detail":"high"`) {
				t.Fatalf("%s -> %s: %s %v", fields, target, body, err)
			}
		}
	}
	for _, fields := range []string{
		`"file_id":"file-1"`, `"image_url":{}`, `"image_url":{"url":"file:///img"}`,
		`"image_url":{"url":"https://example.org/a.png","detail":"low"},"detail":"high"`,
	} {
		if _, err := Convert("responses", "chat", protocol.RawRequest{Body: []byte(prefix + fields + suffix)}, Conversion{}); !errors.Is(err, protocol.ErrUnsupportedSemantics) {
			t.Fatalf("%s: %v", fields, err)
		}
	}
	raw := protocol.RawRequest{Body: []byte(`{"input":[{"type":"function_call","name":"photo","call_id":"c","arguments":"{}"},{"type":"function_call_output","call_id":"c","output":[{"type":"input_image","image_url":{"url":"data:image/png;base64,YQ=="}}]}]}`)}
	got, err := Convert("responses", "messages", raw, Conversion{})
	if err != nil || !strings.Contains(string(got.Body), `"data":"YQ=="`) {
		t.Fatalf("tool result: %s %v", got.Body, err)
	}
}

func TestSingleCandidateRequestOnlyAcrossProtocols(t *testing.T) {
	for _, tc := range []struct {
		from protocol.ID
		body string
	}{
		{"chat", `{"messages":[{"role":"user","content":"x"}],"n":COUNT}`},
		{"gemini", `{"contents":[{"parts":[{"text":"x"}]}],"generationConfig":{"candidateCount":COUNT}}`},
		{"gemini", `{"contents":[{"parts":[{"text":"x"}]}],"generation_config":{"candidate_count":COUNT}}`},
	} {
		for _, count := range []string{"1", "null", "2", "0", `"2"`} {
			raw := protocol.RawRequest{Body: []byte(strings.Replace(tc.body, "COUNT", count, 1))}
			native, err := Convert(tc.from, tc.from, raw, Conversion{})
			if err != nil || string(native.Body) != string(raw.Body) {
				t.Fatal("native request changed", err)
			}
			_, err = Convert(tc.from, "messages", raw, Conversion{})
			if count == "1" || count == "null" {
				if err != nil {
					t.Fatal(string(raw.Body), err)
				}
			} else if !errors.Is(err, protocol.ErrUnsupportedSemantics) {
				t.Fatal(string(raw.Body), err)
			}
		}
	}
}

func TestGeminiRejectsMixedCandidates(t *testing.T) {
	const a = `{"index":0,"content":{"parts":[{"text":"A"}]}}`
	const b = `{"index":1,"content":{"parts":[{"text":"B"}]}}`
	for _, candidates := range []string{a + "," + b, b} {
		body := `{"candidates":[` + candidates + `]}`
		doc := Response{From: "gemini", To: "chat"}
		if out, err := doc.JSON([]byte(body)); !errors.Is(err, protocol.ErrUnsupportedSemantics) || len(out) != 0 {
			t.Fatal(body, string(out), err)
		}
		r := Response{From: "gemini", To: "chat"}
		for _, frame := range []string{`{"usageMetadata":{"promptTokenCount":2}}`, `{"candidates":[` + a + `]}`} {
			if _, err := r.Frame([]byte("data: " + frame)); err != nil {
				t.Fatal(err)
			}
		}
		if out, err := r.Frame([]byte("data: " + body)); !errors.Is(err, protocol.ErrUnsupportedSemantics) || len(out) != 0 || r.text.String() != "A" || r.Finished() {
			t.Fatal(body, string(out), r.text.String(), err)
		}
	}
}

func TestGeminiMergeKeepsToolTurnsSeparate(t *testing.T) {
	raw := protocol.RawRequest{Body: []byte(`{"input":[{"role":"user","content":"A"},{"role":"user","content":"B"},{"type":"function_call","name":"first","call_id":"a","arguments":"{}"},{"type":"function_call","name":"second","call_id":"b","arguments":"{}"},{"type":"function_call_output","call_id":"a","output":"1"},{"type":"function_call_output","call_id":"b","output":"2"},{"role":"user","content":"C"},{"role":"user","content":"D"}]}`)}
	got, err := Convert("responses", "gemini", raw, Conversion{})
	if err != nil {
		t.Fatal(err)
	}
	m, err := decode(got.Body)
	turns := list(m["contents"])
	if err != nil || len(turns) != 4 {
		t.Fatal(string(got.Body), err)
	}
	for i, key := range []string{"text", "functionCall", "functionResponse", "text"} {
		parts := list(obj(turns[i])["parts"])
		if len(parts) != 2 || obj(parts[0])[key] == nil || obj(parts[1])[key] == nil {
			t.Fatal(string(got.Body))
		}
	}
}

func BenchmarkGeminiMergeUserTurns(b *testing.B) {
	raw := protocol.RawRequest{Body: []byte(`{"store":false,"input":[` + strings.Repeat(`{"role":"user","content":"`+strings.Repeat("x", 970)+`"},`, 1940) + `{"role":"user","content":"end"}]}`)}
	b.ReportAllocs()
	for b.Loop() {
		if _, err := Convert("responses", "gemini", raw, Conversion{}); err != nil {
			b.Fatal(err)
		}
	}
}
