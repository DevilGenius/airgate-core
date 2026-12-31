package scheduler

import (
	"testing"

	appsettings "github.com/DevilGenius/airgate-core/internal/app/settings"
)

func TestPluginRoutingPolicy(t *testing.T) {
	s := NewScheduler(nil, nil)
	original := s.PluginRouting()
	if original != (PluginRoutingPolicy{Failover: true, TimeoutSeconds: 600, MaxAttempts: 6}) {
		t.Fatal(original)
	}
	items := []appsettings.ItemInput{{Key: "plugin_route_failover", Value: "false", Group: "scheduling"}, {Key: "plugin_route_timeout_seconds", Value: "17", Group: "scheduling"}, {Key: "plugin_route_max_attempts", Value: "2", Group: "scheduling"}}
	if err := s.ValidateSettingsUpdate(items); err != nil {
		t.Fatal(err)
	}
	s.ApplySettingsUpdate(items)
	if got := s.PluginRouting(); got.Failover || got.TimeoutSeconds != 17 || got.MaxAttempts != 2 || original.MaxAttempts != 6 {
		t.Fatal(got)
	}
	for _, item := range []appsettings.ItemInput{{Key: "plugin_route_failover", Value: "1", Group: "scheduling"}, {Key: "plugin_route_timeout_seconds", Value: "3601", Group: "scheduling"}, {Key: "plugin_route_max_attempts", Value: "0", Group: "scheduling"}, {Key: "plugin_route_max_attempts", Value: "33", Group: "scheduling"}, {Key: "plugin_route_max_attempts", Value: "4", Group: "system"}} {
		if err := s.ValidateSettingsUpdate([]appsettings.ItemInput{item}); err == nil {
			t.Fatal(item)
		}
	}
}
