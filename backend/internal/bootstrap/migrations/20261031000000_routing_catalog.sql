-- description: Install routing catalog, atomic publication and execution attempt journal.
-- atomic: true
-- PostgreSQL 14+. Runs after Ent creates public.groups; no business data is seeded.
BEGIN;
-- Retain key identity and quota counters for in-flight settlements. Ent creates
-- deleted_at before this migration; a tombstone must never become active again.
ALTER TABLE public.api_keys ADD CONSTRAINT api_keys_deleted_inactive
    CHECK (deleted_at IS NULL OR (status = 'disabled' AND key_encrypted IS NULL));

-- A group selects a published bundle; it cannot amend the compiled plan.
ALTER TABLE public.groups
    DROP COLUMN IF EXISTS platform,
    DROP COLUMN IF EXISTS model_routing,
    DROP COLUMN IF EXISTS dispatch_dsl,
    DROP COLUMN IF EXISTS model_policy,
    DROP COLUMN IF EXISTS account_type_model_policies;

-- Ent creates groups.priority before the system upgrades run. Move existing
-- group order once, then remove the source column in this transaction.
DO $$
BEGIN
    IF EXISTS (SELECT 1 FROM information_schema.columns
               WHERE table_schema = 'public' AND table_name = 'groups' AND column_name = 'sort_weight') THEN
        UPDATE public.groups SET priority = sort_weight WHERE priority IS DISTINCT FROM sort_weight;
        ALTER TABLE public.groups DROP COLUMN sort_weight;
    END IF;
END;
$$;
UPDATE public.groups
SET plugin_settings = plugin_settings #- '{openai,basispoints}'
WHERE plugin_settings #> '{openai,basispoints}' IS NOT NULL;
-- Routes control endpoints. Group policies only restrict tools; do not
-- translate retired switches into tool restrictions or pricing rules.
UPDATE public.groups
SET operation_policies = operation_policies - ARRAY['responses.image_generation', 'images.generate', 'images.edit']
WHERE operation_policies ?| ARRAY['responses.image_generation', 'images.generate', 'images.edit'];
-- Routing objects share public with the existing application tables.


CREATE TABLE public.routing_bundles (
    id bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    base_bundle_id bigint REFERENCES public.routing_bundles(id),
    -- Only a published configuration has a head. Its first immutable execution
    -- version is itself; later versions are private rows with no head.
    active_version_id bigint REFERENCES public.routing_bundles(id),
    CHECK (active_version_id IS NULL OR state = 'published'),
    state text NOT NULL DEFAULT 'draft'
        CHECK (state IN ('draft', 'published')),
    -- Draft edits need a CAS token but do not consume published revisions.
    draft_version bigint NOT NULL DEFAULT 1 CHECK (draft_version > 0),
    revision bigint NOT NULL DEFAULT 0 CHECK (revision >= 0 AND (state <> 'published' OR revision > 0)),
    title text NOT NULL CHECK (btrim(title) <> ''),
    draft_payload jsonb,
    schema_version integer NOT NULL DEFAULT 1 CHECK (schema_version = 1),
    compiler_version text,
    contract_requirements jsonb,
    source_digest text CHECK (source_digest ~ '^[0-9a-f]{64}$'),
    artifact_digest text CHECK (artifact_digest ~ '^[0-9a-f]{64}$'),
    compiled_artifact jsonb,
    request_models jsonb,
    capability_contracts jsonb,
    policy_snapshot jsonb,
    tool_policies jsonb NOT NULL DEFAULT '{}'::jsonb CHECK (jsonb_typeof(tool_policies) = 'object'),
    created_by text NOT NULL,
    updated_by text NOT NULL,
    created_at timestamptz NOT NULL DEFAULT now(),
    updated_at timestamptz NOT NULL DEFAULT now(),
    compiled_at timestamptz,
    published_at timestamptz,
    deleted_at timestamptz,
    CHECK (draft_payload IS NULL OR jsonb_typeof(draft_payload) = 'object'),
    CHECK (state <> 'draft' OR draft_payload IS NOT NULL),
    CHECK (state <> 'published' OR draft_payload IS NULL),
    CHECK (state <> 'published' OR
        (compiler_version IS NOT NULL AND btrim(compiler_version) <> '' AND
         source_digest IS NOT NULL AND artifact_digest IS NOT NULL AND
         compiled_artifact IS NOT NULL AND jsonb_typeof(compiled_artifact) = 'object' AND
         contract_requirements IS NOT NULL AND jsonb_typeof(contract_requirements) = 'object' AND
         compiled_at IS NOT NULL)),
    CHECK (state <> 'published' OR published_at IS NOT NULL)
    ,CHECK (state <> 'published' OR (request_models IS NOT NULL AND jsonb_typeof(request_models)='array' AND capability_contracts IS NOT NULL AND jsonb_typeof(capability_contracts)='array' AND policy_snapshot IS NOT NULL AND jsonb_typeof(policy_snapshot)='object'))
);
CREATE INDEX routing_bundles_state_created_idx ON public.routing_bundles(state, created_at);

