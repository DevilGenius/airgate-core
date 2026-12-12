package routingbundle

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"time"
)

// Repository operates only on routing's versioned schema. It never creates
// tables at request time or mutates public groups/accounts or historical usage.
type Repository struct{ DB *sql.DB }

type DraftError struct{ Err error }

func (e *DraftError) Error() string { return e.Err.Error() }
func (e *DraftError) Unwrap() error { return e.Err }

func validateDraft(payload json.RawMessage, actor string) error {
	if len(payload) > 16<<20 || actor == "" {
		return &DraftError{errors.New("draft exceeds 16 MiB or actor is missing")}
	}
	_, err := DecodeCatalog(payload)
	return err
}

func DecodeCatalog(payload json.RawMessage) (Catalog, error) {
	var catalog Catalog
	if err := decodeStrict(payload, &catalog); err != nil {
		return Catalog{}, &DraftError{err}
	}
	if catalog.Requests == nil {
		return Catalog{}, &DraftError{errors.New("requests array is required")}
	}
	for _, request := range catalog.Requests {
		if request.CredentialTypes != nil && len(request.CredentialTypes) == 0 {
			return Catalog{}, &DraftError{errors.New("credential_types must be omitted or non-empty")}
		}
	}
	return catalog, nil
}

type Draft struct {
	ID           int64           `json:"id"`
	BaseBundleID *int64          `json:"base_bundle_id"`
	Revision     int64           `json:"revision"`
	State        string          `json:"state"`
	Title        string          `json:"title"`
	Payload      json.RawMessage `json:"payload"`
}

// SaveDraft allows incomplete DSL, but never changes active or publishes an
// event. Optimistic revision checking is performed by the database function.
func (r *Repository) SaveDraft(ctx context.Context, id, revision int64, title string, payload json.RawMessage, actor string) (int64, error) {
	if err := validateDraft(payload, actor); err != nil {
		return 0, err
	}
	var next int64
	err := r.DB.QueryRowContext(ctx, `SELECT public.routing_save_draft($1,$2,$3::jsonb,$4,$5)`, id, revision, string(payload), title, actor).Scan(&next)
	return next, err
}

func (r *Repository) CreateDraft(ctx context.Context, base *int64, payload json.RawMessage, actor string) (int64, error) {
	if err := validateDraft(payload, actor); err != nil {
		return 0, err
	}
	var id int64
	err := r.DB.QueryRowContext(ctx, `SELECT public.routing_create_draft($1,$2::jsonb,$3)`, base, string(payload), actor).Scan(&id)
	return id, err
}

func (r *Repository) Draft(ctx context.Context, id int64) (Draft, error) {
	var d Draft
	err := r.DB.QueryRowContext(ctx, `SELECT id,base_bundle_id,revision,state,title,draft_payload FROM public.routing_bundles WHERE id=$1 AND deleted_at IS NULL`, id).Scan(&d.ID, &d.BaseBundleID, &d.Revision, &d.State, &d.Title, &d.Payload)
	return d, err
}

type DraftSummary struct {
	VersionID        int64     `json:"-"`
	ValidationStatus string    `json:"validation_status,omitempty"`
	ValidationError  string    `json:"validation_error,omitempty"`
	ID               int64     `json:"id"`
	BaseBundleID     *int64    `json:"base_bundle_id"`
	Revision         int64     `json:"revision"`
	State            string    `json:"state"`
	Title            string    `json:"title"`
	UpdatedAt        time.Time `json:"updated_at"`
}

