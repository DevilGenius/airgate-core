package catalog

import (
	"context"
	"database/sql"
	"errors"
	"fmt"

	rb "github.com/DevilGenius/airgate-core/internal/routingbundle"
	"github.com/DevilGenius/airgate-sdk/execution"
)

var _ rb.PublicationStore = (*Repository)(nil)
var _ rb.DraftStore = (*Repository)(nil)

func (r *Repository) Artifact(ctx context.Context, id int64) (rb.StoredArtifact, error) {
	var a rb.StoredArtifact
	err := r.db.QueryRowContext(ctx, `SELECT compiler_version,source_digest,artifact_digest,contract_requirements,compiled_artifact
FROM public.routing_bundles WHERE id=$1 AND state='published' AND deleted_at IS NULL`, id).Scan(&a.Compiler, &a.SourceDigest, &a.ArtifactDigest, &a.Requirements, &a.Artifact)
	return a, err
}

func (r *Repository) PriorPublication(ctx context.Context, draftID int64, operationID string) (rb.PublishResult, bool, error) {
	var p rb.PublishResult
	var versionID int64
	err := r.db.QueryRowContext(ctx, `SELECT e.bundle_id,CASE WHEN b.active_version_id IS NULL THEN b.base_bundle_id ELSE b.id END,b.revision,e.event_id FROM public.routing_outbox e
JOIN public.routing_bundles b ON b.id=e.bundle_id WHERE e.operation_id=$1::uuid AND e.event_kind='published'`, operationID).Scan(&versionID, &p.BundleID, &p.Revision, &p.EventID)
	if err == nil && versionID != draftID {
		return rb.PublishResult{}, false, &rb.DraftError{Err: errors.New("operation_id reused for another bundle")}
	}
	if errors.Is(err, sql.ErrNoRows) {
		return p, false, nil
	}
	return p, err == nil, err
}

// Only a receipt for the current compiler and execution contract can make
// publication a no-op. An upgrade must recompile even unchanged source.
func (r *Repository) PublishedDigest(ctx context.Context, id, revision int64, title string) (int64, string, error) {
	var version int64
	var digest string
	err := r.db.QueryRowContext(ctx, `SELECT b.id,b.source_digest FROM public.routing_bundles c
JOIN public.routing_bundles b ON b.id=c.active_version_id
WHERE c.id=$1 AND c.deleted_at IS NULL AND b.revision=$2 AND b.title=$3
AND b.compiler_version=$4 AND b.contract_requirements->'execution_contract'=to_jsonb($5::int)`,
		id, revision, title, rb.CompilerVersion, execution.ContractVersion).Scan(&version, &digest)
	if errors.Is(err, sql.ErrNoRows) {
		return 0, "", nil
	}
	return version, digest, err
}

// The normalized source, validation receipt, head swap and outbox event share
// one transaction. A failed publication leaves any saved draft editable.
func (r *Repository) CommitPublication(ctx context.Context, p rb.Publication, prepare func(rb.Catalog) (rb.StoredArtifact, error)) (int64, error) {
	tx, err := r.db.BeginTx(ctx, nil)
	if err != nil {
		return 0, err
	}
	defer tx.Rollback()
	id := p.DraftID
	if change := p.Replacement; change != nil {
		if err := tx.QueryRowContext(ctx, `SELECT public.routing_stage_replacement($1,$2,$3::jsonb,$4,$5)`, p.BundleID, change.Revision, string(change.Payload), change.Title, change.Actor).Scan(&id); err != nil {
			return 0, err
		}
	}
	if err := materialize(ctx, tx, id, p.DraftVersion); err != nil {
		return 0, err
	}
	normalized, err := readCatalog(tx.QueryRowContext(ctx, sourceQuery, id))
	if err != nil {
		return 0, err
	}
	a, err := prepare(normalized)
	if err != nil {
		return 0, err
	}
	if _, err := tx.ExecContext(ctx, `SELECT public.routing_store_artifact($1,$2,$3,$4,$5::jsonb,$6::jsonb)`, id, a.Compiler, a.SourceDigest, a.ArtifactDigest, string(a.Requirements), string(a.Artifact)); err != nil {
		return 0, err
	}
	var replaceID *int64
	if id != p.BundleID {
		replaceID = &p.BundleID
	}
	var eventID int64
	if err := tx.QueryRowContext(ctx, `SELECT public.routing_publish_bundle($1,$2::uuid,$3)`, id, p.OperationID, replaceID).Scan(&eventID); err != nil {
		return 0, err
	}
	if err := tx.Commit(); err != nil {
		return 0, fmt.Errorf("publication outcome uncertain; query bundle and operation: %w", err)
	}
	return eventID, nil
}