-- Prices are columns of the model they belong to. There is deliberately no
-- stand-alone price table: a model registration without a complete rate card
-- cannot exist, and a rate card cannot be shared across models.
CREATE TABLE public.routing_models (
    bundle_id bigint NOT NULL REFERENCES public.routing_bundles(id),
    model_key text COLLATE "C" NOT NULL,
    display_name text NOT NULL,
    description text NOT NULL DEFAULT '',
    enabled boolean NOT NULL DEFAULT true,
    profile jsonb NOT NULL CHECK (jsonb_typeof(profile)='object'),
    context_window bigint CHECK (context_window > 0),
    max_output_tokens bigint CHECK (max_output_tokens > 0),
    capabilities jsonb NOT NULL DEFAULT '{}'::jsonb CHECK (jsonb_typeof(capabilities) = 'object'),
    currency text NOT NULL CHECK (currency ~ '^[A-Z]{3}$'),
    meter_scheme text NOT NULL CHECK (btrim(meter_scheme) <> ''),
    meter_scheme_version integer NOT NULL CHECK (meter_scheme_version > 0),
    -- Decimal strings, units, tiers and duplicate rate keys are compiler-validated.
    rates jsonb NOT NULL CHECK (CASE WHEN jsonb_typeof(rates) = 'array'
                                    THEN jsonb_array_length(rates) > 0 ELSE false END),
    tool_costs jsonb NOT NULL DEFAULT '{}'::jsonb CHECK (jsonb_typeof(tool_costs) = 'object'),
    tiering jsonb CHECK (tiering IS NULL OR jsonb_typeof(tiering) = 'object'),
    PRIMARY KEY (bundle_id, model_key),
    CHECK (model_key <> '' AND model_key = btrim(model_key) AND model_key = lower(model_key) AND length(model_key) <= 256)
);
-- Mutable group selection is outside immutable bundle content.
CREATE TABLE public.routing_group_bindings (
 group_id bigint PRIMARY KEY REFERENCES public.groups(id) ON DELETE RESTRICT,
 bundle_id bigint REFERENCES public.routing_bundles(id),
 revision bigint NOT NULL DEFAULT 1 CHECK (revision > 0),
 updated_by text NOT NULL,
 updated_at timestamptz NOT NULL DEFAULT now()
);
CREATE INDEX routing_group_bindings_bundle_idx ON public.routing_group_bindings(bundle_id);
-- A credential without a membership has no scheduling attributes.
ALTER TABLE public.accounts
    DROP COLUMN IF EXISTS priority,
    DROP COLUMN IF EXISTS scheduling_weight;

-- One group-local schedule per membership. Ent inserts only the two IDs.
ALTER TABLE public.account_groups
    ADD COLUMN pool_key text NOT NULL DEFAULT 'default' CHECK (pool_key COLLATE "C" ~ '^[a-z0-9][a-z0-9._-]{0,63}$'),
    ADD COLUMN priority integer NOT NULL DEFAULT 1000 CHECK (priority BETWEEN -99999 AND 99999);
CREATE INDEX account_groups_routing_idx ON public.account_groups(group_id, pool_key, priority DESC, account_id);
-- Normalized candidates and artifacts cannot be committed as editable drafts.
-- Publication changes the parent to published before this deferred check runs.
CREATE FUNCTION public.routing_check_committed_draft() RETURNS trigger
LANGUAGE plpgsql SECURITY DEFINER SET search_path = pg_catalog AS $$
DECLARE v_id bigint; b public.routing_bundles%ROWTYPE;
BEGIN
    IF TG_TABLE_NAME = 'routing_bundles' THEN v_id := NEW.id;
    ELSE v_id := NEW.bundle_id; END IF;
    SELECT * INTO b FROM public.routing_bundles WHERE id = v_id;
    IF FOUND AND b.state = 'draft' AND (
        b.compiled_artifact IS NOT NULL OR b.source_digest IS NOT NULL OR b.request_models IS NOT NULL OR
        EXISTS (SELECT 1 FROM public.routing_models WHERE bundle_id=v_id)
    ) THEN RAISE EXCEPTION 'draft publication must commit atomically' USING ERRCODE='23514'; END IF;
    RETURN NULL;
