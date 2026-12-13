package adminevents

import (
	"context"
	"encoding/json/v2"
	"strings"
	"testing"
)

func TestAccountPatchCoalescesIndependentFieldsAndExplicitClear(t *testing.T) {
	hub := NewHub(8)
	ch, cancel := hub.Subscribe(context.Background())
	defer cancel()
	publisher := NewAccountChangePublisher(hub)
	capacity, degraded := 50, true
	publisher.PublishAccountChanged(7, AccountPatch{MaxConcurrency: &capacity, Cognition: &CognitionResult{Degraded: &degraded}})
	capacity = 99 // queued patches own their values
	publisher.PublishAccountStateChanged(7, "disabled", nil, "manual")
	publisher.PublishAccountChanged(7, AccountPatch{Cognition: &CognitionResult{}})
	publisher.flush()
	event := nextEvent(t, ch)
	if event.Type != "account.changed" || event.MaxConcurrency == nil || *event.MaxConcurrency != 50 || event.AccountState != "disabled" {
		t.Fatalf("merged event = %+v", event)
	}
	data, err := json.Marshal(event)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(data), `"cognition":{"degraded":null}`) {
		t.Fatalf("missing clear: %s", data)
	}
	select {
	case extra := <-ch:
		t.Fatalf("unexpected event: %+v", extra)
	default:
	}
}
