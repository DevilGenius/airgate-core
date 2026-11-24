package server

import (
	"encoding/json"
	"testing"
)

func TestResponsesEffortKeepsNativeOptions(t *testing.T) {
	data := []byte(`{"model":"coding","reasoning":{"effort":"low","summary":"auto"},"tools":[]}`)
	value, err := nativeEffort(data, "responses")
	if err != nil || value != "low" {
		t.Fatal(value, err)
	}
	updated, err := applyNativeEffort(data, "responses", "high")
	var result struct {
		Reasoning struct{ Effort, Summary string }
		Tools     []any
	}
	if err != nil || json.Unmarshal(updated, &result) != nil || result.Reasoning.Effort != "high" || result.Reasoning.Summary != "auto" || result.Tools == nil {
		t.Fatal(string(updated), err)
	}
	if _, err = applyNativeEffort(data, "messages", "high"); err == nil {
		t.Fatal("unsupported effort override accepted")
	}
	if _, err = nativeEffort([]byte(`{"reasoning":{"effort":"unknown"}}`), "responses"); err == nil {
		t.Fatal("unknown effort accepted")
	}
}
