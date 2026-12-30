-- pbx-voicemail task 2.3 (design D11, D12, D13): tenant data keys, the
-- spool-to-store hand-off journal, and the four D-101 flag-gated
-- cross-tenant read functions.
--
-- Provisional number 0037 renumbered to 0044 per D-100: 0040_endpoint_nat
-- is already applied on develop and staging (golang-migrate skips versions
-- below the current one), and 0041-0043 are reserved for
-- self-signup-google.
--
-- Both tables are FORCE RLS on app.tenant_id with grants to atsapbx_app
-- only: the engine role (asterisk_engine) reads none of them.

CREATE TABLE IF NOT EXISTS tenant_storage_keys (
    tenant_id UUID NOT NULL REFERENCES tenants(id) ON DELETE CASCADE,
    version INT NOT NULL,
    kek_id TEXT NOT NULL,
    wrapped_key BYTEA NOT NULL,
    created_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    retired_at TIMESTAMPTZ,
    PRIMARY KEY (tenant_id, version),
    CONSTRAINT tenant_storage_keys_version_check CHECK (version >= 1),
    CONSTRAINT tenant_storage_keys_kek_id_check CHECK (kek_id <> ''),
    CONSTRAINT tenant_storage_keys_wrapped_key_check CHECK (octet_length(wrapped_key) > 0)
);

-- At most one active (unretired) data key version per tenant.
CREATE UNIQUE INDEX IF NOT EXISTS tenant_storage_keys_one_active
    ON tenant_storage_keys (tenant_id)
    WHERE retired_at IS NULL;

ALTER TABLE tenant_storage_keys ENABLE ROW LEVEL SECURITY;
ALTER TABLE tenant_storage_keys FORCE ROW LEVEL SECURITY;
CREATE POLICY tenant_isolation_tenant_storage_keys ON tenant_storage_keys
    USING (tenant_id = (NULLIF(current_setting('app.tenant_id', true), ''))::uuid)
    WITH CHECK (tenant_id = (NULLIF(current_setting('app.tenant_id', true), ''))::uuid);
GRANT SELECT, INSERT, UPDATE, DELETE ON tenant_storage_keys TO atsapbx_app;

-- Hand-off journal from Asterisk spool to the encrypted recording store
-- (design D12). meta holds ids only (mailbox, message, caller metadata).
CREATE TABLE IF NOT EXISTS recording_handoffs (
    tenant_id UUID NOT NULL REFERENCES tenants(id) ON DELETE CASCADE,
    id UUID NOT NULL,
    purpose VARCHAR(32) NOT NULL,
    spool_name TEXT NOT NULL,
    storage_key TEXT NOT NULL,
    store_ref TEXT NOT NULL,
    meta JSONB NOT NULL DEFAULT '{}'::jsonb,
    state VARCHAR(16) NOT NULL,
    duration_ms INT NOT NULL DEFAULT 0,
    attempts INT NOT NULL DEFAULT 0,
    next_attempt_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    last_error TEXT NOT NULL DEFAULT '',
    created_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    updated_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    PRIMARY KEY (tenant_id, id),
    CONSTRAINT recording_handoffs_spool_key UNIQUE (spool_name),
    CONSTRAINT recording_handoffs_storage_key UNIQUE (tenant_id, storage_key),
    CONSTRAINT recording_handoffs_purpose_check CHECK (purpose <> ''),
    CONSTRAINT recording_handoffs_spool_check CHECK (spool_name <> ''),
    CONSTRAINT recording_handoffs_key_check CHECK (storage_key <> ''),
    CONSTRAINT recording_handoffs_store_ref_check CHECK (store_ref <> ''),
    CONSTRAINT recording_handoffs_state_check CHECK (state IN ('recording', 'finished', 'uploaded', 'committed')),
    CONSTRAINT recording_handoffs_duration_check CHECK (duration_ms >= 0),
    CONSTRAINT recording_handoffs_attempts_check CHECK (attempts >= 0)
);

CREATE INDEX IF NOT EXISTS recording_handoffs_due_idx
    ON recording_handoffs (next_attempt_at, id)
    WHERE state IN ('finished', 'uploaded');

