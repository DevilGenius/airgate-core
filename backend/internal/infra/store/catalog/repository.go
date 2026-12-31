// Package catalog persists routing configurations and immutable publication receipts.
package catalog

import (
	"context"
	"database/sql"
	"encoding/json/jsontext"
	"encoding/json/v2"
	"errors"
	"fmt"

	rb "github.com/DevilGenius/airgate-core/internal/routingbundle"
)

// Repository operates only on routing's versioned schema. It never creates
// tables at request time or mutates public groups/accounts or historical usage.
type Repository struct{ db *sql.DB }

func New(db *sql.DB) *Repository { return &Repository{db: db} }

// SaveDraft allows incomplete DSL, but never changes active or publishes an
// event. Draft version checks are independent of the published revision.
func (r *Repository) SaveDraft(ctx context.Context, id, draftVersion int64, title string, payload jsontext.Value, actor string) (rb.Draft, error) {
	if err := rb.ValidateDraft(title, payload, actor); err != nil {
		return rb.Draft{}, err
	}
	d := rb.Draft{ID: id, Title: title, State: "draft"}
	err := r.db.QueryRowContext(ctx, `SELECT public.routing_save_draft($1,$2,$3::jsonb,$4,$5), base_bundle_id, revision
FROM public.routing_bundles WHERE id=$1`, id, draftVersion, string(payload), title, actor).Scan(&d.DraftVersion, &d.BaseBundleID, &d.Revision)
	return d, err
}

// An update draft records the expected head revision. Copies instead start at
// revision zero and publish as independent configurations.
func (r *Repository) CreateUpdateDraft(ctx context.Context, base int64, change rb.Replacement) (int64, error) {
	if err := rb.ValidateDraft(change.Title, change.Payload, change.Actor); err != nil {
		return 0, err
	}
	var id int64
	err := r.db.QueryRowContext(ctx, `SELECT public.routing_stage_replacement($1,$2,$3::jsonb,$4,$5)`, base, change.Revision, string(change.Payload), change.Title, change.Actor).Scan(&id)
	return id, err
}

func (r *Repository) CreateDraft(ctx context.Context, base *int64, title string, payload jsontext.Value, actor string) (int64, error) {
	if err := rb.ValidateDraft(title, payload, actor); err != nil {
		return 0, err
	}
	var id int64
	err := r.db.QueryRowContext(ctx, `SELECT public.routing_create_draft($1,$2::jsonb,$3,$4)`, base, string(payload), title, actor).Scan(&id)
	return id, err
}

func (r *Repository) Draft(ctx context.Context, id int64) (rb.Draft, error) {
	var d rb.Draft
	err := r.db.QueryRowContext(ctx, `SELECT id,base_bundle_id,revision,draft_version,state,title,draft_payload FROM public.routing_bundles WHERE id=$1 AND state='draft' AND deleted_at IS NULL`, id).Scan(&d.ID, &d.BaseBundleID, &d.Revision, &d.DraftVersion, &d.State, &d.Title, &d.Payload)
	return d, err
}

// Drafts lists editable drafts; published versions are listed separately.
func (r *Repository) Drafts(ctx context.Context, limit int) ([]rb.DraftSummary, error) {
	if limit <= 0 || limit > 200 {
		limit = 50
	}
	rows, err := r.db.QueryContext(ctx, `SELECT id,base_bundle_id,revision,draft_version,state,title,updated_at
        FROM public.routing_bundles WHERE state='draft' AND deleted_at IS NULL
        ORDER BY updated_at DESC, id DESC LIMIT $1`, limit)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	drafts := make([]rb.DraftSummary, 0, limit)
	for rows.Next() {
		var d rb.DraftSummary
		if err := rows.Scan(&d.ID, &d.BaseBundleID, &d.Revision, &d.DraftVersion, &d.State, &d.Title, &d.UpdatedAt); err != nil {
			return nil, err
		}
		drafts = append(drafts, d)
	}
	return drafts, rows.Err()
}

// PublishedModelKeys reads the global actual-model inventory, including
// unbound configurations and models with no current request or target. Only
// the active version of each non-deleted configuration contributes keys.
func (r *Repository) PublishedModelKeys(ctx context.Context, prefix string) ([]string, error) {
	rows, err := r.db.QueryContext(ctx, `SELECT DISTINCT m.model_key
FROM public.routing_bundles b
JOIN public.routing_models m ON m.bundle_id=b.active_version_id
WHERE b.deleted_at IS NULL AND b.state='published' AND m.enabled AND starts_with(m.model_key,$1)
ORDER BY m.model_key`, prefix)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	var keys []string
	for rows.Next() {
		var key string
		if err := rows.Scan(&key); err != nil {
			return nil, err
		}
		keys = append(keys, key)
	}
	return keys, rows.Err()
}

