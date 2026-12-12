package routingbundle

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"

	"github.com/google/uuid"
)

// PublishDraft has no intermediate durable state. Failed validation, CAS or
// readiness checks roll back the entire normalized candidate to its draft.
func (p *Publisher) PublishDraft(ctx context.Context, r *Repository, id, revision int64, operationID string) (PublishResult, error) {
	if _, err := uuid.Parse(operationID); err != nil {
		return PublishResult{}, &DraftError{errors.New("invalid operation_id")}
	}
	var priorID, priorEvent int64
	err := r.DB.QueryRowContext(ctx, `SELECT bundle_id,event_id FROM public.routing_outbox WHERE operation_id=$1::uuid AND event_kind='published'`, operationID).Scan(&priorID, &priorEvent)
	if err == nil {
		if priorID != id {
			return PublishResult{}, &DraftError{errors.New("operation_id reused for another bundle")}
		}
		return PublishResult{BundleID: id, EventID: priorEvent}, nil
	}
	if !errors.Is(err, sql.ErrNoRows) {
		return PublishResult{}, err
	}
	d, err := r.Draft(ctx, id)
	if err != nil {
		return PublishResult{}, err
	}
	if d.State != "draft" || d.Revision != revision {
		return PublishResult{}, &DraftError{errors.New("draft revision conflict")}
	}
	source, err := DecodeCatalog(d.Payload)
	if err != nil {
		return PublishResult{}, err
	}
	source.ID = id
	return p.publish(ctx, r, source, revision, operationID, nil)
}

type Replacement struct {
	Revision int64           `json:"revision"`
	Title    string          `json:"title"`
	Payload  json.RawMessage `json:"payload"`
	Actor    string          `json:"-"`
}

// ReplacePublished advances a stable configuration without rebinding groups or
// changing any target referenced by the attempt journal.
func (p *Publisher) ReplacePublished(ctx context.Context, r *Repository, id int64, change Replacement) (PublishResult, error) {
	if id <= 0 || change.Revision <= 0 || change.Actor == "" || len(change.Payload) > 16<<20 {
		return PublishResult{}, &DraftError{errors.New("invalid replacement identity, revision, actor or size")}
	}
	source, err := DecodeCatalog(change.Payload)
	if err != nil {
		return PublishResult{}, err
	}
	if source.ID != 0 && source.ID != id {
		return PublishResult{}, &DraftError{errors.New("configuration identity mismatch")}
	}
	if source.ID != 0 {
		source.ID = 0
		change.Payload, err = json.Marshal(source)
		if err != nil {
			return PublishResult{}, err
		}
	}
	source.ID = id
	return p.publish(ctx, r, source, change.Revision, uuid.NewString(), &change)
}

func (p *Publisher) publish(ctx context.Context, r *Repository, source Catalog, revision int64, operationID string, change *Replacement) (PublishResult, error) {
	validation, executors, err := p.discover(ctx, source)
	if err != nil {
		return PublishResult{}, err
	}
	if p.Runtime != nil {
		p.Runtime.writer.Lock()
		defer p.Runtime.writer.Unlock()
	}
	tx, err := r.DB.BeginTx(ctx, nil)
	if err != nil {
		return PublishResult{}, err
	}
	defer tx.Rollback()
	id := source.ID
	var replaceID *int64
	if change != nil {
		replaceID = &source.ID
		if err := tx.QueryRowContext(ctx, `SELECT public.routing_stage_replacement($1,$2,$3::jsonb,$4,$5)`, source.ID, revision, string(change.Payload), change.Title, change.Actor).Scan(&id); err != nil {
			return PublishResult{}, err
		}
		revision++
	}
	if err := materialize(ctx, tx, id, revision); err != nil {
		return PublishResult{}, err
	}
	normalized, err := readCatalog(tx.QueryRowContext(ctx, sourceQuery, id))
	if err != nil {
		return PublishResult{}, err
	}
	snapshot, artifact, err := compileArtifact(normalized, validation)
	if err != nil {
		return PublishResult{}, &DraftError{err}
	}
	hash, data, err := digest(artifact)
	if err != nil {
		return PublishResult{}, err
	}
	_, requirements, err := digest(artifact.Requirements)
	if err != nil {
		return PublishResult{}, err
	}
	if _, err := tx.ExecContext(ctx, `SELECT public.routing_store_artifact($1,$2,$3,$4,$5::jsonb,$6::jsonb)`, id, artifact.Compiler, artifact.SourceDigest, hash, string(requirements), string(data)); err != nil {
		return PublishResult{}, err
	}
	var eventID int64
	if err := tx.QueryRowContext(ctx, `SELECT public.routing_publish_bundle($1,$2::uuid,$3)`, id, operationID, replaceID).Scan(&eventID); err != nil {
		return PublishResult{}, err
	}
	if err := tx.Commit(); err != nil {
		return PublishResult{}, fmt.Errorf("publication outcome uncertain; query bundle and operation: %w", err)
	}
	if p.Runtime != nil {
		snapshot.digest = hash
		snapshot.executors = executors
		p.Runtime.swapPublished(source.ID, snapshot)
	}
	return PublishResult{BundleID: source.ID, EventID: eventID}, nil
}