END;
$$;
DO $$
DECLARE t text;
BEGIN
    FOREACH t IN ARRAY ARRAY['bundles','models'] LOOP
        EXECUTE format('CREATE CONSTRAINT TRIGGER check_committed_draft AFTER INSERT OR UPDATE ON public.%I DEFERRABLE INITIALLY DEFERRED FOR EACH ROW EXECUTE FUNCTION public.routing_check_committed_draft()', 'routing_' || t);
    END LOOP;
END;
$$;
CREATE TABLE public.routing_outbox (
    event_id bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    operation_id uuid NOT NULL UNIQUE,
    bundle_id bigint REFERENCES public.routing_bundles(id),
    group_id bigint REFERENCES public.groups(id),
    event_kind text NOT NULL CHECK (event_kind IN ('published','bound')),
    generation bigint NOT NULL CHECK (generation > 0),
    source_digest text CHECK (source_digest ~ '^[0-9a-f]{64}$'),
    artifact_digest text CHECK (artifact_digest ~ '^[0-9a-f]{64}$'),
    created_at timestamptz NOT NULL DEFAULT now(),
    delivered_at timestamptz,
    delivery_attempts integer NOT NULL DEFAULT 0 CHECK (delivery_attempts >= 0),
    CHECK ((event_kind='published' AND bundle_id IS NOT NULL AND group_id IS NULL AND source_digest IS NOT NULL AND artifact_digest IS NOT NULL) OR (event_kind='bound' AND group_id IS NOT NULL))
);
CREATE INDEX routing_outbox_pending_idx ON public.routing_outbox(event_id) WHERE delivered_at IS NULL;

-- Notifications are invalidation hints, not authorization or a substitute for
-- the durable outbox. Never expose credentials, group IDs or account details.
CREATE FUNCTION public.routing_signal_change() RETURNS trigger
LANGUAGE plpgsql SET search_path = pg_catalog AS $$
BEGIN
    PERFORM pg_notify('airgate_routing_changed', '');
    RETURN NULL;
END;
$$;
REVOKE ALL ON FUNCTION public.routing_signal_change() FROM PUBLIC;
CREATE TRIGGER routing_release_notice AFTER INSERT ON public.routing_outbox
    FOR EACH STATEMENT EXECUTE FUNCTION public.routing_signal_change();
CREATE TRIGGER routing_membership_notice AFTER INSERT OR UPDATE OR DELETE ON public.account_groups
    FOR EACH STATEMENT EXECUTE FUNCTION public.routing_signal_change();
-- Exclude last_used_at, probe timestamps and other per-request telemetry.
CREATE TRIGGER routing_credential_notice AFTER UPDATE OF credentials, model_policy, state, state_until, max_concurrency, platform, type, deleted_at, account_proxy, proxy_slot ON public.accounts
    FOR EACH STATEMENT EXECUTE FUNCTION public.routing_signal_change();
CREATE TRIGGER routing_group_access_notice AFTER INSERT OR UPDATE OR DELETE ON public.user_allowed_groups
    FOR EACH STATEMENT EXECUTE FUNCTION public.routing_signal_change();
CREATE TRIGGER routing_group_policy_notice AFTER UPDATE OF is_exclusive, priority, operation_policies ON public.groups
    FOR EACH STATEMENT EXECUTE FUNCTION public.routing_signal_change();

-- The same parent lock serializes child writes and sealing.
CREATE FUNCTION public.routing_guard_bundle_content() RETURNS trigger
LANGUAGE plpgsql SECURITY DEFINER SET search_path = pg_catalog AS $$
DECLARE v_bundle bigint; v_state text;
BEGIN
    IF TG_OP = 'UPDATE' AND NEW.bundle_id IS DISTINCT FROM OLD.bundle_id THEN
        RAISE EXCEPTION 'bundle_id is immutable' USING ERRCODE = '23514';
    END IF;
    IF TG_OP = 'DELETE' THEN v_bundle := OLD.bundle_id;
    ELSE v_bundle := NEW.bundle_id; END IF;
    SELECT state INTO v_state FROM public.routing_bundles WHERE id = v_bundle FOR UPDATE;
    IF NOT FOUND THEN RAISE EXCEPTION 'bundle not found' USING ERRCODE = '23503'; END IF;
    IF v_state <> 'draft' THEN
        RAISE EXCEPTION 'bundle % is not writable in state %', v_bundle, v_state USING ERRCODE = '55000';
    END IF;
    IF TG_OP = 'DELETE' THEN RETURN OLD; ELSE RETURN NEW; END IF;
