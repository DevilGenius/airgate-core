package scheduler

import (
	"context"
	"fmt"
	"strconv"

	appsettings "github.com/DevilGenius/airgate-core/internal/app/settings"
)

// PluginRoutingPolicy is copied once per automatic Host request. A live edit
// cannot extend an in-flight deadline or reset the remaining send budget.
type PluginRoutingPolicy struct {
	Failover       bool
	TimeoutSeconds int
	MaxAttempts    int
}

func (s *Scheduler) PluginRouting() PluginRoutingPolicy {
	if s != nil {
		if p := s.pluginRouting.Load(); p != nil {
			return *p
		}
	}
	return PluginRoutingPolicy{Failover: true, TimeoutSeconds: 600, MaxAttempts: 6}
}

func (s *Scheduler) LoadPluginRouting(ctx context.Context, settings *appsettings.Service) error {
	rows, err := settings.List(ctx, "scheduling")
	if err != nil {
		return err
	}
	items := make([]appsettings.ItemInput, 0, len(rows))
	for _, row := range rows {
		items = append(items, appsettings.ItemInput(row))
	}
	next, _, err := pluginRoutingUpdate(s.PluginRouting(), items)
	if err != nil {
		return err
	}
	s.pluginRouting.Store(&next)
	return nil
}

func pluginRoutingUpdate(p PluginRoutingPolicy, items []appsettings.ItemInput) (PluginRoutingPolicy, bool, error) {
	changed := false
	for _, item := range items {
		var target *int
		var limit int
		switch item.Key {
		case "plugin_route_failover":
			if item.Value != "true" && item.Value != "false" {
				return p, false, fmt.Errorf("%s must be true or false", item.Key)
			}
			p.Failover = item.Value == "true"
		case "plugin_route_timeout_seconds":
			target, limit = &p.TimeoutSeconds, 3600
		case "plugin_route_max_attempts":
			target, limit = &p.MaxAttempts, 32
		default:
			continue
		}
		if item.Group != "scheduling" {
			return p, false, fmt.Errorf("%s must belong to scheduling", item.Key)
		}
		if target != nil {
			n, err := strconv.Atoi(item.Value)
			if err != nil || n < 1 || n > limit {
				return p, false, fmt.Errorf("%s must be an integer in [1,%d]", item.Key, limit)
			}
			*target = n
		}
		changed = true
	}
	return p, changed, nil
}
