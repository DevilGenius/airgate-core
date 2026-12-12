package routingbundle

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"maps"
	"slices"
	"time"

	"github.com/DevilGenius/airgate-sdk/execution"
)

// PublicationStore is intentionally independent of SQL and of HTTP handlers.
type PublicationStore interface {
	PublishedVersions(context.Context) ([]int64, error)
	Bindings(context.Context) ([]GroupBinding, error)
	LoadPublished(context.Context, int64) (Catalog, error)
	Artifact(context.Context, int64) (StoredArtifact, error)
}

type Publisher struct {
	ExecutionChanges   <-chan struct{}
	RefreshCredentials func(context.Context) error
	Store              PublicationStore
	Validation         Validation
	Discover           func(context.Context, Catalog) (Validation, map[string]execution.Executor, error)
	Runtime            *Runtime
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
		for _, target := range catalog.Targets {
			if !target.Enabled {
				continue
			}
			if target.Platform == "" || executors[target.Platform] == nil {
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
func (p *Publisher) Reconcile(ctx context.Context) error {
	return p.reconcile(ctx, true)
}

func (p *Publisher) reconcile(ctx context.Context, full bool) (err error) {
	p.Runtime.writer.Lock()
	defer p.Runtime.writer.Unlock()
	if err := ctx.Err(); err != nil {
		return err
	}
	defer func() {
		if err != nil && ctx.Err() == nil {
			p.Runtime.Block(err.Error())
		}
	}()
	if p.RefreshCredentials != nil {
		if err = p.RefreshCredentials(ctx); err != nil {
			return err
		}
	}
	bindings, err := p.Store.Bindings(ctx)
	if err != nil {
		return err
	}
	snapshots := make(map[int64]*Snapshot)
	live := make([]GroupBinding, 0, len(bindings))
	versions, err := p.Store.PublishedVersions(ctx)
	if err != nil {
		return err
	}
	previous := p.Runtime.root.Load()
	checks := make(map[int64]string, len(versions))
	load := func(version int64, active bool) {
		if _, seen := checks[version]; seen {
			return
		}
		var prior string
		var checked bool
		if previous != nil {
			prior, checked = previous.checks[version]
		}
		// Idle configurations retain only a verdict, not a resident plan.
		// Every startup and gateway replacement forces a fresh check.
		if !active && !full && checked && prior == "" {
			checks[version] = ""
			return
		}
		snapshot, loadErr := p.loadSnapshot(ctx, version)
		if loadErr != nil {
			checks[version] = loadErr.Error()
			if ctx.Err() == nil && (!checked || prior != checks[version]) {
				slog.WarnContext(ctx, "routing_validation_failed", "version_id", version, "error", loadErr)
			}
			return
		}
		checks[version] = ""
		if prior != "" {
			slog.InfoContext(ctx, "routing_validation_recovered", "version_id", version)
		}
		if active {
			snapshots[version] = snapshot
		}
	}
	for _, binding := range bindings {
		if binding.BundleID == 0 {
			continue
		}
		live = append(live, binding)
		load(binding.version(), true)
	}
	for _, version := range versions {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		load(version, false)
	}
	latest, err := p.Store.Bindings(ctx)
	if err != nil {
		return err
	}
	if !slices.EqualFunc(bindings, latest, func(left, right GroupBinding) bool {
		return left.GroupID == right.GroupID && left.BundleID == right.BundleID && left.Revision == right.Revision && maps.Equal(left.Priorities, right.Priorities)
	}) {
		return errors.New("group bindings changed during snapshot load; retry reconciliation")
	}
	for i := range bindings {
		if bindings[i].VersionID != latest[i].VersionID {
			// Another node published while loading. Keep the previous complete
			// root until the next refresh rather than installing a stale version.
			return nil
		}
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	return p.Runtime.replace(snapshots, live, checks)
}
func (p *Publisher) loadSnapshot(ctx context.Context, id int64) (*Snapshot, error) {
	c, err := p.Store.LoadPublished(ctx, id)
	if err != nil {
		return nil, err
	}
	if c.ID != id {
		return nil, errors.New("published version identity mismatch")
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
	// The initial scan runs synchronously after plugin loading. Events that
	// arrived during the scan remain queued and force another validation.
	for {
		var full bool
		select {
		case <-ctx.Done():
			return
		case <-p.ExecutionChanges:
			full = true
		case <-ticker.C:
		}
		if err := p.reconcile(ctx, full); err != nil && onError != nil {
			onError(err)
		}
	}
}

func (r *Repository) Artifact(ctx context.Context, id int64) (StoredArtifact, error) {
	var a StoredArtifact
	err := r.DB.QueryRowContext(ctx, `SELECT compiler_version,source_digest,artifact_digest,contract_requirements,compiled_artifact FROM public.routing_bundles WHERE id=$1 AND state='published' AND deleted_at IS NULL`, id).Scan(&a.Compiler, &a.SourceDigest, &a.ArtifactDigest, &a.Requirements, &a.Artifact)
	return a, err
}