END;
$$;
DO $$
DECLARE t text;
BEGIN
    FOREACH t IN ARRAY ARRAY['models'] LOOP
        EXECUTE format('CREATE TRIGGER guard_bundle_content BEFORE INSERT OR UPDATE OR DELETE ON public.%I FOR EACH ROW EXECUTE FUNCTION public.routing_guard_bundle_content()', 'routing_' || t);
    END LOOP;
END;
$$;

-- No application role may directly write bundles or bindings.
CREATE FUNCTION public.routing_create_draft(p_base_bundle_id bigint, p_payload jsonb, p_title text, p_actor text)
RETURNS bigint LANGUAGE plpgsql SECURITY DEFINER SET search_path = pg_catalog AS $$
DECLARE result bigint;
BEGIN
    IF p_base_bundle_id IS NOT NULL AND NOT EXISTS (SELECT 1 FROM public.routing_bundles WHERE id=p_base_bundle_id AND active_version_id IS NOT NULL AND deleted_at IS NULL) THEN
        RAISE EXCEPTION 'source bundle must be published' USING ERRCODE='23514';
    END IF;
    IF p_actor IS NULL OR btrim(p_actor) = '' THEN
        RAISE EXCEPTION 'actor required' USING ERRCODE = '22023';
    END IF;
    INSERT INTO public.routing_bundles(base_bundle_id, draft_payload, title, created_by, updated_by)
        VALUES (p_base_bundle_id, p_payload, p_title, p_actor, p_actor) RETURNING id INTO result;
    RETURN result;
END;
$$;
CREATE FUNCTION public.routing_save_draft(p_bundle_id bigint, p_expected_draft_version bigint, p_payload jsonb, p_title text, p_actor text)
RETURNS bigint LANGUAGE plpgsql SECURITY DEFINER SET search_path = pg_catalog AS $$
DECLARE b public.routing_bundles%ROWTYPE;
BEGIN
    SELECT * INTO b FROM public.routing_bundles WHERE id = p_bundle_id FOR UPDATE;
    IF NOT FOUND THEN RAISE EXCEPTION 'bundle not found' USING ERRCODE = 'P0002'; END IF;
    IF b.deleted_at IS NOT NULL OR b.state <> 'draft' THEN RAISE EXCEPTION 'bundle is not a draft' USING ERRCODE = '55000'; END IF;
    IF b.draft_version IS DISTINCT FROM p_expected_draft_version THEN
        RAISE EXCEPTION 'draft version conflict' USING ERRCODE = '40001';
    END IF;
    IF p_actor IS NULL OR btrim(p_actor) = '' THEN
        RAISE EXCEPTION 'actor required' USING ERRCODE = '22023';
    END IF;
    -- Check the locked edit version even on a no-op.
    IF b.title = p_title AND b.draft_payload = p_payload THEN
        RETURN b.draft_version;
    END IF;
    UPDATE public.routing_bundles SET draft_payload = p_payload, title = p_title,
        draft_version = b.draft_version + 1, updated_by = p_actor, updated_at = clock_timestamp()
    WHERE id = p_bundle_id RETURNING draft_version INTO b.draft_version;
    RETURN b.draft_version;
END;
$$;
CREATE FUNCTION public.routing_delete_bundle(p_bundle_id bigint, p_actor text)
RETURNS bigint LANGUAGE plpgsql SECURITY DEFINER SET search_path = pg_catalog AS $$
DECLARE b public.routing_bundles%ROWTYPE;
BEGIN
    IF p_actor IS NULL OR btrim(p_actor) = '' THEN
        RAISE EXCEPTION 'actor required' USING ERRCODE = '22023';
    END IF;
    SELECT * INTO b FROM public.routing_bundles WHERE id = p_bundle_id FOR UPDATE;
    IF NOT FOUND OR (b.state='published' AND b.active_version_id IS NULL) THEN RAISE EXCEPTION 'configuration not found' USING ERRCODE = 'P0002'; END IF;
    IF EXISTS (SELECT 1 FROM public.routing_group_bindings WHERE bundle_id=p_bundle_id) THEN
        RAISE EXCEPTION 'configuration is in use; unbind groups before deleting' USING ERRCODE='55000';
    END IF;
    -- Retain immutable content for in-flight requests, billing and provenance.
    UPDATE public.routing_bundles SET deleted_at=COALESCE(deleted_at,clock_timestamp()),
        updated_by=p_actor,updated_at=clock_timestamp() WHERE id=p_bundle_id;
    RETURN p_bundle_id;
