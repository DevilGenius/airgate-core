package bridge

import (
	"bytes"
	"testing"
)

func BenchmarkRewriteSSE(b *testing.B) {
	for _, tc := range []struct{ name, frame string }{
		{"Delta", "event: response.output_text.delta\ndata: {\"type\":\"response.output_text.delta\",\"item_id\":\"msg_01\",\"sequence_number\":17,\"delta\":\"Hello\"}\n\n"},
		{"Model", "data: {\"type\":\"response.created\",\"response\":{\"id\":\"r_01\",\"model\":\"private\"}}\n\n"},
	} {
		b.Run(tc.name, func(b *testing.B) {
			frame := []byte(tc.frame)
			b.ReportAllocs()
			for b.Loop() {
				if _, _, err := RewriteSSE(frame, "public"); err != nil {
					b.Fatal(err)
				}
			}
		})
	}
}

func TestRewriteSSEWireAndTerminal(t *testing.T) {
	for _, tc := range []struct {
		frame    string
		terminal bool
	}{
		{"id: 9\r\ndata: { \"type\": \"response.output_text.delta\", \"delta\": \"response.completed\" }\r\n\r\n", false},
		{"event: reply\ndata: {\"type\":\ndata: \"response.done\"}\n\n", true},
		{`data: {"choices":[{"finish_reas\u006fn":"stop"}]}` + "\n\n", true},
	} {
		got, terminal, err := RewriteSSE([]byte(tc.frame), "public")
		if err != nil || terminal != tc.terminal || string(got) != tc.frame {
			t.Fatalf("got %q terminal=%v err=%v", got, terminal, err)
		}
	}
	for _, raw := range []string{`null`, `[]`, `{"type":"a","type":"b"}`, `{"delta":1} {}`} {
		if _, _, err := RewriteSSE([]byte("data: "+raw+"\n\n"), "public"); err == nil {
			t.Fatalf("accepted %s", raw)
		}
	}
	frame := []byte(`data: {"resp\u006fnse":{"message":{"m\u006fdel":"private"}}}` + "\n\n")
	got, _, err := RewriteSSE(frame, "public")
	if err != nil || bytes.Contains(got, []byte("private")) || !bytes.Contains(got, []byte(`"model":"public"`)) {
		t.Fatalf("escaped model field was not rewritten: %s (%v)", got, err)
	}
}
