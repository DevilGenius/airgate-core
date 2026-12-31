package scheduler

import (
	"context"
	"fmt"
	"log/slog"
	"strconv"
	"strings"

	appsettings "github.com/DevilGenius/airgate-core/internal/app/settings"
)

// PluginRoutingPolicy is copied once per automatic Host request. A live edit
// cannot extend an in-flight deadline or reset the remaining send budget.
type PluginRoutingPolicy struct {
	Failover       bool
	TimeoutSeconds int
	MaxAttempts    int
}

func defaultPluginRoutingPolicy() PluginRoutingPolicy {
	return PluginRoutingPolicy{Failover: true, TimeoutSeconds: 600, MaxAttempts: 6}
}

func (s *Scheduler) PluginRouting() PluginRoutingPolicy {
	if s != nil {
		if p := s.pluginRouting.Load(); p != nil {
			return *p
		}
	}
	return defaultPluginRoutingPolicy()
}

func (s *Scheduler) LoadPluginRouting(ctx context.Context, settings *appsettings.Service) error {
	if s == nil {
		return nil
	}
	if settings == nil {
		return fmt.Errorf("settings service is unavailable")
	}
	rows, err := settings.List(ctx, "scheduling")
	if err != nil {
		return err
	}
	next := defaultPluginRoutingPolicy()
	for _, row := range rows {
		updated, _, itemErr := pluginRoutingUpdate(next, []appsettings.ItemInput{appsettings.ItemInput(row)})
		if itemErr != nil {
			slog.WarnContext(ctx, "invalid_plugin_routing_setting", "key", row.Key, "error", itemErr)
			continue
		}
		next = updated
	}
	s.pluginRouting.Store(&next)
	return nil
}

func (s *Scheduler) applyPluginRoutingUpdate(items []appsettings.ItemInput) {
	if s == nil {
		return
	}
	for {
		current := s.pluginRouting.Load()
		base := defaultPluginRoutingPolicy()
		if current != nil {
			base = *current
		}
		next, changed, err := pluginRoutingUpdate(base, items)
		if err != nil || !changed {
			return
		}
		if s.pluginRouting.CompareAndSwap(current, &next) {
			return
		}
	}
}

func pluginRoutingUpdate(p PluginRoutingPolicy, items []appsettings.ItemInput) (PluginRoutingPolicy, bool, error) {
	changed := false
	for _, item := range items {
		val := strings.TrimSpace(item.Value)
		var target *int
		var limit int
		switch item.Key {
		case "plugin_route_failover":
			if val != "true" && val != "false" {
				return p, false, fmt.Errorf("%s must be true or false", item.Key)
			}
			p.Failover = val == "true"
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
			n, err := strconv.ParseUint(val, 10, 32)
			if err != nil || n < 1 || n > uint64(limit) {
				return p, false, fmt.Errorf("%s must be an integer in [1,%d]", item.Key, limit)
			}
			*target = int(n)
		}
		changed = true
	}
	return p, changed, nil
}