END;
$$;
CREATE FUNCTION public.routing_lock_draft(p_bundle_id bigint, p_expected_draft_version bigint) RETURNS void
LANGUAGE plpgsql SECURITY DEFINER SET search_path = pg_catalog AS $$
DECLARE b public.routing_bundles%ROWTYPE;
BEGIN
    SELECT * INTO b FROM public.routing_bundles WHERE id = p_bundle_id FOR UPDATE;
    IF NOT FOUND THEN RAISE EXCEPTION 'bundle not found' USING ERRCODE = 'P0002'; END IF;
    IF b.deleted_at IS NOT NULL OR b.state <> 'draft' THEN RAISE EXCEPTION 'bundle is not a draft' USING ERRCODE = '55000'; END IF;
    IF b.draft_version IS DISTINCT FROM p_expected_draft_version THEN
        RAISE EXCEPTION 'draft version conflict' USING ERRCODE = '40001';
    END IF;
END;
$$;
CREATE FUNCTION public.routing_store_artifact(
    p_bundle_id bigint, p_compiler_version text, p_source_digest text,
    p_artifact_digest text, p_requirements jsonb, p_artifact jsonb
) RETURNS void LANGUAGE plpgsql SECURITY DEFINER SET search_path = pg_catalog AS $$
DECLARE s text;
BEGIN
    SELECT state INTO s FROM public.routing_bundles WHERE id = p_bundle_id AND deleted_at IS NULL FOR UPDATE;
    IF NOT FOUND THEN RAISE EXCEPTION 'bundle not found' USING ERRCODE = 'P0002'; END IF;
    IF s <> 'draft' THEN RAISE EXCEPTION 'bundle is not a draft' USING ERRCODE = '55000'; END IF;
    -- Trusted compiler validates DSL and decimal pricing data; SQL does not compile them.
    UPDATE public.routing_bundles SET compiler_version = p_compiler_version,
        source_digest = p_source_digest, artifact_digest = p_artifact_digest,
        contract_requirements = p_requirements, compiled_artifact = p_artifact,
        compiled_at = clock_timestamp(), updated_at = clock_timestamp() WHERE id = p_bundle_id;
END;
$$;
CREATE FUNCTION public.routing_store_source(p_bundle_id bigint,p_requests jsonb,p_contracts jsonb,p_policy jsonb,p_tools jsonb)
RETURNS void LANGUAGE plpgsql SECURITY DEFINER SET search_path=pg_catalog AS $$
BEGIN
 UPDATE public.routing_bundles SET request_models=p_requests,capability_contracts=p_contracts,policy_snapshot=p_policy,tool_policies=p_tools WHERE id=p_bundle_id AND state='draft' AND deleted_at IS NULL;
 IF NOT FOUND THEN RAISE EXCEPTION 'editable draft not found' USING ERRCODE='55000'; END IF;
END;
$$;
-- Keep the stable configuration and its bindings intact. The new candidate
-- exists only inside the transaction which compiles and publishes it.
CREATE FUNCTION public.routing_stage_replacement(p_id bigint,p_revision bigint,p_payload jsonb,p_title text,p_actor text)
RETURNS bigint LANGUAGE plpgsql SECURITY DEFINER SET search_path=pg_catalog AS $$
DECLARE current_id bigint; candidate bigint;
BEGIN
 IF p_actor IS NULL OR btrim(p_actor)='' THEN RAISE EXCEPTION 'actor required' USING ERRCODE='22023'; END IF;
 SELECT active_version_id INTO current_id FROM public.routing_bundles
 WHERE id=p_id AND deleted_at IS NULL AND active_version_id IS NOT NULL FOR NO KEY UPDATE;
 IF NOT FOUND THEN RAISE EXCEPTION 'published configuration not found' USING ERRCODE='P0002'; END IF;
 IF NOT EXISTS (SELECT 1 FROM public.routing_bundles WHERE id=current_id AND revision=p_revision) THEN
  RAISE EXCEPTION 'configuration revision conflict; reload before saving' USING ERRCODE='40001';
 END IF;
 INSERT INTO public.routing_bundles(base_bundle_id,revision,draft_payload,title,created_by,updated_by)
 VALUES(p_id,p_revision,p_payload,p_title,p_actor,p_actor) RETURNING id INTO candidate;
 RETURN candidate;
