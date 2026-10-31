package routingbundle

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io"

	"github.com/lib/pq"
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
	var object map[string]json.RawMessage
	if err := json.Unmarshal(payload, &object); err != nil || object == nil {
		return &DraftError{errors.New("draft payload must be a JSON object")}
	}
	return nil
}

type Draft struct {
	ID           int64           `json:"id"`
	BaseBundleID *int64          `json:"base_bundle_id"`
	Revision     int64           `json:"revision"`
	State        string          `json:"state"`
	Title        string          `json:"title"`
	Payload      json.RawMessage `json:"payload"`
}

type Active struct {
	BundleID   int64 `json:"bundle_id"`
	Generation int64 `json:"generation"`
}

func (r *Repository) Active(ctx context.Context) (Active, error) {
	var a Active
	err := r.DB.QueryRowContext(ctx, `SELECT COALESCE(bundle_id,0),generation FROM routing.active WHERE singleton`).Scan(&a.BundleID, &a.Generation)
	return a, err
}

// SaveDraft allows incomplete DSL, but never changes active or publishes an
// event. Optimistic revision checking is performed by the database function.
func (r *Repository) SaveDraft(ctx context.Context, id, revision int64, title string, payload json.RawMessage, actor string) (int64, error) {
	if err := validateDraft(payload, actor); err != nil {
		return 0, err
	}
	var next int64
	err := r.DB.QueryRowContext(ctx, `SELECT routing.save_draft($1,$2,$3::jsonb,$4,$5)`, id, revision, string(payload), title, actor).Scan(&next)
	return next, err
}

func (r *Repository) CreateDraft(ctx context.Context, base *int64, payload json.RawMessage, actor string) (int64, error) {
	if err := validateDraft(payload, actor); err != nil {
		return 0, err
	}
	var id int64
	err := r.DB.QueryRowContext(ctx, `SELECT routing.create_draft($1,$2::jsonb,$3)`, base, string(payload), actor).Scan(&id)
	return id, err
}

