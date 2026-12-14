package server

import (
	"errors"
	"net/http"
	"strings"
	"testing"

	"github.com/DevilGenius/airgate-core/internal/attempt"
	"github.com/DevilGenius/airgate-core/internal/auth"
	"github.com/DevilGenius/airgate-sdk/protocol"
)

func TestNativeAnchorDeliveryGate(t *testing.T) {
	for _, tc := range []struct {
		name          string
		wire          protocol.ID
		stream, fail  bool
		payload, want string
	}{
		{"document", "responses", false, false, `{"id":"one","status":"completed"}`, "one"},
		{"write-error", "responses", false, true, `{"id":"one"}`, ""},
		{"sparse", "responses", true, false, "data: {\"type\":\"response.created\",\"response\":{\"id\":\"first\"}}\r\n\r\ndata: {\"type\":\"response.done\"}\r\n\r\n", "first"},
		{"stream", "responses", true, false, "data: {\"type\":\"response.completed\",\"response\":{\"id\":\"two\"}}\n\n", "two"},
		{"incomplete", "responses", true, false, "data: {\"type\":\"response.incomplete\",\"response\":{\"id\":\"bad\"}}\n\n", ""},
		{"bridged", "chat", false, false, `{"id":"fake","choices":[{"message":{"content":"ok"},"finish_reason":"stop"}]}`, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var delivered strings.Builder
			w := &hostWriter{header: make(http.Header), emit: func(_ http.Header, data []byte) error {
				if tc.fail {
					return errors.New("disconnected")
				}
				delivered.Write(data)
				return nil
			}}
			r := &attempt.NativeResolver{Interface: protocol.Interface{Protocol: "responses"}, Upstream: tc.wire, SelectionID: 1}
			s := &nativeHTTPSink{writer: w, stream: tc.stream, model: "alias", resolver: r}
			for _, part := range []string{tc.payload[:7], tc.payload[7:]} {
				if err := s.Emit(t.Context(), protocol.Output{Native: &protocol.RawChunk{Data: []byte(part)}}); err != nil {
					t.Fatal(err)
				}
			}
			if s.delivered || s.Complete() != nil {
				t.Fatal("bound before success release")
			}
			err := s.ReleaseSuccess()
			if (err != nil) != tc.fail || s.delivered == tc.fail {
				t.Fatal(s.delivered, err)
			}
			if s.delivered && (delivered.Len() == 0 || s.anchor.ID() != tc.want) {
				t.Fatal(s.anchor.ID(), delivered.String())
			}
		})
	}
}

func TestNativeSessionScopeIsTrustedAndIsolated(t *testing.T) {
	h := make(http.Header)
	h.Set("x-airgate-session-scope", "spoof")
	h.Set("x-airgate-expected-anchor", "spoof")
	seen := make(map[string]bool)
	for _, ids := range [][3]int{{1, 2, 3}, {2, 2, 3}, {1, 3, 3}, {1, 2, 4}} {
		out := nativeInputHeaders(h, &auth.APIKeyInfo{UserID: ids[0], KeyID: ids[1], GroupID: ids[2]}, "responses")
		scope := out["x-airgate-session-scope"]
		if scope == "" || scope == "spoof" || seen[scope] || out["x-airgate-expected-anchor"] != "" {
			t.Fatal(out)
		}
		seen[scope] = true
	}
}
