package server

import (
	"encoding/json/jsontext"
	"encoding/json/v2"
	"testing"

	"github.com/DevilGenius/airgate-core/internal/bridge"
	"github.com/DevilGenius/airgate-sdk/protocol"
)

func TestResponsesEffortKeepsNativeOptions(t *testing.T) {
	data := []byte(`{"model":"coding","reasoning":{"effort":"low","summary":"auto"},"tools":[]}`)
	var fields map[string]jsontext.Value
	if err := json.Unmarshal(data, &fields); err != nil {
		t.Fatal(err)
	}
	value, err := nativeEffort(fields, "responses")
	if err != nil || value != "low" {
		t.Fatal(value, err)
	}
	raw := protocol.RawRequest{Body: data}
	updated, err := bridge.Convert("responses", "responses", raw, bridge.Conversion{Effort: "high"})
	var result struct {
		Reasoning struct {
			Effort  string `json:"effort"`
			Summary string `json:"summary"`
		} `json:"reasoning"`
		Tools []any `json:"tools"`
	}
	if err != nil || json.Unmarshal(updated.Body, &result) != nil || result.Reasoning.Effort != "high" || result.Reasoning.Summary != "auto" || result.Tools == nil {
		t.Fatal(string(updated.Body), err)
	}
	if _, err = bridge.Convert("special", "special", raw, bridge.Conversion{Effort: "high"}); err == nil {
		t.Fatal("unsupported effort override accepted")
	}
	if _, err = nativeEffort(map[string]jsontext.Value{"reasoning": jsontext.Value(`{"effort":"unknown"}`)}, "responses"); err == nil {
		t.Fatal("unknown effort accepted")
	}
}