END;
$$;
CREATE FUNCTION public.routing_publish_bundle(p_bundle_id bigint, p_operation_id uuid, p_replace_id bigint DEFAULT NULL)
RETURNS bigint LANGUAGE plpgsql SECURITY DEFINER SET search_path=pg_catalog AS $$
DECLARE b public.routing_bundles%ROWTYPE; e public.routing_outbox%ROWTYPE;
BEGIN
 SELECT * INTO b FROM public.routing_bundles WHERE id=p_bundle_id FOR UPDATE;
 IF NOT FOUND THEN RAISE EXCEPTION 'bundle not found' USING ERRCODE='P0002'; END IF;
 SELECT * INTO e FROM public.routing_outbox WHERE operation_id=p_operation_id;
 IF FOUND THEN
  IF e.bundle_id <> p_bundle_id OR e.event_kind <> 'published' THEN RAISE EXCEPTION 'operation reused' USING ERRCODE='23505'; END IF;
  RETURN e.event_id;
 END IF;
 IF b.deleted_at IS NOT NULL OR b.state <> 'draft' OR b.compiled_artifact IS NULL OR b.request_models IS NULL THEN RAISE EXCEPTION 'draft is not compiled' USING ERRCODE='55000'; END IF;
 UPDATE public.routing_bundles SET state='published',revision=b.revision+1,draft_payload=NULL,published_at=clock_timestamp(),updated_at=clock_timestamp(),
  active_version_id=CASE WHEN p_replace_id IS NULL THEN p_bundle_id END WHERE id=p_bundle_id
  RETURNING revision INTO b.revision;
 IF p_replace_id IS NOT NULL THEN
  UPDATE public.routing_bundles AS root SET active_version_id=p_bundle_id,updated_by=b.updated_by,updated_at=clock_timestamp()
  FROM public.routing_bundles AS previous WHERE root.id=p_replace_id AND root.deleted_at IS NULL
   AND root.id=b.base_bundle_id AND previous.id=root.active_version_id AND previous.revision=b.revision-1;
  IF NOT FOUND THEN RAISE EXCEPTION 'configuration revision conflict' USING ERRCODE='40001'; END IF;
 END IF;
 INSERT INTO public.routing_outbox(operation_id,bundle_id,event_kind,generation,source_digest,artifact_digest)
 VALUES(p_operation_id,p_bundle_id,'published',b.revision,b.source_digest,b.artifact_digest) RETURNING event_id INTO e.event_id;
 RETURN e.event_id;
END;
$$;
CREATE FUNCTION public.routing_bind_group(p_group_id bigint,p_bundle_id bigint,p_revision bigint,p_actor text)
RETURNS bigint LANGUAGE plpgsql SECURITY DEFINER SET search_path=pg_catalog AS $$
DECLARE b public.routing_bundles%ROWTYPE; current_revision bigint;
BEGIN
 IF p_actor IS NULL OR btrim(p_actor)='' THEN RAISE EXCEPTION 'actor required' USING ERRCODE='22023'; END IF;
 PERFORM 1 FROM public.groups WHERE id=p_group_id FOR UPDATE;
 IF NOT FOUND THEN RAISE EXCEPTION 'group not found' USING ERRCODE='P0002'; END IF;
 IF p_bundle_id IS NOT NULL THEN
  SELECT * INTO b FROM public.routing_bundles WHERE id=p_bundle_id FOR SHARE;
  IF NOT FOUND OR b.deleted_at IS NOT NULL OR b.active_version_id IS NULL THEN RAISE EXCEPTION 'only published bundles can be bound' USING ERRCODE='23514'; END IF;
  SELECT * INTO STRICT b FROM public.routing_bundles WHERE id=b.active_version_id;
 END IF;
 SELECT revision INTO current_revision FROM public.routing_group_bindings WHERE group_id=p_group_id FOR UPDATE;
 IF COALESCE(current_revision,0) <> p_revision THEN RAISE EXCEPTION 'binding revision conflict' USING ERRCODE='40001'; END IF;
 INSERT INTO public.routing_group_bindings(group_id,bundle_id,revision,updated_by) VALUES(p_group_id,p_bundle_id,p_revision+1,p_actor)
 ON CONFLICT(group_id) DO UPDATE SET bundle_id=EXCLUDED.bundle_id,revision=EXCLUDED.revision,updated_by=p_actor,updated_at=clock_timestamp();
 INSERT INTO public.routing_outbox(operation_id,bundle_id,group_id,event_kind,generation,source_digest,artifact_digest)
 VALUES(gen_random_uuid(),p_bundle_id,p_group_id,'bound',p_revision+1,b.source_digest,b.artifact_digest);
 RETURN p_revision+1;