func (r *Repository) Draft(ctx context.Context, id int64) (Draft, error) {
	var d Draft
	err := r.DB.QueryRowContext(ctx, `SELECT id,base_bundle_id,revision,state,title,draft_payload FROM routing.bundles WHERE id=$1`, id).Scan(&d.ID, &d.BaseBundleID, &d.Revision, &d.State, &d.Title, &d.Payload)
	return d, err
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

func enabled(value *bool) bool { return value == nil || *value }
func name(display, key string) string {
	if display != "" {
		return display
	}
	return key
}

// Build materializes and seals in one transaction. Any bad reference, malformed
// DSL or failed insert rolls back begin_build and leaves the editable draft.
// It does not compile or activate; Prepare validates the frozen normalized data.
func (r *Repository) Build(ctx context.Context, id, revision int64) (err error) {
	tx, err := r.DB.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if _, err := tx.ExecContext(ctx, `SELECT routing.begin_build($1,$2)`, id, revision); err != nil {
		return err
	}
	var payload []byte
	if err := tx.QueryRowContext(ctx, `SELECT draft_payload FROM routing.bundles WHERE id=$1`, id).Scan(&payload); err != nil {
		return err
	}
	var c Catalog
	if err := decodeStrict(payload, &c); err != nil {
		return &DraftError{fmt.Errorf("draft: %w", err)}
	}
	if c.ID != 0 && c.ID != id {
		return &DraftError{errors.New("draft bundle identity mismatch")}
	}
	for _, p := range c.Prices {
		rates, err := json.Marshal(p.Rates)
		if err != nil {
			return err
		}
		var tiering any
		if p.Tiering != nil {
			data, err := json.Marshal(p.Tiering)
			if err != nil {
				return err
			}
			tiering = string(data)
		}
		_, err = tx.ExecContext(ctx, `INSERT INTO routing.prices(bundle_id,price_key,display_name,enabled,currency,meter_scheme,meter_scheme_version,rates,tiering) VALUES($1,$2,$3,$4,$5,$6,$7,$8::jsonb,$9::jsonb)`, id, p.Key, name(p.DisplayName, p.Key), enabled(p.Enabled), p.Currency, p.Scheme, p.Version, string(rates), tiering)
		if err != nil {
			return fmt.Errorf("prices.%s: %w", p.Key, err)
		}
	}
	for _, m := range c.Models {
		_, err := tx.ExecContext(ctx, `INSERT INTO routing.models(bundle_id,model_key,display_name,description,enabled,requestable,context_window,max_output_tokens,capabilities,charge_price_key) VALUES($1,$2,$3,$4,$5,$6,$7,$8,$9::jsonb,NULLIF($10,''))`, id, m.Key, name(m.DisplayName, m.Key), m.Description, m.Enabled, m.Requestable, m.ContextWindow, m.MaxOutputTokens, jsonObject(m.Capabilities), m.ChargePrice)
		if err != nil {
			return fmt.Errorf("models.%s: %w", m.Key, err)
		}
	}
	for _, ch := range c.Channels {
		protocols := make([]string, len(ch.AllowedProtocols))
		for i, p := range ch.AllowedProtocols {
			protocols[i] = string(p)
		}
		if ch.AllowedProtocols == nil {
			protocols = nil
		}
		_, err := tx.ExecContext(ctx, `INSERT INTO routing.channels(bundle_id,channel_key,display_name,enabled,platform,account_selector,endpoint_config,allowed_protocols,capability_overrides) VALUES($1,$2,$3,$4,$5,$6::jsonb,$7::jsonb,$8,$9::jsonb)`, id, ch.Key, name(ch.DisplayName, ch.Key), ch.Enabled, ch.Platform, jsonObject(ch.AccountSelector), jsonObject(ch.EndpointConfig), pq.Array(protocols), jsonObject(ch.CapabilityOverrides))
		if err != nil {
			return fmt.Errorf("channels.%s: %w", ch.Key, err)
		}
	}
	for _, t := range c.Targets {
		protocol := string(t.Protocol)
		if protocol == "" {
			protocol = "auto"
		}
		_, err := tx.ExecContext(ctx, `INSERT INTO routing.targets(bundle_id,target_key,model_key,channel_key,upstream_model,protocol,actual_price_key,enabled) VALUES($1,$2,$3,$4,$5,$6,$7,$8)`, id, t.Key, t.Model, t.Channel, t.UpstreamModel, protocol, t.ActualPrice, t.Enabled)
		if err != nil {
			return fmt.Errorf("targets.%s: %w", t.Key, err)
		}
	}
	for _, g := range c.Groups {
		authorization, err := json.Marshal(struct {
			Targets []string `json:"target_keys"`
		}{g.AuthorizedTargets})
		if err != nil {
			return err
		}
		if len(g.Authorization) > 0 {
			authorization = g.Authorization
		}
		_, err = tx.ExecContext(ctx, `INSERT INTO routing.group_routes(bundle_id,group_id,enabled,dsl,authorization,policy_snapshot) VALUES($1,$2,$3,$4::jsonb,$5::jsonb,$6::jsonb)`, id, g.ID, enabled(g.Enabled), string(g.DSL), string(authorization), jsonObject(g.PolicySnapshot))
		if err != nil {
			return fmt.Errorf("groups.%d: %w", g.ID, err)
		}
	}
	if _, err := tx.ExecContext(ctx, `SELECT routing.seal_bundle($1)`, id); err != nil {
		return err
	}
	return tx.Commit()
}

// LoadSource reads one MVCC statement, including disabled records, in stable key
// order. Hashes therefore cover all normalized configuration, not just routes
// that happen to be reachable. Never read draft_payload as runtime configuration.
func (r *Repository) LoadSource(ctx context.Context, id int64) (Catalog, string, error) {
	var data []byte
	var state string
	err := r.DB.QueryRowContext(ctx, sourceQuery, id).Scan(&state, &data)
	if err != nil {
		return Catalog{}, "", err
	}
	var c Catalog
	if err := decodeStrict(data, &c); err != nil {
		return Catalog{}, "", fmt.Errorf("catalog: %w", err)
	}
	return c, state, nil
}

const sourceQuery = `SELECT b.state,jsonb_build_object(
 'bundle_id',b.id,
 'prices',COALESCE((SELECT jsonb_agg(jsonb_build_object('key',price_key,'display_name',display_name,'enabled',enabled,'currency',currency,'meter_scheme',meter_scheme,'meter_scheme_version',meter_scheme_version,'rates',rates,'tiering',tiering) ORDER BY price_key) FROM routing.prices WHERE bundle_id=b.id),'[]'::jsonb),
 'models',COALESCE((SELECT jsonb_agg(jsonb_build_object('key',model_key,'display_name',display_name,'description',description,'enabled',enabled,'requestable',requestable,'context_window',context_window,'max_output_tokens',max_output_tokens,'capabilities',capabilities,'charge_price_key',COALESCE(charge_price_key,'')) ORDER BY model_key) FROM routing.models WHERE bundle_id=b.id),'[]'::jsonb),
 'channels',COALESCE((SELECT jsonb_agg(jsonb_build_object('key',channel_key,'display_name',display_name,'enabled',enabled,'platform',platform,'account_selector',account_selector,'endpoint_config',endpoint_config,'allowed_protocols',allowed_protocols,'capability_overrides',capability_overrides) ORDER BY channel_key) FROM routing.channels WHERE bundle_id=b.id),'[]'::jsonb),
 'targets',COALESCE((SELECT jsonb_agg(jsonb_build_object('key',target_key,'model_key',model_key,'channel_key',channel_key,'upstream_model',upstream_model,'protocol',protocol,'actual_price_key',actual_price_key,'enabled',enabled) ORDER BY target_key) FROM routing.targets WHERE bundle_id=b.id),'[]'::jsonb),
 'groups',COALESCE((SELECT jsonb_agg(jsonb_build_object('group_id',group_id,'enabled',enabled,'dsl',dsl,'authorization',authorization,'authorized_targets',authorization->'target_keys','policy_snapshot',policy_snapshot) ORDER BY group_id) FROM routing.group_routes WHERE bundle_id=b.id),'[]'::jsonb)
) FROM routing.bundles b WHERE b.id=$1`
