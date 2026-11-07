package routingbundle

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"sync"
	"time"

	"github.com/DevilGenius/airgate-sdk/execution"
)

// PublicationStore is intentionally independent of SQL and of HTTP handlers.
type PublicationStore interface {
	Bindings(context.Context) ([]GroupBinding, error)
	LoadSource(context.Context, int64) (Catalog, string, error)
	Artifact(context.Context, int64) (StoredArtifact, error)
}

type Release struct {
	BundleID       int64
	SourceDigest   string
	ArtifactDigest string
}

type Publisher struct {
	Store      PublicationStore
	Validation Validation
	Discover   func(context.Context, Catalog) (Validation, map[string]execution.Executor, error)
	Runtime    *Runtime
	mu         sync.Mutex
}

func (p *Publisher) discover(ctx context.Context, catalog Catalog) (Validation, map[string]execution.Executor, error) {
	if p.Discover != nil {
		v, executors, err := p.Discover(ctx, catalog)
		if err != nil {
			return nil, nil, err
		}
		if v == nil {
			return nil, nil, errors.New("discovery returned no validator")
		}
		platforms := make(map[string]string, len(catalog.Channels))
		for _, channel := range catalog.Channels {
			platforms[channel.Key] = channel.Platform
		}
		for _, target := range catalog.Targets {
			if !target.Enabled {
				continue
			}
			if platform := platforms[target.Channel]; platform == "" || executors[platform] == nil {
				return nil, nil, fmt.Errorf("target %s has no execution handle", target.Key)
			}
		}
		copy := make(map[string]execution.Executor, len(executors))
		for platform, executor := range executors {
			copy[platform] = executor
		}
		return v, copy, nil
	}
	if p.Validation == nil {
		return nil, nil, errors.New("execution discovery unavailable")
	}
	return p.Validation, nil, nil
}

type PublishResult struct {
	BundleID int64 `json:"bundle_id"`
	EventID  int64 `json:"event_id"`
}

// Reconcile is used at startup and after notifications; polling repairs lost
// outbox notifications. Failure blocks NEW data-plane requests but does not
// terminate management services or invalidate an already captured snapshot.
func (p *Publisher) Reconcile(ctx context.Context) (err error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	defer func() {
		if err != nil {
			p.Runtime.Block(err.Error())
		}
	}()
	bindings, err := p.Store.Bindings(ctx)
	if err != nil {
		return err
	}
	snapshots := make(map[int64]*Snapshot)
	live := make([]GroupBinding, 0, len(bindings))
	failures := make(map[int64]string)
	for _, binding := range bindings {
		if binding.BundleID == 0 {
			continue
		}
		live = append(live, binding)
		if snapshots[binding.BundleID] != nil || failures[binding.BundleID] != "" {
			continue
		}
		snapshot, loadErr := p.loadSnapshot(ctx, binding.BundleID)
		if loadErr != nil {
			failures[binding.BundleID] = loadErr.Error()
			continue
		}
		snapshots[binding.BundleID] = snapshot
	}
	latest, err := p.Store.Bindings(ctx)
	if err != nil {
		return err
	}
	if !slices.Equal(bindings, latest) {
		return errors.New("group bindings changed during snapshot load; retry reconciliation")
	}
	return p.Runtime.replace(snapshots, live, failures)
}
func (p *Publisher) loadSnapshot(ctx context.Context, id int64) (*Snapshot, error) {
	c, state, err := p.Store.LoadSource(ctx, id)
	if err != nil {
		return nil, err
	}
	if state != "published" {
		return nil, errors.New("bound bundle is not published")
	}
	stored, err := p.Store.Artifact(ctx, id)
	if err != nil {
		return nil, err
	}
	v, executors, err := p.discover(ctx, c)
	if err != nil {
		return nil, err
	}
	snapshot, err := Verify(c, stored, v)
	if err != nil {
		return nil, err
	}
	snapshot.executors = executors
	return snapshot, nil
}
func (p *Publisher) Watch(ctx context.Context, interval time.Duration, onError func(error)) {
	if interval < time.Second {
		interval = time.Second
	}
	ticker := time.NewTicker(interval)
	defer ticker.Stop()
	for {
		if err := p.Reconcile(ctx); err != nil && onError != nil {
			onError(err)
		}
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
	}
}

func (r *Repository) Artifact(ctx context.Context, id int64) (StoredArtifact, error) {
	var a StoredArtifact
	err := r.DB.QueryRowContext(ctx, `SELECT compiler_version,source_digest,artifact_digest,contract_requirements,compiled_artifact FROM public.routing_bundles WHERE id=$1 AND state='published'`, id).Scan(&a.Compiler, &a.SourceDigest, &a.ArtifactDigest, &a.Requirements, &a.Artifact)
	return a, err
}
