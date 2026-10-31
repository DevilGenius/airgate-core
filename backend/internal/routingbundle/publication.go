package routingbundle

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"time"
)

// PublicationStore is intentionally independent of SQL and of HTTP handlers.
type PublicationStore interface {
	Active(context.Context) (Active, error)
	LoadSource(context.Context, int64) (Catalog, string, error)
	Artifact(context.Context, int64) (StoredArtifact, error)
	Prepare(context.Context, int64, Artifact) error
	Publish(context.Context, int64, int64, string) (int64, error)
}

type Release struct {
	BundleID       int64
	SourceDigest   string
	ArtifactDigest string
}

// Coordinator must hold a versioned-ingress barrier or pause new ingress while
// commit runs. A readiness probe alone is insufficient. There is no default
// no-op implementation: an unconfigured deployment cannot publish.
type Coordinator interface {
	WithReady(context.Context, Release, func(context.Context) error) error
}

type Publisher struct {
	Store       PublicationStore
	Validation  Validation
	Runtime     *Runtime
	Coordinator Coordinator
	mu          sync.Mutex
}

func (p *Publisher) Prepare(ctx context.Context, id int64) error {
	c, state, err := p.Store.LoadSource(ctx, id)
	if err != nil {
		return err
	}
	if state != "sealed" {
		return errors.New("only sealed bundles can be compiled")
	}
	_, artifact, err := compileArtifact(c, p.Validation)
	if err != nil {
		return err
	}
	return p.Store.Prepare(ctx, id, artifact)
}

type PublishResult struct {
	Generation int64 `json:"generation"`
	Applied    bool  `json:"applied"`
}

func (p *Publisher) Publish(ctx context.Context, id, expectedGeneration int64, operationID string) (PublishResult, error) {
	if p.Coordinator == nil {
		return PublishResult{}, errors.New("publication coordinator unavailable")
	}
	c, state, err := p.Store.LoadSource(ctx, id)
	if err != nil {
		return PublishResult{}, err
	}
	// A published bundle is accepted only for the SQL operation-id replay path;
	// the database function rejects attempts to republish under a new identity.
	if state != "prepared" && state != "published" {
		return PublishResult{}, errors.New("bundle is not prepared")
	}
	stored, err := p.Store.Artifact(ctx, id)
	if err != nil {
		return PublishResult{}, err
	}
	if _, err := Verify(c, stored, p.Validation); err != nil {
		return PublishResult{}, err
	}
	result := PublishResult{}
	err = p.Coordinator.WithReady(ctx, Release{id, stored.SourceDigest, stored.ArtifactDigest}, func(ctx context.Context) error {
		generation, err := p.Store.Publish(ctx, id, expectedGeneration, operationID)
		if err != nil {
			return err
		}
		result.Generation = generation
		// Reload actual active, not the operation's historical bundle. Retrying a
		// successful old operation must never roll back a newer publication.
		if err := p.Reconcile(ctx); err != nil {
			return fmt.Errorf("database committed; local apply pending: %w", err)
		}
		current, err := p.Runtime.Capture(id)
		result.Applied = err == nil && current != nil
		return nil
	})
	if err == nil && result.Generation == 0 {
		return result, errors.New("coordinator did not execute commit")
	}
	return result, err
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
	for i := 0; i < 3; i++ {
		a, err := p.Store.Active(ctx)
		if err != nil {
			return err
		}
		if a.BundleID == 0 {
			return ErrNotReady
		}
		c, state, err := p.Store.LoadSource(ctx, a.BundleID)
		if err != nil {
			return err
		}
		if state != "published" {
			return errors.New("active bundle is not published")
		}
		stored, err := p.Store.Artifact(ctx, a.BundleID)
		if err != nil {
			return err
		}
		s, err := Verify(c, stored, p.Validation)
		if err != nil {
			return err
		}
		latest, err := p.Store.Active(ctx)
		if err != nil {
			return err
		}
		if latest != a {
			continue
		}
		return p.Runtime.Activate(a.Generation, s)
	}
	return errors.New("active changed repeatedly during reload")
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
	err := r.DB.QueryRowContext(ctx, `SELECT compiler_version,source_digest,artifact_digest,contract_requirements,compiled_artifact FROM routing.bundles WHERE id=$1 AND state IN ('prepared','published')`, id).Scan(&a.Compiler, &a.SourceDigest, &a.ArtifactDigest, &a.Requirements, &a.Artifact)
	return a, err
}

func (r *Repository) Prepare(ctx context.Context, id int64, a Artifact) error {
	artifactDigest, data, err := digest(a)
	if err != nil {
		return err
	}
	_, requirements, err := digest(a.Requirements)
	if err != nil {
		return err
	}
	_, err = r.DB.ExecContext(ctx, `SELECT routing.prepare_bundle($1,$2,$3,$4,$5::jsonb,$6::jsonb)`, id, a.Compiler, a.SourceDigest, artifactDigest, string(requirements), string(data))
	return err
}

func (r *Repository) Publish(ctx context.Context, id, generation int64, operationID string) (int64, error) {
	var next int64
	err := r.DB.QueryRowContext(ctx, `SELECT routing.publish_bundle($1,$2,$3::uuid)`, id, generation, operationID).Scan(&next)
	return next, err
}
