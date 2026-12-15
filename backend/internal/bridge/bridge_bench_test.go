package bridge

import (
	"fmt"
	"strings"
	"testing"

	"github.com/DevilGenius/airgate-sdk/protocol"
)

func BenchmarkResolveStandardPath(b *testing.B) {
	b.Run("Responses", func(b *testing.B) {
		b.ReportAllocs()
		b.RunParallel(func(pb *testing.PB) {
			for pb.Next() {
				if _, _, _, _, ok := ResolveStandardPath("/v1/responses"); !ok {
					b.Fatal("not matched")
				}
			}
		})
	})
	b.Run("GeminiStream", func(b *testing.B) {
		b.ReportAllocs()
		b.RunParallel(func(pb *testing.PB) {
			for pb.Next() {
				if _, _, _, _, ok := ResolveStandardPath("/v1beta/models/gemini-2.5-pro:streamGenerateContent"); !ok {
					b.Fatal("not matched")
				}
			}
		})
	})
}

func makeLongGeminiBody(turns int) []byte {
	var parts []string
	for i := range turns {
		parts = append(parts,
			fmt.Sprintf(`{"role":"user","parts":[{"text":"Question number %d with some typical prompt context."}]}`, i),
			fmt.Sprintf(`{"role":"model","parts":[{"text":"Answer number %d explaining the details concisely."}]}`, i),
		)
	}
	return []byte(`{"systemInstruction":{"parts":[{"text":"You are a helpful coding assistant."}]},"contents":[` + strings.Join(parts, ",") + `],"generationConfig":{"maxOutputTokens":2048,"thinkingConfig":{"thinkingLevel":"HIGH","includeThoughts":true}}}`)
}

func makeLongChatBody(turns int) []byte {
	var parts []string
	parts = append(parts, `{"role":"system","content":"You are a helpful coding assistant."}`)
	for i := range turns {
		parts = append(parts,
			fmt.Sprintf(`{"role":"user","content":"Question number %d with some typical prompt context."}`, i),
			fmt.Sprintf(`{"role":"assistant","reasoning_content":"Step %d reasoning.","content":"Answer number %d explaining the details concisely."}`, i, i),
		)
	}
	return []byte(`{"model":"gpt-6.2-sol","stream":true,"reasoning_effort":"high","messages":[` + strings.Join(parts, ",") + `]}`)
}

func BenchmarkConvertParallel(b *testing.B) {
	chatBody := makeLongChatBody(20)
	geminiBody := makeLongGeminiBody(20)
	streamTrue := true

	b.Run("SameProtocolPassthrough", func(b *testing.B) {
		raw := protocol.RawRequest{Body: chatBody}
		b.ReportAllocs()
		b.RunParallel(func(pb *testing.PB) {
			for pb.Next() {
				if _, err := Convert("chat", "chat", raw, Conversion{}); err != nil {
					b.Fatal(err)
				}
			}
		})
	})
	b.Run("ChatToResponses_20Turns", func(b *testing.B) {
		raw := protocol.RawRequest{Body: chatBody}
		b.ReportAllocs()
		b.RunParallel(func(pb *testing.PB) {
			for pb.Next() {
				if _, err := Convert("chat", "responses", raw, Conversion{}); err != nil {
					b.Fatal(err)
				}
			}
		})
	})
	b.Run("GeminiToResponses_20Turns", func(b *testing.B) {
		raw := protocol.RawRequest{Body: geminiBody}
		b.ReportAllocs()
		b.RunParallel(func(pb *testing.PB) {
			for pb.Next() {
				if _, err := Convert("gemini", "responses", raw, Conversion{Model: "gemini-2.5-pro", Stream: &streamTrue}); err != nil {
					b.Fatal(err)
				}
			}
		})
	})
	b.Run("ChatToGemini_20Turns", func(b *testing.B) {
		raw := protocol.RawRequest{Body: chatBody}
		b.ReportAllocs()
		b.RunParallel(func(pb *testing.PB) {
			for pb.Next() {
				if _, err := Convert("chat", "gemini", raw, Conversion{}); err != nil {
					b.Fatal(err)
				}
			}
		})
	})
}

func BenchmarkStreamFrameParallel(b *testing.B) {
	frames := [][]byte{
		[]byte("data: {\"type\":\"response.created\",\"response\":{\"id\":\"r1\"}}\n\n"),
		[]byte("data: {\"type\":\"response.reasoning_summary_text.delta\",\"delta\":\"Thinking...\"}\n\n"),
		[]byte("data: {\"type\":\"response.output_text.delta\",\"delta\":\"Hello world\"}\n\n"),
		[]byte("data: {\"type\":\"response.completed\",\"response\":{\"usage\":{\"input_tokens\":100,\"output_tokens\":20}}}\n\n"),
	}
	b.Run("ResponsesToChat", func(b *testing.B) {
		b.ReportAllocs()
		b.RunParallel(func(pb *testing.PB) {
			for pb.Next() {
				r := Response{From: "responses", To: "chat", Model: "alias"}
				for _, f := range frames {
					if _, err := r.Frame(f); err != nil {
						b.Fatal(err)
					}
				}
			}
		})
	})
	b.Run("ResponsesToGemini", func(b *testing.B) {
		b.ReportAllocs()
		b.RunParallel(func(pb *testing.PB) {
			for pb.Next() {
				r := Response{From: "responses", To: "gemini", Model: "alias"}
				for _, f := range frames {
					if _, err := r.Frame(f); err != nil {
						b.Fatal(err)
					}
				}
			}
		})
	})
}
