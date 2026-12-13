package monitor

import (
	"net/http"
	"reflect"
	"testing"
)

func TestEncryptedFingerprintFastPath(t *testing.T) {
	for _, body := range []string{`{"encrypted_content":"opaque"}`, `{"encrypted\u005fcontent":"opaque"}`, `{"items":[{"\u0065ncrypted_content":"opaque"}]}`} {
		if got := encryptedContentFingerprints([]byte(body)); len(got) != 1 || got[0].Size != 6 {
			t.Fatalf("fingerprint missed: %+v", got)
		}
	}
}

func TestIngressAndOutboundTraceFingerprintsMatch(t *testing.T) {
	ingress := http.Header{"X-Session-Id": {"same-session", "second-value"}, "Conversation-Id": {"same-conversation"}, "X-Codex-Turn-State": {"same-turn"}}
	outbound := http.Header{"session_id": {"same-session", "second-value"}, "conversation_id": {"same-conversation"}, "x-codex-turn-state": {"same-turn"}}
	before := safeStoredTraceHeaders(ingress)
	after := safeStoredTraceHeaders(outbound)
	if !reflect.DeepEqual(before, after) {
		t.Fatalf("ingress=%v outbound=%v", before, after)
	}
	for _, key := range []string{"x-airgate-trace-session-id-xxh3-128", "x-airgate-trace-conversation-id-xxh3-128", "x-airgate-trace-x-codex-turn-state-xxh3-128"} {
		if len(before[key]) != 1 || len(before[key][0]) != 32 {
			t.Fatalf("invalid canonical fingerprint %s: %v", key, before)
		}
	}
}
