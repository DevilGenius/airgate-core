package server

import (
	"bytes"
	"net/http/httptest"
	"testing"

	"github.com/gin-gonic/gin"

	"github.com/DevilGenius/airgate-sdk/protocol"
)

func BenchmarkNativeFragmentedDocument(b *testing.B) {
	fragment := bytes.Repeat([]byte("x"), 4096)
	start := []byte(`{"model":"upstream","text":"`)
	end := []byte(`"}`)
	c, _ := gin.CreateTestContext(httptest.NewRecorder())
	b.ReportAllocs()
	for b.Loop() {
		s := nativeHTTPSink{writer: c.Writer, model: "public"}
		emit := func(data []byte) {
			if err := s.Emit(b.Context(), protocol.Output{Native: &protocol.RawChunk{Data: data}}); err != nil {
				b.Fatal(err)
			}
		}
		emit(start)
		for range 64 {
			emit(fragment)
		}
		emit(end)
		if err := s.Complete(); err != nil {
			b.Fatal(err)
		}
	}
}

func TestNativeDocumentAndFrameBudgets(t *testing.T) {
	if testing.Short() {
		t.Skip("large response fragments")
	}
	chunk := bytes.Repeat([]byte("A"), 1<<20)
	for _, stream := range []bool{false, true} {
		prefix, suffix, count := `{"model":"private","data":[{"b64_json":"`, `"}]}`, 33
		if stream {
			prefix, suffix, count = `data: {"type":"image_edit.completed","b64_json":"`, "\"}\n\ndata: [DONE]\n\n", 5
		}
		w := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(w)
		s := nativeHTTPSink{writer: c.Writer, stream: stream, model: "public"}
		emit := func(data []byte) error {
			return s.Emit(t.Context(), protocol.Output{Native: &protocol.RawChunk{Data: data}})
		}
		err := emit([]byte(prefix))
		for i := 0; i < count && err == nil; i++ {
			err = emit(chunk)
		}
		if err == nil {
			err = emit([]byte(suffix))
		}
		if err != nil || s.Complete() != nil || c.Writer.Written() || !s.Committed() {
			t.Fatal(stream, err, s.Complete())
		}
		if err := s.ReleaseSuccess(); err != nil || w.Body.Len() < count*len(chunk) || bytes.Contains(w.Body.Bytes(), []byte("private")) {
			t.Fatal(stream, err, w.Body.Len())
		}
	}
}

func TestNativeFragmentOverBudgetStopsBeforeCommit(t *testing.T) {
	pending := make([]byte, protocol.MaxPayloadBytes, protocol.MaxPayloadBytes+1)
	for _, stream := range []bool{false, true} {
		c, _ := gin.CreateTestContext(httptest.NewRecorder())
		s := nativeHTTPSink{writer: c.Writer, stream: stream, pending: pending}
		err := s.Emit(t.Context(), protocol.Output{Native: &protocol.RawChunk{Data: []byte("x")}})
		if err == nil || s.Committed() {
			t.Fatalf("stream=%v: oversized fragment escaped budget", stream)
		}
	}
}

func TestNativeFrameBufferOwnership(t *testing.T) {
	w := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(w)
	s := nativeHTTPSink{writer: c.Writer, stream: true, model: "public"}
	for _, raw := range []string{
		"data: {\"delta\":\"a\"}\n\ndata: {\"delta\":\"b\"}\r\n\r",
		"\ndata: [DONE]\n\n",
	} {
		chunk := []byte(raw)
		if err := s.Emit(t.Context(), protocol.Output{Native: &protocol.RawChunk{Data: chunk}}); err != nil {
			t.Fatal(err)
		}
		clear(chunk) // The transport may reuse its bytes immediately after Emit.
	}
	if err := s.Complete(); err != nil || bytes.Contains(w.Body.Bytes(), []byte("[DONE]")) {
		t.Fatalf("premature terminal: %q %v", w.Body.String(), err)
	}
	if err := s.ReleaseSuccess(); err != nil || w.Body.String() != "data: {\"delta\":\"a\"}\n\ndata: {\"delta\":\"b\"}\r\n\r\ndata: [DONE]\n\n" {
		t.Fatalf("frame corruption: %q %v", w.Body.String(), err)
	}
}

func TestNativeFragmentBoundaries(t *testing.T) {
	for _, stream := range []bool{false, true} {
		w := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(w)
		s := nativeHTTPSink{writer: c.Writer, stream: stream, model: "public"}
		wire := `{"message":{"model":"private"},"text":"}[]\""}`
		if stream {
			wire = "data: " + wire + "\r\n\r\ndata: {\"delta\":\"ok\"}\n\ndata: [DONE]\r\n\r\n"
		}
		for i := range wire {
			if err := s.Emit(t.Context(), protocol.Output{Native: &protocol.RawChunk{Data: []byte{wire[i]}}}); err != nil {
				t.Fatalf("stream=%v offset=%d: %v", stream, i, err)
			}
		}
		if err := s.Complete(); err != nil || bytes.Contains(w.Body.Bytes(), []byte("[DONE]")) {
			t.Fatalf("stream=%v: %s %v", stream, w.Body.String(), err)
		}
		if err := s.ReleaseSuccess(); err != nil || !bytes.Contains(w.Body.Bytes(), []byte(`"model":"public"`)) || bytes.Contains(w.Body.Bytes(), []byte("private")) {
			t.Fatalf("stream=%v: %s %v", stream, w.Body.String(), err)
		}
	}
}
