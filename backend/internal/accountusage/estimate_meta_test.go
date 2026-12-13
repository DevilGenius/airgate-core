package accountusage

import (
	"encoding/json/jsontext"
	"encoding/json/v2"
	"testing"
	"time"
)

func TestStoredEstimateMetaRoundTrip(t *testing.T) {
	const stored = `{"version":1,"has_5h":false,"5h":{},"7d":{"pending_decrease_percent":0,"observed_at":"2026-10-30T01:02:03.123456Z"}}`
	var meta, restored EstimateMeta
	if err := json.Unmarshal([]byte(stored), &meta); err != nil {
		t.Fatal(err)
	}
	encoded, err := json.Marshal(meta)
	if err != nil {
		t.Fatal(err)
	}
	var fields map[string]jsontext.Value
	if err := json.Unmarshal(encoded, &fields); err != nil || string(fields["5h"]) != "{}" || string(fields["has_5h"]) != "false" {
		t.Fatalf("missing window or explicit false: %s (%v)", encoded, err)
	}
	if err := json.Unmarshal(encoded, &restored); err != nil || !Equal(meta, restored) || restored.SevenDay.PendingDecreasePercent == nil || restored.SevenDay.ObservedAt == nil {
		t.Fatalf("estimate metadata changed: %s (%v)", encoded, err)
	}
}

func TestEstimateMetaTracksActualWindowPresence(t *testing.T) {
	now := time.Now()
	meta := EstimateMeta{FiveHour: WindowEstimate{ObservedAt: &now}}
	if !meta.HasFiveHourWindow() {
		t.Fatal("legacy 5h observation must remain supported")
	}
	if !meta.ObserveWindows(false, now) || meta.HasFiveHourWindow() {
		t.Fatal("latest 7d-only snapshot must override old 5h metadata")
	}
	if meta.ObserveWindows(true, now.Add(-time.Minute)) || meta.HasFiveHourWindow() {
		t.Fatal("older snapshot must not restore 5h")
	}
	cloned := Clone(meta)
	if !Equal(meta, cloned) {
		t.Fatal("clone must preserve presence")
	}
	*cloned.HasFiveHour = true
	*cloned.WindowsObservedAt = now.Add(time.Minute)
	if Equal(meta, cloned) || meta.HasFiveHourWindow() || !meta.WindowsObservedAt.Equal(now) {
		t.Fatal("clone must not share presence pointers")
	}
	if !meta.ObserveWindows(true, now.Add(time.Minute)) || !meta.HasFiveHourWindow() {
		t.Fatal("new 5h snapshot must restore support")
	}
}
