package server

import (
	"context"
	"log/slog"

	appmonitor "github.com/DevilGenius/airgate-core/internal/app/monitor"
	"github.com/DevilGenius/airgate-core/internal/plugin"
	"github.com/DevilGenius/airgate-core/internal/runtimefeatures"
)

type runtimeFeatureApplier struct {
	monitor *appmonitor.Service
	plugins *plugin.Manager
}

func newRuntimeFeatureApplier(
	monitor *appmonitor.Service,
	plugins *plugin.Manager,
) *runtimeFeatureApplier {
	return &runtimeFeatureApplier{
		monitor: monitor,
		plugins: plugins,
	}
}

func (a *runtimeFeatureApplier) ApplyRuntimeFeatures(ctx context.Context, state runtimefeatures.State) error {
	if a == nil {
		return nil
	}
	if a.plugins != nil {
		current := a.plugins.RuntimeHashState()
		next := plugin.RuntimeHashState{
			TextEnabled:  state.TextHashEnabled,
			ImageEnabled: state.ImageHashEnabled,
		}
		if current != next {
			if err := a.plugins.SetRuntimeHashState(ctx, next); err != nil {
				return err
			}
		}
	}

	if a.monitor == nil || a.monitor.RequestTraceEnabled() == state.RequestTraceEnabled {
		return nil
	}
	a.monitor.SetRequestTraceEnabled(state.RequestTraceEnabled)
	if state.RequestTraceEnabled {
		slog.Warn("monitor_request_trace_enabled", "retention", "permanent", "raw_request_bodies", true, "source", "system_settings")
		return nil
	}
	slog.Info("monitor_request_trace_disabled", "source", "system_settings")
	return nil
}