END;
$$;
-- Durable receipts outlive the operational journal. Ordinary requests reuse
-- the unique billing_event_id index. Only replayable task IDs get a separate
-- fence: even a task which never produced a usage row cannot be sent twice.
ALTER TABLE public.usage_logs
    ADD COLUMN routing_receipt bytea CHECK (octet_length(routing_receipt) = 32),
    ADD COLUMN routing_extra_costs jsonb CHECK (jsonb_typeof(routing_extra_costs) = 'object');
CREATE TABLE public.routing_task_receipts (
    request_id text PRIMARY KEY CHECK (request_id ~ '^task:[1-9][0-9]*$'),
    receipt bytea NOT NULL CHECK (octet_length(receipt) = 32)
);

-- Crash-durable working data, not permanent billing history.
CREATE TABLE public.routing_execution_requests (
    request_id text PRIMARY KEY,
    bundle_id bigint NOT NULL REFERENCES public.routing_bundles(id),
    identity jsonb NOT NULL CHECK (jsonb_typeof(identity) = 'object'),
    state text NOT NULL DEFAULT 'started'
        CHECK (state IN ('started', 'settled', 'not_executed', 'pending_reconciliation')),
    settlement jsonb,
    -- A known amount that could not be posted is not a debit or an adjustment.
    pending_debit numeric(20,8) CHECK (pending_debit IS NULL OR
        (pending_debit >= 0 AND state = 'pending_reconciliation' AND settlement IS NULL)),
    completion_digest bytea CHECK (octet_length(completion_digest) = 32),
    failure text,
    created_at timestamptz NOT NULL DEFAULT now(),
    completed_at timestamptz,
    expires_at timestamptz,
    CHECK ((state = 'started') = (completed_at IS NULL)),
    CHECK ((state IN ('settled','not_executed')) = (expires_at IS NOT NULL)),
    CHECK (expires_at IS NULL OR expires_at > completed_at),
    CHECK (state <> 'settled' OR settlement IS NOT NULL),
    CHECK (state = 'started' OR completion_digest IS NOT NULL)
);
CREATE INDEX routing_execution_expiry_idx ON public.routing_execution_requests(expires_at,request_id)
    WHERE expires_at IS NOT NULL;

-- Run after winning the root PK, including when INSERT waited for a pruning
-- transaction. The trigger sees the durable receipt, not a stale preflight.
CREATE FUNCTION public.routing_check_execution_receipt() RETURNS trigger
LANGUAGE plpgsql SET search_path = pg_catalog AS $$
BEGIN
    IF EXISTS (SELECT 1 FROM public.usage_logs WHERE billing_event_id='routing:' || NEW.request_id)
       OR (NEW.request_id LIKE 'task:%' AND EXISTS (
           SELECT 1 FROM public.routing_task_receipts WHERE request_id=NEW.request_id)) THEN
        RAISE EXCEPTION 'execution already finalized' USING ERRCODE = 'AG001';
    END IF;
    RETURN NEW;
END;
$$;
CREATE TRIGGER routing_check_execution_receipt AFTER INSERT ON public.routing_execution_requests
    FOR EACH ROW EXECUTE FUNCTION public.routing_check_execution_receipt();
REVOKE ALL ON FUNCTION public.routing_check_execution_receipt() FROM PUBLIC;
CREATE INDEX routing_execution_requests_pending_idx ON public.routing_execution_requests(created_at, request_id)
    WHERE state IN ('started', 'pending_reconciliation');
CREATE TABLE public.routing_execution_attempts (
    attempt_id text PRIMARY KEY,
    request_id text NOT NULL REFERENCES public.routing_execution_requests(request_id) ON DELETE CASCADE,
    bundle_id bigint NOT NULL REFERENCES public.routing_bundles(id),
    route_id text NOT NULL CHECK (length(route_id) BETWEEN 1 AND 128),
    identity jsonb NOT NULL CHECK (jsonb_typeof(identity) = 'object'),
    state text NOT NULL DEFAULT 'started'
        CHECK (state IN ('started', 'priced', 'not_executed', 'pending_reconciliation')),
    outcome jsonb,
    base_cost jsonb,
    failure text,
    completion_digest bytea CHECK (octet_length(completion_digest) = 32),
    created_at timestamptz NOT NULL DEFAULT now(),
    completed_at timestamptz,
    CHECK ((state = 'started') = (completed_at IS NULL)),
    CHECK (state <> 'priced' OR base_cost IS NOT NULL),
    CHECK (state = 'started' OR completion_digest IS NOT NULL)
);
CREATE INDEX routing_execution_attempts_request_idx ON public.routing_execution_attempts(request_id, created_at);
CREATE INDEX routing_execution_attempts_reconciliation_idx ON public.routing_execution_attempts(created_at, attempt_id)
    WHERE state IN ('started', 'pending_reconciliation');

