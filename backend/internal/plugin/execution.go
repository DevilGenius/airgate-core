package plugin

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"

	"github.com/DevilGenius/airgate-core/internal/accountscope"
	"github.com/DevilGenius/airgate-core/internal/routingbundle"
	"github.com/DevilGenius/airgate-sdk/execution"
)

var _ execution.Executor = (*PluginInstance)(nil)

// DiscoverExecution captures both the validator and the exact process handles
// it describes. Callers must retain them together; platform lookup at each
// attempt would bypass capability checks after a plugin reload.
func (m *Manager) DiscoverExecution(ctx context.Context, platforms []string) (*routingbundle.Discovery, map[string]execution.Executor, error) {
	if m.db == nil {
		return nil, nil, errors.New("account repository unavailable")
	}
	instances := make(map[string]*PluginInstance, len(platforms))
	m.mu.RLock()
	for _, platform := range platforms {
		if _, seen := instances[platform]; seen {
			continue
		}
		var found *PluginInstance
		for _, inst := range m.instances {
			if inst.Platform == platform && inst.Gateway != nil {
				if found != nil {
					m.mu.RUnlock()
					return nil, nil, fmt.Errorf("multiple executors for platform %s", platform)
				}
				found = inst
			}
		}
		if found == nil {
			m.mu.RUnlock()
			return nil, nil, fmt.Errorf("executor unavailable for platform %s", platform)
		}
		instances[platform] = found
	}
	m.mu.RUnlock()
	descriptions := make(map[string]execution.Description, len(instances))
	executors := make(map[string]execution.Executor, len(instances))
	for platform, inst := range instances {
		d, err := inst.Describe(ctx)
		if err != nil {
			return nil, nil, fmt.Errorf("platform %s handshake: %w", platform, err)
		}
		descriptions[platform], executors[platform] = d, inst
	}
	accounts, err := accountscope.Query(m.db).All(ctx)
	if err != nil {
		return nil, nil, err
	}
	identities := make([]routingbundle.AccountIdentity, 0, len(accounts))
	for _, a := range accounts {
		if _, ok := instances[a.Platform]; ok {
			identities = append(identities, routingbundle.AccountIdentity{ID: strconv.Itoa(a.ID), Platform: a.Platform, Type: a.Type})
		}
	}
	discovery, err := routingbundle.NewDiscovery(descriptions, identities)
	return discovery, executors, err
}

// Describe caches the handshake per process generation, never per platform.
// Reload creates another instance; it cannot silently mutate a compiled
// configuration's capability source. Failed discovery is not cached.
func (inst *PluginInstance) Describe(ctx context.Context) (execution.Description, error) {
	if !inst.acquireRequest() {
		return execution.Description{}, errPluginInstanceDraining
	}
	defer inst.releaseRequest()
	if inst.Gateway == nil || inst.Gateway.ExecutionClient == nil {
		return execution.Description{}, errors.New("single-attempt executor unavailable")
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

func (inst *PluginInstance) Execute(ctx context.Context, req execution.Request, sink execution.Sink) (execution.Result, error) {
	notSent := execution.Result{Status: execution.Failed, Evidence: execution.NotSent, Failure: &execution.Failure{Class: execution.Transient}}
	// Unlike the old Forward wrapper, do not Acquire() a replacement process.
	// The resolver selected this generation and its verified capabilities.
	if !inst.acquireRequest() {
		notSent.Failure.Message = errPluginInstanceDraining.Error()
		return notSent, nil
	}
	defer inst.releaseRequest()
	if inst.Gateway == nil || inst.Gateway.ExecutionClient == nil || req.Account.Platform != inst.Platform {
		notSent.Failure.Class = execution.InvalidRequest
		notSent.Failure.Message = "executor platform mismatch or unavailable"
		return notSent, nil
	}
	return inst.Gateway.Execute(ctx, req, sink)
}