// PublishedProbePrices captures one consistent price snapshot before execution.
// Prefer configurations bound to this credential. Unbound credentials use the
// same global physical inventory as PublishedModelKeys, never drafts/history.
func (r *Repository) PublishedProbePrices(ctx context.Context, accountID int, model string) ([]rb.ProbeCard, error) {
	rows, err := r.db.QueryContext(ctx, `WITH scoped AS (
 SELECT DISTINCT g.bundle_id FROM public.account_groups a
 JOIN public.routing_group_bindings g ON g.group_id=a.group_id
 WHERE a.account_id=$1 AND g.bundle_id IS NOT NULL
)
SELECT jsonb_build_object('version_id',v.id,'model',m.model_key,'tool_policies',v.tool_policies,'tool_costs',m.tool_costs,
 'pricing',jsonb_build_object('currency',m.currency,'meter_scheme',m.meter_scheme,'meter_scheme_version',m.meter_scheme_version,'rates',m.rates,'tiering',m.tiering))
FROM public.routing_bundles b
JOIN public.routing_bundles v ON v.id=b.active_version_id
JOIN public.routing_models m ON m.bundle_id=v.id
WHERE b.deleted_at IS NULL AND b.state='published' AND m.enabled AND m.model_key=$2
 AND (NOT EXISTS (SELECT FROM scoped) OR b.id IN (SELECT bundle_id FROM scoped))
ORDER BY v.id`, accountID, model)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	var cards []rb.ProbeCard
	for rows.Next() {
		var raw []byte
		if err := rows.Scan(&raw); err != nil {
			return nil, err
		}
		var card rb.ProbeCard
		if err := json.Unmarshal(raw, &card); err != nil {
			return nil, err
		}
		cards = append(cards, card)
	}
	return cards, rows.Err()
}

// PublishedVersions lists only current heads, never drafts or superseded
// versions referenced by historical requests.
func (r *Repository) PublishedVersions(ctx context.Context) ([]int64, error) {
	rows, err := r.db.QueryContext(ctx, `SELECT active_version_id FROM public.routing_bundles WHERE active_version_id IS NOT NULL AND deleted_at IS NULL ORDER BY id`)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	var ids []int64
	for rows.Next() {
		var id int64
		if err := rows.Scan(&id); err != nil {
			return nil, err
		}
		ids = append(ids, id)
	}
	return ids, rows.Err()
}

// Bundles pages stable configuration IDs, not their private execution versions.
func (r *Repository) Bundles(ctx context.Context, before int64, limit int) ([]rb.DraftSummary, error) {
	if limit <= 0 || limit > 200 {
		limit = 50
	}
	rows, err := r.db.QueryContext(ctx, `SELECT c.id,c.base_bundle_id,v.revision,v.state,v.title,v.updated_at,v.id
        FROM public.routing_bundles c JOIN public.routing_bundles v ON v.id=c.active_version_id
        WHERE c.deleted_at IS NULL AND ($1::bigint=0 OR c.id<$1) ORDER BY c.id DESC LIMIT $2`, before, limit)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	items := make([]rb.DraftSummary, 0, limit)
	for rows.Next() {
		var d rb.DraftSummary
		if err := rows.Scan(&d.ID, &d.BaseBundleID, &d.Revision, &d.State, &d.Title, &d.UpdatedAt, &d.VersionID); err != nil {
			return nil, err
		}
		items = append(items, d)
	}
	return items, rows.Err()
}

// DeleteBundle hides an unused bundle while retaining immutable audit content.
func (r *Repository) DeleteBundle(ctx context.Context, id int64, actor string) error {
	if actor == "" {
		return &rb.DraftError{Err: errors.New("actor is missing")}
	}
	var deleted int64
	if err := r.db.QueryRowContext(ctx, `SELECT public.routing_delete_bundle($1,$2)`, id, actor).Scan(&deleted); err != nil {
		return err
	}
	if deleted == 0 {
		return sql.ErrNoRows
	}
	return nil
}

