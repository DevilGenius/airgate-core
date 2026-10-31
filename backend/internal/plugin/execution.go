package plugin

import (
	"context"
	"encoding/json"
	"errors"

	"github.com/DevilGenius/airgate-sdk/execution"
)

var _ execution.Executor = (*PluginInstance)(nil)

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