CREATE TABLE public.routing_adjustments (
    operation_id uuid PRIMARY KEY,
    request_id text NOT NULL UNIQUE,
    bundle_id bigint NOT NULL REFERENCES public.routing_bundles(id),
    identity jsonb NOT NULL CHECK (jsonb_typeof(identity) = 'object'),
    final_settlement jsonb NOT NULL CHECK (jsonb_typeof(final_settlement) = 'object'),
    actor text NOT NULL CHECK (length(btrim(actor)) BETWEEN 1 AND 128),
    reason text NOT NULL CHECK (length(btrim(reason)) BETWEEN 1 AND 1024),
    corrected_base numeric(24,12) NOT NULL CHECK (corrected_base >= 0),
    user_delta numeric(20,8) NOT NULL,
    key_delta numeric(20,8) NOT NULL,
    original_settlement jsonb NOT NULL CHECK (original_settlement @> '{"provisional":true}'),
    applied_at timestamptz NOT NULL DEFAULT now()
);
-- An operation and its original posting remain immutable even after the root
-- has been finalized. The runtime role must not own or truncate this table.
CREATE FUNCTION public.routing_guard_adjustment() RETURNS trigger
LANGUAGE plpgsql SET search_path = pg_catalog AS $$
BEGIN
    RAISE EXCEPTION 'settlement audit is append-only';
END;
$$;
CREATE TRIGGER routing_adjustment_immutable BEFORE UPDATE OR DELETE ON public.routing_adjustments
    FOR EACH STATEMENT EXECUTE FUNCTION public.routing_guard_adjustment();
CREATE TRIGGER routing_task_receipt_immutable BEFORE UPDATE OR DELETE ON public.routing_task_receipts
    FOR EACH STATEMENT EXECUTE FUNCTION public.routing_guard_adjustment();
REVOKE ALL ON FUNCTION public.routing_guard_adjustment() FROM PUBLIC;
REVOKE ALL ON TABLE public.routing_adjustments, public.routing_task_receipts FROM PUBLIC;

-- Grant only reviewed per-role privileges; never app ownership/TRUNCATE/DDL.
REVOKE ALL ON TABLE public.routing_bundles, public.routing_models, public.routing_group_bindings, public.routing_outbox, public.routing_execution_requests, public.routing_execution_attempts FROM PUBLIC;
REVOKE ALL ON SEQUENCE public.routing_bundles_id_seq, public.routing_outbox_event_id_seq FROM PUBLIC;
REVOKE ALL ON FUNCTION public.routing_check_committed_draft(),
    public.routing_guard_bundle_content(),
    public.routing_create_draft(bigint, jsonb, text, text),
    public.routing_save_draft(bigint, bigint, jsonb, text, text),
    public.routing_delete_bundle(bigint, text),
    public.routing_lock_draft(bigint, bigint),
    public.routing_store_artifact(bigint, text, text, text, jsonb, jsonb),
    public.routing_store_source(bigint,jsonb,jsonb,jsonb,jsonb),
    public.routing_stage_replacement(bigint,bigint,jsonb,text,text),
    public.routing_publish_bundle(bigint, uuid, bigint), public.routing_bind_group(bigint, bigint, bigint, text) FROM PUBLIC;
COMMENT ON TABLE public.routing_models IS 'A model owns its price: currency, meter scheme, rates and tiering are non-null columns of the same row.';
COMMENT ON TABLE public.routing_outbox IS 'Transactional release log, idempotency record and at-least-once notification source.';
COMMENT ON TABLE public.routing_execution_requests IS 'Temporary execution journal. Unfinished or pending requests never expire.';
COMMENT ON TABLE public.routing_execution_attempts IS 'Temporary execution detail. Pruned with the finalized root, never independently.';
COMMENT ON COLUMN public.routing_bundles.draft_payload IS 'Editable draft input, cleared atomically on publication.';
COMMENT ON COLUMN public.routing_models.rates IS 'Structured rate array with decimal strings; validated and compiled by Core pricing.';
COMMIT;