// materialize writes normalized rows inside the publication transaction only.
func materialize(ctx context.Context, tx *sql.Tx, id, draftVersion int64) error {
	if _, err := tx.ExecContext(ctx, `SELECT public.routing_lock_draft($1,$2)`, id, draftVersion); err != nil {
		return err
	}
	var payload []byte
	if err := tx.QueryRowContext(ctx, `SELECT draft_payload FROM public.routing_bundles WHERE id=$1`, id).Scan(&payload); err != nil {
		return err
	}
	c, err := rb.DecodeCatalog(payload)
	if err != nil {
		return err
	}
	if c.ID != 0 && c.ID != id {
		return &rb.DraftError{Err: errors.New("draft bundle identity mismatch")}
	}
	c.NormalizePublication()
	for _, m := range c.Models {
		rates, err := json.Marshal(m.Pricing.Rates)
		if err != nil {
			return err
		}
		var tiering any
		if m.Pricing.Tiering != nil {
			data, err := json.Marshal(m.Pricing.Tiering)
			if err != nil {
				return err
			}
			tiering = string(data)
		}
		profile, err := json.Marshal(m.Profile)
		if err != nil {
			return err
		}
		toolCosts, err := json.Marshal(m.ToolCosts)
		if err != nil {
			return err
		}
		_, err = tx.ExecContext(ctx, `INSERT INTO public.routing_models(bundle_id,model_key,display_name,description,enabled,profile,context_window,max_output_tokens,capabilities,currency,meter_scheme,meter_scheme_version,rates,tiering,tool_costs) VALUES($1,$2,$3,$4,$5,$6::jsonb,$7,$8,$9::jsonb,$10,$11,$12,$13::jsonb,$14::jsonb,$15::jsonb)`, id, m.Key, m.DisplayName, m.Description, m.Enabled, string(profile), m.ContextWindow, m.MaxOutputTokens, string(m.Capabilities), m.Pricing.Currency, m.Pricing.Scheme, m.Pricing.Version, string(rates), tiering, string(toolCosts))
		if err != nil {
			return fmt.Errorf("models.%s: %w", m.Key, err)
		}
	}
	requests, err := json.Marshal(c.Requests)
	if err != nil {
		return err
	}
	contracts, err := json.Marshal(c.Contracts)
	if err != nil {
		return err
	}
	tools, err := json.Marshal(c.ToolPolicies)
	if err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, `SELECT public.routing_store_source($1,$2::jsonb,$3::jsonb,$4::jsonb,$5::jsonb)`, id, string(requests), string(contracts), string(c.PolicySnapshot), string(tools)); err != nil {
		return err
	}
	return nil
}

// PublishedConfig reads the editable identity, revision and content in one MVCC snapshot.
func (r *Repository) PublishedConfig(ctx context.Context, id int64) (rb.DraftSummary, rb.Catalog, error) {
	var d rb.DraftSummary
	var raw []byte
	err := r.db.QueryRowContext(ctx, `SELECT c.id,c.base_bundle_id,b.revision,b.state,b.title,b.updated_at,`+catalogJSON+`
		FROM public.routing_bundles c JOIN public.routing_bundles b ON b.id=c.active_version_id
		WHERE c.id=$1 AND c.deleted_at IS NULL`, id).Scan(&d.ID, &d.BaseBundleID, &d.Revision, &d.State, &d.Title, &d.UpdatedAt, &raw)
	if err != nil {
		return d, rb.Catalog{}, err
	}
	catalog, err := rb.DecodeCatalog(raw)
	catalog.ID = id
	return d, catalog, err
}

// LoadPublished loads the exact execution version pinned by Bindings, never a moving head.
func (r *Repository) LoadPublished(ctx context.Context, id int64) (rb.Catalog, error) {
	return readCatalog(r.db.QueryRowContext(ctx, sourceQuery+` AND b.state='published' AND b.deleted_at IS NULL`, id))
}

func readCatalog(row *sql.Row) (rb.Catalog, error) {
	var data []byte
	if err := row.Scan(&data); err != nil {
		return rb.Catalog{}, err
	}
	return rb.DecodeCatalog(data)
}

const sourceQuery = `SELECT ` + catalogJSON + ` FROM public.routing_bundles b WHERE b.id=$1`

const catalogJSON = `jsonb_build_object(
 'bundle_id',b.id,
 'models',COALESCE((SELECT jsonb_agg(jsonb_build_object('key',model_key,'display_name',display_name,'description',description,'enabled',enabled,'profile',profile,'context_window',context_window,'max_output_tokens',max_output_tokens,'capabilities',capabilities,'tool_costs',tool_costs,'pricing',jsonb_build_object('currency',currency,'meter_scheme',meter_scheme,'meter_scheme_version',meter_scheme_version,'rates',rates,'tiering',tiering)) ORDER BY model_key) FROM public.routing_models WHERE bundle_id=b.id),'[]'::jsonb),
 'requests',b.request_models,'contracts',b.capability_contracts,'policy_snapshot',b.policy_snapshot,'tool_policies',b.tool_policies
)`
