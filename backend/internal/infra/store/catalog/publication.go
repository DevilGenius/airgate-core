package catalog

import (
	"context"
	"database/sql"
	"errors"
	"fmt"

	rb "github.com/DevilGenius/airgate-core/internal/routingbundle"
)

var _ rb.PublicationStore = (*Repository)(nil)
var _ rb.DraftStore = (*Repository)(nil)

func (r *Repository) Artifact(ctx context.Context, id int64) (rb.StoredArtifact, error) {
	// The database mirrors receipt metadata. New receipts have no requirements.
	var a rb.StoredArtifact
	err := r.db.QueryRowContext(ctx, `SELECT compiler_version,source_digest,artifact_digest,compiled_artifact
FROM public.routing_bundles WHERE id=$1 AND state='published' AND deleted_at IS NULL
AND contract_requirements = COALESCE(compiled_artifact->'requirements', '{}'::jsonb)`, id).Scan(&a.Compiler, &a.SourceDigest, &a.ArtifactDigest, &a.Artifact)
	return a, err
}

func (r *Repository) PriorPublication(ctx context.Context, draftID int64, operationID string) (rb.PublishResult, bool, error) {
	var p rb.PublishResult
	var versionID int64
	err := r.db.QueryRowContext(ctx, `SELECT e.bundle_id,CASE WHEN b.active_version_id IS NULL THEN b.base_bundle_id ELSE b.id END,b.revision,e.event_id FROM public.routing_outbox e
JOIN public.routing_bundles b ON b.id=e.bundle_id WHERE e.operation_id=$1::uuid AND e.event_kind='published'
UNION ALL SELECT id,base_bundle_id,revision,0 FROM public.routing_bundles WHERE unchanged_operation_id=$1::uuid`, operationID).Scan(&versionID, &p.BundleID, &p.Revision, &p.EventID)
	if err == nil && versionID != draftID {
		return rb.PublishResult{}, false, &rb.DraftError{Err: errors.New("operation_id reused for another bundle")}
	}
	if errors.Is(err, sql.ErrNoRows) {
		return p, false, nil
	}
	return p, err == nil, err
}

// Runtime recompilation is independent of the user-visible source revision.
func (r *Repository) PublishedDigest(ctx context.Context, id, revision int64, title string) (int64, string, error) {
	var version int64
	var digest string
	err := r.db.QueryRowContext(ctx, `SELECT b.id,b.source_digest FROM public.routing_bundles c
JOIN public.routing_bundles b ON b.id=c.active_version_id
WHERE c.id=$1 AND c.deleted_at IS NULL AND b.revision=$2 AND b.title=$3`, id, revision, title).Scan(&version, &digest)
	if errors.Is(err, sql.ErrNoRows) {
		return 0, "", nil
	}
	return version, digest, err
}

// The release log and unchanged draft receipts share one operation ID namespace.
func lockPublicationOperation(ctx context.Context, tx *sql.Tx, operation string) error {
	if _, err := tx.ExecContext(ctx, `SELECT pg_advisory_xact_lock(hashtextextended($1::uuid::text, 0))`, operation); err != nil {
		return err
	}
	var used bool
	if err := tx.QueryRowContext(ctx, `SELECT EXISTS(SELECT FROM public.routing_outbox WHERE operation_id=$1::uuid)
OR EXISTS(SELECT FROM public.routing_bundles WHERE unchanged_operation_id=$1::uuid)`, operation).Scan(&used); err != nil {
		return err
	}
	if used {
		return &rb.DraftError{Err: errors.New("operation_id already used")}
	}
	return nil
}

// CommitUnchanged rechecks both versions under lock before retiring the draft.
func (r *Repository) CommitUnchanged(ctx context.Context, p rb.Publication) error {
	tx, err := r.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	if err := lockPublicationOperation(ctx, tx, p.OperationID); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, `SELECT public.routing_lock_draft($1,$2)`, p.DraftID, p.DraftVersion); err != nil {
		return err
	}
	var head int64
	err = tx.QueryRowContext(ctx, `SELECT root.id FROM public.routing_bundles root
JOIN public.routing_bundles active ON active.id=root.active_version_id
WHERE root.id=$1 AND root.deleted_at IS NULL AND active.revision=$2 FOR SHARE OF root`, p.BundleID, p.BaseRevision).Scan(&head)
	if errors.Is(err, sql.ErrNoRows) {
		return &rb.DraftError{Err: errors.New("configuration revision conflict")}
	}
	if err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, `UPDATE public.routing_bundles SET deleted_at=clock_timestamp(),
updated_at=clock_timestamp(), unchanged_operation_id=$2::uuid WHERE id=$1`, p.DraftID, p.OperationID); err != nil {
		return err
	}
	return tx.Commit()
}

// The normalized source, validation receipt, head swap and outbox event share
// one transaction. A failed publication leaves any saved draft editable.
func (r *Repository) CommitPublication(ctx context.Context, p rb.Publication, prepare func(rb.Catalog) (rb.StoredArtifact, error)) (int64, error) {
	tx, err := r.db.BeginTx(ctx, nil)
	if err != nil {
		return 0, err
	}
	defer func() { _ = tx.Rollback() }()
	if err := lockPublicationOperation(ctx, tx, p.OperationID); err != nil {
		return 0, err
	}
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
	if _, err := tx.ExecContext(ctx, `SELECT public.routing_store_artifact($1,$2,$3,$4,'{}'::jsonb,$5::jsonb)`, id, a.Compiler, a.SourceDigest, a.ArtifactDigest, string(a.Artifact)); err != nil {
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
