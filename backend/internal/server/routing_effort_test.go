package server

import (
	"encoding/json"
	"testing"

	"github.com/DevilGenius/airgate-core/internal/generation"
	"github.com/DevilGenius/airgate-sdk/protocol"
)

func TestResponsesEffortKeepsNativeOptions(t *testing.T) {
	data := []byte(`{"model":"coding","reasoning":{"effort":"low","summary":"auto"},"tools":[]}`)
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(data, &fields); err != nil {
		t.Fatal(err)
	}
	value, err := nativeEffort(fields, "responses")
	if err != nil || value != "low" {
		t.Fatal(value, err)
	}
	raw := protocol.RawRequest{Body: data}
	updated, err := generation.Convert("responses", "responses", raw, generation.Conversion{Effort: "high"})
	var result struct {
		Reasoning struct{ Effort, Summary string }
		Tools     []any
	}
	if err != nil || json.Unmarshal(updated.Body, &result) != nil || result.Reasoning.Effort != "high" || result.Reasoning.Summary != "auto" || result.Tools == nil {
		t.Fatal(string(updated.Body), err)
	}
	if _, err = generation.Convert("special", "special", raw, generation.Conversion{Effort: "high"}); err == nil {
		t.Fatal("unsupported effort override accepted")
	}
	if _, err = nativeEffort(map[string]json.RawMessage{"reasoning": json.RawMessage(`{"effort":"unknown"}`)}, "responses"); err == nil {
		t.Fatal("unknown effort accepted")
	}
}
