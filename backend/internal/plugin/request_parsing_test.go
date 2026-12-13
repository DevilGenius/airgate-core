package plugin

import (
	"bytes"

	"mime/multipart"

	"testing"
)

func TestParseBody(t *testing.T) {
	t.Parallel()

	body := []byte(`{"model":"gpt-4.1","stream":false,"metadata":{"user_id":"session-123"}}`)

	parsed := parseBody(body, "application/json")
	if parsed.Model != "gpt-4.1" {
		t.Fatalf("Model = %q, want %q", parsed.Model, "gpt-4.1")
	}
	if parsed.SessionID != "session-123" {
		t.Fatalf("SessionID = %q, want %q", parsed.SessionID, "session-123")
	}
	if parsed.Stream {
		t.Fatalf("Stream = true, want false")
	}
}

func TestParseBody_StreamTrue(t *testing.T) {
	t.Parallel()

	body := []byte(`{"model":"gpt-4.1","stream":true,"metadata":{"user_id":"sess-1"}}`)

	parsed := parseBody(body, "application/json")
	if parsed.Model != "gpt-4.1" {
		t.Fatalf("Model = %q, want %q", parsed.Model, "gpt-4.1")
	}
	if !parsed.Stream {
		t.Fatalf("Stream = false, want true")
	}
	if parsed.SessionID != "sess-1" {
		t.Fatalf("SessionID = %q, want %q", parsed.SessionID, "sess-1")
	}
}

func TestParseBody_MultipartIgnoresFileParts(t *testing.T) {
	t.Parallel()

	var body bytes.Buffer
	writer := multipart.NewWriter(&body)
	file, err := writer.CreateFormFile("image", "input.png")
	if err != nil {
		t.Fatalf("CreateFormFile error: %v", err)
	}
	if _, err := file.Write(bytes.Repeat([]byte("x"), 1024)); err != nil {
		t.Fatalf("file.Write error: %v", err)
	}
	if err := writer.WriteField("model", " gpt-image-1 "); err != nil {
		t.Fatalf("WriteField(model) error: %v", err)
	}
	if err := writer.WriteField("stream", "true"); err != nil {
		t.Fatalf("WriteField(stream) error: %v", err)
	}
	if err := writer.Close(); err != nil {
		t.Fatalf("writer.Close error: %v", err)
	}

	parsed := parseBody(body.Bytes(), writer.FormDataContentType())
	if parsed.Model != "gpt-image-1" {
		t.Fatalf("Model = %q, want %q", parsed.Model, "gpt-image-1")
	}
	if !parsed.Stream {
		t.Fatalf("Stream = false, want true")
	}
}

func TestParseBody_ReasoningEffort(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name string
		body string
		want string
	}{
		{
			name: "openai flat",
			body: `{"model":"gpt-5","reasoning_effort":"x-high"}`,
			want: "xhigh",
		},
		{
			name: "openai nested",
			body: `{"model":"gpt-5","reasoning":{"effort":"high"}}`,
			want: "high",
		},
		{
			name: "anthropic output effort",
			body: `{"model":"claude-opus-4-6","output_config":{"effort":"max"}}`,
			want: "max",
		},
		{
			name: "anthropic output maximum effort",
			body: `{"model":"claude-opus-4-6","output_config":{"effort":"maximum"}}`,
			want: "max",
		},
		{
			name: "anthropic output ultra effort",
			body: `{"model":"claude-opus-4-6","output_config":{"effort":"ultra"}}`,
			want: "ultra",
		},
		{
			name: "thinking budget does not supply effort",
			body: `{"model":"claude-opus-4-6","thinking":{"type":"enabled","budget_tokens":32768}}`,
			want: "",
		},
		{
			name: "openai max",
			body: `{"model":"gpt-6-astra","reasoning":{"effort":"max"}}`,
			want: "max",
		},
		{
			name: "openai ultra",
			body: `{"model":"gpt-6-astra","reasoning":{"effort":"ultra"}}`,
			want: "ultra",
		},
		{
			name: "openai none",
			body: `{"model":"gpt-6-astra","reasoning":{"effort":"none"}}`,
			want: "none",
		},
		{
			name: "missing effort",
			body: `{"model":"gpt-6-astra","input":"hello"}`,
			want: "",
		},
		{
			name: "empty output config does not supply effort",
			body: `{"model":"claude-opus-4-6","output_config":{}}`,
			want: "",
		},
	}

	for _, tt := range tests {
		tt := tt
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			parsed := parseBody([]byte(tt.body), "application/json")
			if parsed.ReasoningEffort != tt.want {
				t.Fatalf("ReasoningEffort = %q, want %q", parsed.ReasoningEffort, tt.want)
			}
		})
	}
}
