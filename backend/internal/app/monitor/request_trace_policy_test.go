package monitor

import (
	"bytes"
	"encoding/json/v2"
	"net/http"
	"testing"

	"github.com/DevilGenius/airgate-core/internal/requestmonitoring"
)

func TestNativeTraceIsBoundedRedactedAndVersioned(t *testing.T) {
	input := requestmonitoring.TraceInput{RequestID: "root", Path: "/v1/responses", Protocol: "responses", RequestHeaders: http.Header{"Content-Type": {"application/json"}, "Authorization": {"Bearer fixture_header_secret"}}, RequestBody: []byte(`{"input":"ordinary", "api_key":"fixture_payload_secret"}`), Attempts: []requestmonitoring.AttemptRef{{ID: "one", Kind: "initial"}, {ID: "two", Kind: "retry"}}, Final: requestmonitoring.TraceFinalError{HTTPStatus: 502, Message: "password=fixture_summary_secret"}}
	stored, err := encodeRequestTrace(input)
	if err != nil {
		t.Fatal(err)
	}
	trace, err := decodeStoredRequestTrace(stored)
	if err != nil {
		t.Fatal(err)
	}
	if bytes.Contains(trace.Payload, []byte("fixture_")) {
		t.Fatal("raw secret persisted")
	}
	var payload requestTracePayload
	if err = json.Unmarshal(trace.Payload, &payload); err != nil || payload.Request.RequestID != "root" || len(payload.Attempts) != 2 || payload.Attempts[1].ID != "two" || payload.Final.HTTPStatus != 502 {
		t.Fatalf("trace=%+v err=%v", payload, err)
	}
	stored.SchemaVersion--
	if _, err = decodeStoredRequestTrace(stored); err == nil {
		t.Fatal("accepted retired trace schema")
	}
}
