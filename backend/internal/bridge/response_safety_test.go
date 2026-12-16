package bridge

import (
	"encoding/json/jsontext"
	"encoding/json/v2"
	"errors"
	"strings"
	"testing"

	"github.com/DevilGenius/airgate-sdk/protocol"
)

func TestResponseRejectsMixedModes(t *testing.T) {
	doc := []byte(`{"choices":[{"message":{"tool_calls":[{"id":"a","function":{"name":"f","arguments":"{}"}}]}}]}`)
	frame := []byte("data: " + `{"choices":[{"delta":{"tool_calls":[{"index":0,"id":"a","function":{"name":"f","arguments":"{}"}}]}}]}` + "\n\n")
	r := &Response{From: "chat", To: "messages"}
	if _, err := r.JSON(doc[:len(doc)-2]); err == nil {
		t.Fatal("accepted partial document")
	}
	if _, err := r.JSON(doc); err != nil {
		t.Fatal(err)
	}
	if _, err := r.Frame(frame); !errors.Is(err, protocol.ErrUnsupportedSemantics) {
		t.Fatalf("frame after JSON: %v", err)
	}
	if _, err := r.JSON(doc); !errors.Is(err, protocol.ErrUnsupportedSemantics) {
		t.Fatalf("duplicate JSON: %v", err)
	}
	r = &Response{From: "chat", To: "messages"}
	if _, err := r.Frame(frame); err != nil {
		t.Fatal(err)
	}
	if _, err := r.JSON(doc); !errors.Is(err, protocol.ErrUnsupportedSemantics) {
		t.Fatalf("JSON after frame: %v", err)
	}
	if _, err := r.Frame([]byte("data: " + `{"choices":[{"finish_reason":"tool_calls"}]}` + "\n\n")); err != nil {
		t.Fatal(err)
	}
	if _, err := r.Frame([]byte("data: [DONE]\n\n")); err != nil || !r.Finished() {
		t.Fatalf("stream did not recover: %v", err)
	}
}

// Malformed inputs may be rejected at any step, but must never panic.
func FuzzIRConversion(f *testing.F) {
	requests, documents := generationFixtures()
	streams := streamFixtures()
	for i, id := range standardIDs {
		f.Add(uint8(i), requests[id])
		f.Add(uint8(i), documents[id])
		f.Add(uint8(i), strings.Join(streams[id], "\n"))
	}
	f.Add(uint8(0), `{"choices":[{"delta":{"tool_calls":[{"index":-1}]}}]}`)
	f.Fuzz(func(t *testing.T, source uint8, data string) {
		if len(data) > 64<<10 {
			return
		}
		from := standardIDs[int(source)%len(standardIDs)]
		body := []byte(data)
		var fields map[string]jsontext.Value
		if json.Unmarshal(body, &fields) == nil && fields != nil {
			if normalized, err := Normalize(from, body, fields); err == nil {
				_, _, _, _ = Inspect(fields)
				for _, to := range standardIDs {
					_, _ = Convert(from, to, protocol.RawRequest{Body: normalized}, Conversion{Model: "alias", MaxOutput: 512})
				}
			}
		}
		for _, to := range standardIDs {
			if from == to {
				continue
			}
			doc := Response{From: from, To: to, Model: "alias"}
			_, _ = doc.JSON(body)
			stream := Response{From: from, To: to, Model: "alias"}
			for line := range strings.SplitSeq(data, "\n") {
				if _, err := stream.Frame([]byte("data: " + line + "\n\n")); err != nil {
					break
				}
			}
			_ = stream.Complete()
		}
	})
}