ALTER TABLE recording_handoffs ENABLE ROW LEVEL SECURITY;
ALTER TABLE recording_handoffs FORCE ROW LEVEL SECURITY;
CREATE POLICY tenant_isolation_recording_handoffs ON recording_handoffs
    USING (tenant_id = (NULLIF(current_setting('app.tenant_id', true), ''))::uuid)
    WITH CHECK (tenant_id = (NULLIF(current_setting('app.tenant_id', true), ''))::uuid);
GRANT SELECT, INSERT, UPDATE, DELETE ON recording_handoffs TO atsapbx_app;

-- D-101 flag-gated cross-tenant reads (0016 pattern): SELECT-only
-- policies apply solely while app.recording_scan is 'on', set and cleared
-- inside each function. Every function returns ids or counts only.
CREATE POLICY recording_scan_tenant_storage_keys ON tenant_storage_keys
    FOR SELECT USING (current_setting('app.recording_scan', true) = 'on');
CREATE POLICY recording_scan_recording_handoffs ON recording_handoffs
    FOR SELECT USING (current_setting('app.recording_scan', true) = 'on');

CREATE FUNCTION recording_handoffs_due(lim INT)
RETURNS TABLE (tenant_id UUID, id UUID)
LANGUAGE plpgsql
SET search_path = pg_catalog, public
AS $$
BEGIN
    PERFORM set_config('app.recording_scan', 'on', true);
    RETURN QUERY
        SELECT h.tenant_id, h.id
        FROM recording_handoffs h
        WHERE h.state IN ('finished', 'uploaded')
          AND h.next_attempt_at <= NOW()
        ORDER BY h.next_attempt_at, h.id
        LIMIT GREATEST(lim, 1);
    PERFORM set_config('app.recording_scan', '', true);
END
$$;
REVOKE ALL ON FUNCTION recording_handoffs_due(INT) FROM PUBLIC;
GRANT EXECUTE ON FUNCTION recording_handoffs_due(INT) TO atsapbx_app;

CREATE FUNCTION recording_spool_known(names TEXT[])
RETURNS TABLE (spool_name TEXT)
LANGUAGE plpgsql
SET search_path = pg_catalog, public
AS $$
BEGIN
    PERFORM set_config('app.recording_scan', 'on', true);
    RETURN QUERY
        SELECT h.spool_name
        FROM recording_handoffs h
        WHERE h.spool_name = ANY(names)
        ORDER BY h.spool_name;
    PERFORM set_config('app.recording_scan', '', true);
END
$$;
REVOKE ALL ON FUNCTION recording_spool_known(TEXT[]) FROM PUBLIC;
GRANT EXECUTE ON FUNCTION recording_spool_known(TEXT[]) TO atsapbx_app;

CREATE FUNCTION storage_keys_wrapped_by(p_kek_id TEXT, lim INT)
RETURNS TABLE (tenant_id UUID, version INT)
LANGUAGE plpgsql
SET search_path = pg_catalog, public
AS $$
BEGIN
    PERFORM set_config('app.recording_scan', 'on', true);
    RETURN QUERY
        SELECT k.tenant_id, k.version
        FROM tenant_storage_keys k
        WHERE k.kek_id = p_kek_id
        ORDER BY k.tenant_id, k.version
        LIMIT GREATEST(lim, 1);
    PERFORM set_config('app.recording_scan', '', true);
END
$$;
REVOKE ALL ON FUNCTION storage_keys_wrapped_by(TEXT, INT) FROM PUBLIC;
GRANT EXECUTE ON FUNCTION storage_keys_wrapped_by(TEXT, INT) TO atsapbx_app;

CREATE FUNCTION storage_kek_ids_in_use()
RETURNS TABLE (kek_id TEXT, key_count BIGINT)
LANGUAGE plpgsql
SET search_path = pg_catalog, public
AS $$
BEGIN
    PERFORM set_config('app.recording_scan', 'on', true);
    RETURN QUERY
        SELECT k.kek_id, COUNT(*)::BIGINT
        FROM tenant_storage_keys k
        GROUP BY k.kek_id
        ORDER BY k.kek_id;
    PERFORM set_config('app.recording_scan', '', true);
END
$$;
REVOKE ALL ON FUNCTION storage_kek_ids_in_use() FROM PUBLIC;
GRANT EXECUTE ON FUNCTION storage_kek_ids_in_use() TO atsapbx_app;
