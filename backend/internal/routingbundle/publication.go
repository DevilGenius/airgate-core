package routingbundle

import (
	"context"
	"database/sql"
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

type DiscoverFunc func(context.Context, Catalog) (Validation, map[string]execution.Executor, error)

type Publisher struct {
	ExecutionChanges   <-chan struct{}
	CatalogChanges     <-chan struct{}
	RefreshCredentials func(context.Context) error
	Store              PublicationStore
	Validation         Validation
	Discover           DiscoverFunc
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
		for target := range catalog.Routes() {
			if target.Disabled || missingPlatform(v, target.Platform) {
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
	Revision int64 `json:"revision"`
	EventID  int64 `json:"event_id"`
}

// A failed control-plane read leaves the last complete root installed.
func (p *Publisher) Reconcile(ctx context.Context) error {
	return p.reconcile(ctx, true)
}

func (p *Publisher) reconcile(ctx context.Context, full bool) error {
	p.Runtime.writer.Lock()
	defer p.Runtime.writer.Unlock()
	if err := ctx.Err(); err != nil {
		return err
	}
	if p.RefreshCredentials != nil {
		if err := p.RefreshCredentials(ctx); err != nil {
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
	retain := make(map[int64]bool)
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
			retain[version] = errors.Is(loadErr, errRuntimeRefresh)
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
		return left.GroupID == right.GroupID && left.BundleID == right.BundleID && left.Revision == right.Revision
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
	next, err := buildRoot(snapshots, live, checks)
	if err != nil {
		return err
	}
	for _, binding := range live {
		if retain[binding.version()] {
			next.retain(previous, binding)
		}
	}
	p.Runtime.root.Store(next.indexed())
	return nil
}

var errRuntimeRefresh = errors.New("routing refresh failed")

func publicationReadError(err error) error {
	var invalid *DraftError
	if errors.Is(err, sql.ErrNoRows) || errors.As(err, &invalid) {
		return err
	}
	return fmt.Errorf("%w: %w", errRuntimeRefresh, err)
}

func (p *Publisher) loadSnapshot(ctx context.Context, id int64) (*Snapshot, error) {
	c, err := p.Store.LoadPublished(ctx, id)
	if err != nil {
		return nil, publicationReadError(err)
	}
	if c.ID != id {
		return nil, errors.New("published version identity mismatch")
	}
	stored, err := p.Store.Artifact(ctx, id)
	if err != nil {
		return nil, publicationReadError(err)
	}
	if err := verifyPublication(c, stored); err != nil {
		return nil, err
	}
	v, executors, err := p.discover(ctx, c)
	if err != nil {
		return nil, fmt.Errorf("%w: %w", errRuntimeRefresh, err)
	}
	snapshot, err := compileRuntime(c, stored.SourceDigest, v)
	if err != nil {
		return nil, fmt.Errorf("%w: %w", errRuntimeRefresh, err)
	}
	snapshot.executors = executors
	return snapshot, nil
}

// ActivateGateway serializes the candidate probe and cutover with publications
// and refreshes. The manager calls install under its lock after all fallible
// activation steps succeed and before the previous instance begins draining.
func (p *Publisher) ActivateGateway(ctx context.Context, discover DiscoverFunc, activate func(install func()) error) error {
	p.Runtime.writer.Lock()
	defer p.Runtime.writer.Unlock()
	current := p.Runtime.root.Load()
	if current == nil || current.blocked != "" {
		return activate(func() {})
	}
	// A gateway may contribute price meters even to catalogs without a
	// route on its platform. Probe every serving version once, including
	// retained versions, then check currently valid idle publications.
	probe := Publisher{Store: p.Store, Discover: discover}
	next := &runtimeRoot{groups: maps.Clone(current.groups), checks: current.checks}
	compiled := make(map[int64]*Snapshot)
	for id, group := range current.groups {
		if group.snapshot == nil {
			continue
		}
		version := group.snapshot.ID()
		snapshot := compiled[version]
		if snapshot == nil {
			var err error
			snapshot, err = probe.loadSnapshot(ctx, version)
			if err != nil {
				return fmt.Errorf("gateway candidate failed serving version %d: %w", version, err)
			}
			compiled[version] = snapshot
		}
		group.install(snapshot)
		next.groups[id] = group
	}
	versions, err := p.Store.PublishedVersions(ctx)
	if err != nil {
		return err
	}
	for _, version := range versions {
		if reason, ok := current.checks[version]; !ok || reason != "" || compiled[version] != nil {
			continue
		}
		if _, err := probe.loadSnapshot(ctx, version); err != nil {
			return fmt.Errorf("gateway candidate failed published version %d: %w", version, err)
		}
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	next.indexed()
	return activate(func() { p.Runtime.root.Store(next) })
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
		case <-p.CatalogChanges:
			// Reload the authoritative database view, never notification data.
		case <-ticker.C:
		}
		if err := p.reconcile(ctx, full); err != nil && onError != nil {
			onError(err)
		}
	}
}