// Drafts lists editable drafts; published versions are listed separately.
func (r *Repository) Drafts(ctx context.Context, limit int) ([]DraftSummary, error) {
	if limit <= 0 || limit > 200 {
		limit = 50
	}
	rows, err := r.DB.QueryContext(ctx, `SELECT id,base_bundle_id,revision,state,title,updated_at
        FROM public.routing_bundles WHERE state='draft' AND deleted_at IS NULL
        ORDER BY updated_at DESC, id DESC LIMIT $1`, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	drafts := make([]DraftSummary, 0, limit)
	for rows.Next() {
		var d DraftSummary
		if err := rows.Scan(&d.ID, &d.BaseBundleID, &d.Revision, &d.State, &d.Title, &d.UpdatedAt); err != nil {
			return nil, err
		}
		drafts = append(drafts, d)
	}
	return drafts, rows.Err()
}

// PublishedVersions lists only current heads, never drafts or superseded
// versions referenced by historical requests.
func (r *Repository) PublishedVersions(ctx context.Context) ([]int64, error) {
	rows, err := r.DB.QueryContext(ctx, `SELECT active_version_id FROM public.routing_bundles WHERE active_version_id IS NOT NULL AND deleted_at IS NULL ORDER BY id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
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
func (r *Repository) Bundles(ctx context.Context, before int64, limit int) ([]DraftSummary, error) {
	if limit <= 0 || limit > 200 {
		limit = 50
	}
	rows, err := r.DB.QueryContext(ctx, `SELECT c.id,c.base_bundle_id,v.revision,v.state,v.title,v.updated_at,v.id
        FROM public.routing_bundles c JOIN public.routing_bundles v ON v.id=c.active_version_id
        WHERE c.deleted_at IS NULL AND ($1::bigint=0 OR c.id<$1) ORDER BY c.id DESC LIMIT $2`, before, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	items := make([]DraftSummary, 0, limit)
	for rows.Next() {
		var d DraftSummary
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
		return &DraftError{errors.New("actor is missing")}
	}
	var deleted int64
	if err := r.DB.QueryRowContext(ctx, `SELECT public.routing_delete_bundle($1,$2)`, id, actor).Scan(&deleted); err != nil {
		return err
	}
	if deleted == 0 {
		return sql.ErrNoRows
	}
	return nil
}

func decodeStrict(data []byte, destination any) error {
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.DisallowUnknownFields()
	if err := dec.Decode(destination); err != nil {
		return err
	}
	if err := dec.Decode(new(any)); err != io.EOF {
		return errors.New("trailing JSON data")
	}
	return nil
}

func jsonObject(raw json.RawMessage) string {
	if len(raw) == 0 {
		return "{}"
	}
	return string(raw)
}

func name(display, key string) string {
	if display != "" {
		return display
	}
	return key
}

// materialize writes normalized rows inside the publication transaction only.
func materialize(ctx context.Context, tx *sql.Tx, id, revision int64) error {
	if _, err := tx.ExecContext(ctx, `SELECT public.routing_lock_draft($1,$2)`, id, revision); err != nil {
		return err
	}
	var payload []byte
	if err := tx.QueryRowContext(ctx, `SELECT draft_payload FROM public.routing_bundles WHERE id=$1`, id).Scan(&payload); err != nil {
		return err
	}
	c, err := DecodeCatalog(payload)
	if err != nil {
		return err
	}
	if c.ID != 0 && c.ID != id {
		return &DraftError{errors.New("draft bundle identity mismatch")}
	}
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
		_, err = tx.ExecContext(ctx, `INSERT INTO public.routing_models(bundle_id,model_key,display_name,description,enabled,profile,context_window,max_output_tokens,capabilities,currency,meter_scheme,meter_scheme_version,rates,tiering) VALUES($1,$2,$3,$4,$5,$6::jsonb,$7,$8,$9::jsonb,$10,$11,$12,$13::jsonb,$14::jsonb)`, id, m.Key, name(m.DisplayName, m.Key), m.Description, m.Enabled, string(profile), m.ContextWindow, m.MaxOutputTokens, jsonObject(m.Capabilities), m.Pricing.Currency, m.Pricing.Scheme, m.Pricing.Version, string(rates), tiering)
		if err != nil {
			return fmt.Errorf("models.%s: %w", m.Key, err)
		}
	}
	for _, t := range c.Targets {
		protocol := string(t.Protocol)
		if protocol == "" {
			protocol = "auto"
		}
		var currency, scheme, version, rates, tiering any
		if p := t.ActualPricing; p != nil {
			currency, scheme, version = p.Currency, p.Scheme, p.Version
			data, err := json.Marshal(p.Rates)
			if err != nil {
				return err
			}
			rates = string(data)
			if p.Tiering != nil {
				data, err := json.Marshal(p.Tiering)
				if err != nil {
					return err
				}
				tiering = string(data)
			}
		}
		_, err := tx.ExecContext(ctx, `INSERT INTO public.routing_targets(bundle_id,target_key,model_key,platform,execution_template,capability_overrides,upstream_model,protocol,enabled,actual_currency,actual_meter_scheme,actual_meter_scheme_version,actual_rates,actual_tiering,verified,max_effort)
			VALUES($1,$2,$3,$4,$5,$6::jsonb,$7,$8,$9,$10,$11,$12,$13::jsonb,$14::jsonb,$15,$16)`, id, t.Key, t.Model, t.Platform, t.ExecutionTemplate, jsonObject(t.CapabilityOverrides), t.UpstreamModel, protocol, t.Enabled, currency, scheme, version, rates, tiering, t.Verified, t.MaxEffort)
		if err != nil {
			return fmt.Errorf("targets.%s: %w", t.Key, err)
		}
	}
	requests, err := json.Marshal(c.Requests)
	if err != nil {
		return err
	}
	if c.Contracts == nil {
		c.Contracts = []Contract{}
	}
	contracts, err := json.Marshal(c.Contracts)
	if err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, `SELECT public.routing_store_source($1,$2::jsonb,$3::jsonb,$4::jsonb)`, id, string(requests), string(contracts), jsonObject(c.PolicySnapshot)); err != nil {
		return err
	}
	return nil
}

// PublishedConfig reads the editable identity, revision and content in one MVCC snapshot.
func (r *Repository) PublishedConfig(ctx context.Context, id int64) (DraftSummary, Catalog, error) {
	var d DraftSummary
	var raw []byte
	err := r.DB.QueryRowContext(ctx, `SELECT c.id,c.base_bundle_id,b.revision,b.state,b.title,b.updated_at,`+catalogJSON+`
		FROM public.routing_bundles c JOIN public.routing_bundles b ON b.id=c.active_version_id
		WHERE c.id=$1 AND c.deleted_at IS NULL`, id).Scan(&d.ID, &d.BaseBundleID, &d.Revision, &d.State, &d.Title, &d.UpdatedAt, &raw)
	if err != nil {
		return d, Catalog{}, err
	}
	catalog, err := DecodeCatalog(raw)
	catalog.ID = id
	return d, catalog, err
}

// LoadPublished loads the exact execution version pinned by Bindings, never a moving head.
func (r *Repository) LoadPublished(ctx context.Context, id int64) (Catalog, error) {
	return readCatalog(r.DB.QueryRowContext(ctx, sourceQuery+` AND b.state='published' AND b.deleted_at IS NULL`, id))
}

func readCatalog(row *sql.Row) (Catalog, error) {
	var data []byte
	if err := row.Scan(&data); err != nil {
		return Catalog{}, err
	}
	return DecodeCatalog(data)
}

const sourceQuery = `SELECT ` + catalogJSON + ` FROM public.routing_bundles b WHERE b.id=$1`

const catalogJSON = `jsonb_build_object(
 'bundle_id',b.id,
 'models',COALESCE((SELECT jsonb_agg(jsonb_build_object('key',model_key,'display_name',display_name,'description',description,'enabled',enabled,'profile',profile,'context_window',context_window,'max_output_tokens',max_output_tokens,'capabilities',capabilities,'pricing',jsonb_build_object('currency',currency,'meter_scheme',meter_scheme,'meter_scheme_version',meter_scheme_version,'rates',rates,'tiering',tiering)) ORDER BY model_key) FROM public.routing_models WHERE bundle_id=b.id),'[]'::jsonb),
 'targets',COALESCE((SELECT jsonb_agg(jsonb_build_object('key',target_key,'model_key',model_key,'platform',platform,'execution_template',execution_template,'capability_overrides',capability_overrides,'upstream_model',upstream_model,'protocol',protocol,'enabled',enabled,'verified',verified,'max_effort',max_effort,'actual_pricing',CASE WHEN actual_currency IS NULL THEN NULL ELSE jsonb_build_object('currency',actual_currency,'meter_scheme',actual_meter_scheme,'meter_scheme_version',actual_meter_scheme_version,'rates',actual_rates,'tiering',actual_tiering) END) ORDER BY target_key) FROM public.routing_targets WHERE bundle_id=b.id),'[]'::jsonb),
 'requests',b.request_models,'contracts',b.capability_contracts,'policy_snapshot',b.policy_snapshot
)`
