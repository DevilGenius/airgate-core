package plugin

import (
	"context"
	"encoding/json/v2"
	"fmt"
	"sort"

	"github.com/DevilGenius/airgate-core/internal/routingbundle"
	"github.com/DevilGenius/airgate-sdk/execution"
)

var _ execution.Executor = (*PluginInstance)(nil)

// ExecutionChanges is a coalescing wakeup for the routing reconciler. Never
// run discovery under the manager lock.
func (m *Manager) ExecutionChanges() <-chan struct{} { return m.executionChanges }

func (m *Manager) notifyExecutionChange() {
	select {
	case m.executionChanges <- struct{}{}:
	default:
	}
}

// ExecutionPlatforms lists loaded gateway platforms that can serve execution
// contracts. Catalogs without active targets still need metering schemes
// to validate their registered model prices.
func (m *Manager) ExecutionPlatforms() []string {
	m.mu.RLock()
	defer m.mu.RUnlock()
	seen := make(map[string]struct{}, len(m.instances))
	platforms := make([]string, 0, len(m.instances))
	for _, inst := range m.instances {
		if inst.Platform == "" || inst.Gateway == nil {
			continue
		}
		if _, ok := seen[inst.Platform]; ok {
			continue
		}
		seen[inst.Platform] = struct{}{}
		platforms = append(platforms, inst.Platform)
	}
	sort.Strings(platforms)
	return platforms
}

// DiscoverExecution captures both the validator and the exact process handles
// it describes. Callers must retain them together; platform lookup at each
// attempt would bypass capability checks after a plugin reload.
func (m *Manager) DiscoverExecution(ctx context.Context, catalog routingbundle.Catalog) (*routingbundle.Discovery, map[string]execution.Executor, error) {
	return m.discoverExecution(ctx, catalog, nil)
}

func (m *Manager) discoverExecution(ctx context.Context, catalog routingbundle.Catalog, candidate *PluginInstance) (*routingbundle.Discovery, map[string]execution.Executor, error) {
	platforms := catalog.ExecutionPlatforms()
	// Capture the active executors first. A price-only model may reference a
	// meter supplied by another loaded plugin with no target in this bundle.
	candidates, err := m.executionCandidates(platforms, candidate)
	if err != nil {
		return nil, nil, err
	}
	descriptions, executors, err := discoverExecutionDescriptions(ctx, candidates)
	if err != nil {
		return nil, nil, err
	}
	discovery, err := routingbundle.NewDiscovery(descriptions)
	if err != nil || discovery.CoversPrices(catalog) {
		return discovery, executors, err
	}
	var additional []string
	for _, platform := range m.ExecutionPlatforms() {
		if candidates[platform] == nil {
			additional = append(additional, platform)
		}
	}
	sources, err := m.executionCandidates(additional, candidate)
	if err != nil {
		return nil, nil, err
	}
	meters, _, err := discoverExecutionDescriptions(ctx, sources)
	if err != nil {
		return nil, nil, err
	}
	discovery, err = discovery.WithPriceMeters(meters)
	return discovery, executors, err
}

func (m *Manager) executionCandidates(platforms []string, candidate *PluginInstance) (map[string]execution.Executor, error) {
	instances := make(map[string]execution.Executor, len(platforms))
	m.mu.RLock()
	defer m.mu.RUnlock()
	for _, platform := range platforms {
		var found *PluginInstance
		for _, inst := range m.instances {
			if inst.Platform == platform && inst.Gateway != nil {
				if found != nil {
					return nil, fmt.Errorf("multiple executors for platform %s", platform)
				}
				found = inst
			}
		}
		if found == nil {
			// Keep the route in the catalog until its gateway is loaded.
			continue
		}
		if candidate != nil && candidate.Name == found.Name {
			found = candidate
		}
		instances[platform] = found
	}
	return instances, nil
}

func discoverExecutionDescriptions(ctx context.Context, candidates map[string]execution.Executor) (map[string]execution.Description, map[string]execution.Executor, error) {
	descriptions := make(map[string]execution.Description, len(candidates))
	executors := make(map[string]execution.Executor, len(candidates))
	for platform, executor := range candidates {
		d, err := executor.Describe(ctx)
		if err != nil {
			return nil, nil, fmt.Errorf("platform %s handshake: %w", platform, err)
		}
		if err := d.Validate(); err != nil {
			return nil, nil, fmt.Errorf("platform %s handshake: %w", platform, err)
		}
		descriptions[platform], executors[platform] = d, executor
	}
	return descriptions, executors, nil
}

// Describe caches the handshake per process generation, never per platform.
// Reload creates another instance; it cannot silently mutate a compiled
// configuration's capability source. Failed discovery is not cached.
func (inst *PluginInstance) Describe(ctx context.Context) (execution.Description, error) {
	if !inst.acquireRequest() {
		return execution.Description{}, errPluginInstanceDraining
	}
	defer inst.releaseRequest()
	if inst.Gateway == nil {
		return execution.Description{}, execution.ErrNotImplemented
	}
	inst.executionMu.Lock()
	defer inst.executionMu.Unlock()
	if inst.executionSpec == nil {
		d, err := inst.Gateway.Describe(ctx)
		if err != nil {
			return execution.Description{}, err
		}
		if err := d.Validate(); err != nil {
			return execution.Description{}, err
		}
		inst.executionSpec = &d
	}
	// Discovery is a control-plane operation. Copy nested attribute maps so a
	// compiler cannot mutate the shared description used by another bundle.
	b, err := json.Marshal(inst.executionSpec)
	if err != nil {
		return execution.Description{}, err
	}
	var result execution.Description
	err = json.Unmarshal(b, &result)
	return result, err
}

func (inst *PluginInstance) ExecutionAvailable() bool {
	inst.lifecycleMu.Lock()
	defer inst.lifecycleMu.Unlock()
	return !inst.draining && inst.Gateway != nil && (inst.Client == nil || !inst.Client.Exited())
}

// A request can spend time in admission or between attempts. Hold its process
// through that entire interval, even if a reload starts draining it.
type pinnedExecutor struct{ *PluginInstance }

func (inst *PluginInstance) PinExecution() (execution.Executor, func(), bool) {
	if !inst.acquireRequest() {
		return nil, nil, false
	}
	return pinnedExecutor{inst}, inst.releaseRequest, true
}

func (inst *PluginInstance) Execute(ctx context.Context, req execution.Request, sink execution.Sink) (execution.Result, error) {
	// Never acquire a replacement process for an already authorized attempt.
	// The resolver selected this generation and its verified capabilities.
	if !inst.acquireRequest() {
		return execution.Result{Status: execution.Failed, Evidence: execution.NotSent, Failure: &execution.Failure{
			Class: execution.Transient, Message: errPluginInstanceDraining.Error(),
		}}, nil
	}
	defer inst.releaseRequest()
	return pinnedExecutor{inst}.Execute(ctx, req, sink)
}

func (inst pinnedExecutor) Execute(ctx context.Context, req execution.Request, sink execution.Sink) (execution.Result, error) {
	if inst.Gateway == nil || inst.Gateway.ExecutionClient == nil || req.Account.Platform != inst.Platform {
		return execution.Result{Status: execution.Failed, Evidence: execution.NotSent, Failure: &execution.Failure{
			Class: execution.InvalidRequest, Message: "executor platform mismatch or unavailable",
		}}, nil
	}
	return inst.Gateway.Execute(ctx, req, sink)
}
