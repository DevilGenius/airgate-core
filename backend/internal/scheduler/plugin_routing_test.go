package scheduler

import (
	"context"
	"sync"
	"testing"

	appsettings "github.com/DevilGenius/airgate-core/internal/app/settings"
)

type stubPluginRoutingStore struct {
	rows []appsettings.Setting
}

func (s stubPluginRoutingStore) List(_ context.Context, _ string) ([]appsettings.Setting, error) {
	return s.rows, nil
}

func (s stubPluginRoutingStore) UpsertMany(_ context.Context, _ []appsettings.ItemInput) error {
	return nil
}

func TestPluginRoutingPolicy(t *testing.T) {
	s := NewScheduler(nil, nil)
	original := s.PluginRouting()
	if original != (PluginRoutingPolicy{Failover: true, TimeoutSeconds: 600, MaxAttempts: 6}) {
		t.Fatal(original)
	}
	items := []appsettings.ItemInput{
		{Key: "plugin_route_failover", Value: " false ", Group: "scheduling"},
		{Key: "plugin_route_timeout_seconds", Value: " 17 ", Group: "scheduling"},
		{Key: "plugin_route_max_attempts", Value: " 2 ", Group: "scheduling"},
	}
	if err := s.ValidateSettingsUpdate(items); err != nil {
		t.Fatal(err)
	}
	s.ApplySettingsUpdate(items)
	if got := s.PluginRouting(); got.Failover || got.TimeoutSeconds != 17 || got.MaxAttempts != 2 || original.MaxAttempts != 6 {
		t.Fatal(got)
	}
	for _, item := range []appsettings.ItemInput{
		{Key: "plugin_route_failover", Value: "1", Group: "scheduling"},
		{Key: "plugin_route_timeout_seconds", Value: "+17", Group: "scheduling"},
		{Key: "plugin_route_max_attempts", Value: " +2 ", Group: "scheduling"},
		{Key: "plugin_route_timeout_seconds", Value: "3601", Group: "scheduling"},
		{Key: "plugin_route_max_attempts", Value: "0", Group: "scheduling"},
		{Key: "plugin_route_max_attempts", Value: "33", Group: "scheduling"},
		{Key: "plugin_route_max_attempts", Value: "4", Group: "system"},
	} {
		if err := s.ValidateSettingsUpdate([]appsettings.ItemInput{item}); err == nil {
			t.Fatal(item)
		}
	}

	// Works even when state machine is nil, and preserves sibling keys on partial updates.
	bare := &Scheduler{}
	if err := bare.ValidateSettingsUpdate([]appsettings.ItemInput{{Key: "plugin_route_max_attempts", Value: "99", Group: "scheduling"}}); err == nil {
		t.Fatal("expected validation error with nil state")
	}
	bare.ApplySettingsUpdate([]appsettings.ItemInput{{Key: "plugin_route_max_attempts", Value: "9", Group: "scheduling"}})
	bare.ApplySettingsUpdate([]appsettings.ItemInput{{Key: "plugin_route_failover", Value: "false", Group: "scheduling"}})
	if got := bare.PluginRouting(); got != (PluginRoutingPolicy{Failover: false, TimeoutSeconds: 600, MaxAttempts: 9}) {
		t.Fatal(got)
	}
}

func TestLoadPluginRoutingFallbackAndNilGuard(t *testing.T) {
	s := NewScheduler(nil, nil)
	if err := s.LoadPluginRouting(t.Context(), nil); err == nil {
		t.Fatal("expected error for nil settings service")
	}
	svc := appsettings.NewService(stubPluginRoutingStore{rows: []appsettings.Setting{
		{Key: "plugin_route_failover", Value: "invalid", Group: "scheduling"},
		{Key: "plugin_route_timeout_seconds", Value: " 45 ", Group: "scheduling"},
		{Key: "plugin_route_max_attempts", Value: "999", Group: "scheduling"},
	}})
	if err := s.LoadPluginRouting(t.Context(), svc); err != nil {
		t.Fatal(err)
	}
	if got := s.PluginRouting(); got != (PluginRoutingPolicy{Failover: true, TimeoutSeconds: 45, MaxAttempts: 6}) {
		t.Fatal(got)
	}
}

func TestPluginRoutingConcurrentPartialUpdates(t *testing.T) {
	want := PluginRoutingPolicy{Failover: false, TimeoutSeconds: 123, MaxAttempts: 19}
	updates := [][]appsettings.ItemInput{
		{{Key: "plugin_route_failover", Value: "false", Group: "scheduling"}},
		{{Key: "plugin_route_timeout_seconds", Value: "123", Group: "scheduling"}},
		{{Key: "plugin_route_max_attempts", Value: "19", Group: "scheduling"}},
	}
	for range 100 {
		s := &Scheduler{}
		start := make(chan struct{})
		var wg sync.WaitGroup
		for _, items := range updates {
			wg.Add(1)
			go func(items []appsettings.ItemInput) {
				defer wg.Done()
				<-start
				s.ApplySettingsUpdate(items)
			}(items)
		}
		close(start)
		wg.Wait()
		if got := s.PluginRouting(); got != want {
			t.Fatalf("concurrent partial update lost write: got %+v, want %+v", got, want)
		}
	}
}
