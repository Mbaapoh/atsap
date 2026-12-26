-- pbx-queues task 1.2 (design D1, D2; LLD-03 §3.1.1 item 5): agent
-- profiles, the tenant's reason codes and its agent settings.
--
-- Composite FKs to principals need a (tenant_id, id) key; identity's table
-- has only the PK. D-104 (OQ-3) and LLD-03 A24: the first pbx change that
-- references principals by (tenant_id, id) adds the key, and any later one
-- repeats it idempotently. No data change: id is already unique. The key is
-- marked with a comment only when this migration creates it, so the down
-- migration never drops a key another change added first.
DO $$
BEGIN
    IF NOT EXISTS (
        SELECT 1 FROM pg_constraint
         WHERE conrelid = 'principals'::regclass AND conname = 'principals_tenant_id_key'
    ) THEN
        ALTER TABLE principals ADD CONSTRAINT principals_tenant_id_key UNIQUE (tenant_id, id);
        COMMENT ON CONSTRAINT principals_tenant_id_key ON principals IS 'added by 0032_agents';
    END IF;
END $$;

-- Tenant codes are upper case; system codes (missed, offline, login, ...)
-- are lower-case constants in code and never stored here. A code may be
-- disabled but is not deleted once used (kept for reports), so the app
-- role has no DELETE; the tenant's own deletion cascades.
CREATE TABLE IF NOT EXISTS agent_reason_codes (
    tenant_id UUID NOT NULL REFERENCES tenants(id) ON DELETE CASCADE,
    code VARCHAR(24) NOT NULL,
    label VARCHAR(60) NOT NULL,
    phone_digits VARCHAR(2),
    productive BOOLEAN NOT NULL DEFAULT FALSE,
    alert_after_minutes INT,
    is_default BOOLEAN NOT NULL DEFAULT FALSE,
    enabled BOOLEAN NOT NULL DEFAULT TRUE,
    PRIMARY KEY (tenant_id, code),
    CONSTRAINT agent_reason_codes_phone_digits_key UNIQUE (tenant_id, phone_digits),
    CONSTRAINT agent_reason_codes_code_check CHECK (code ~ '^[A-Z][A-Z0-9_]{1,23}$'),
    CONSTRAINT agent_reason_codes_label_check CHECK (label <> ''),
    CONSTRAINT agent_reason_codes_phone_digits_check CHECK (phone_digits ~ '^[0-9]{1,2}$'),
    CONSTRAINT agent_reason_codes_alert_check CHECK (alert_after_minutes BETWEEN 1 AND 480)
);
CREATE UNIQUE INDEX IF NOT EXISTS agent_reason_codes_one_default
    ON agent_reason_codes (tenant_id) WHERE is_default;
ALTER TABLE agent_reason_codes ENABLE ROW LEVEL SECURITY;
ALTER TABLE agent_reason_codes FORCE ROW LEVEL SECURITY;
CREATE POLICY tenant_isolation_agent_reason_codes ON agent_reason_codes
    USING (tenant_id = (NULLIF(current_setting('app.tenant_id', true), ''))::uuid)
    WITH CHECK (tenant_id = (NULLIF(current_setting('app.tenant_id', true), ''))::uuid);
GRANT SELECT, INSERT, UPDATE ON agent_reason_codes TO atsapbx_app;

-- One row per agent, no history (history is queue_events, from task 3.2).
-- Reservation (design D2) is the only way out of Ready: a conditional
-- UPDATE ... WHERE state = 'Ready' AND pending_state IS NULL. Deleting the
-- login extension clears only extension_id; the application then logs
-- the agent out (ExtensionDeleted).
CREATE TABLE IF NOT EXISTS agents (
    tenant_id UUID NOT NULL REFERENCES tenants(id) ON DELETE CASCADE,
    principal_id UUID NOT NULL,
    state VARCHAR(10) NOT NULL DEFAULT 'LoggedOut',
    reason_code VARCHAR(24),
    extension_id UUID,
    pending_state VARCHAR(10),
    pending_reason VARCHAR(24),
    reservation_id UUID,
    reserved_kind VARCHAR(8),
    reserved_ref UUID,
    reserved_until TIMESTAMPTZ,
    campaign_id UUID,
    pre_campaign_state VARCHAR(10),
    missed_in_row SMALLINT NOT NULL DEFAULT 0,
    calls_since_login INT NOT NULL DEFAULT 0,
    logged_in_at TIMESTAMPTZ,
    last_call_ended_at TIMESTAMPTZ,
    wrapup_until TIMESTAMPTZ,
    state_since TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    version BIGINT NOT NULL DEFAULT 0,
    PRIMARY KEY (tenant_id, principal_id),
    CONSTRAINT agents_principal_fkey FOREIGN KEY (tenant_id, principal_id)
        REFERENCES principals (tenant_id, id) ON DELETE CASCADE,
    CONSTRAINT agents_extension_key UNIQUE (tenant_id, extension_id),
    CONSTRAINT agents_extension_fkey FOREIGN KEY (tenant_id, extension_id)
        REFERENCES extensions (tenant_id, id) ON DELETE SET NULL (extension_id),
    CONSTRAINT agents_state_check
        CHECK (state IN ('LoggedOut', 'Ready', 'Reserved', 'Busy', 'WrapUp', 'NotReady')),
    CONSTRAINT agents_pending_state_check CHECK (pending_state IN ('LoggedOut', 'NotReady')),
    CONSTRAINT agents_reserved_kind_check CHECK (reserved_kind IN ('queue', 'campaign')),
    CONSTRAINT agents_counters_check CHECK (missed_in_row >= 0 AND calls_since_login >= 0),
    CONSTRAINT agents_reason_check CHECK ((state = 'NotReady') = (reason_code IS NOT NULL)),
    CONSTRAINT agents_reservation_check
        CHECK ((state IN ('Reserved', 'Busy')) = (reservation_id IS NOT NULL)),
    CONSTRAINT agents_reserved_until_check CHECK ((state = 'Reserved') = (reserved_until IS NOT NULL)),
    CONSTRAINT agents_logged_out_check
        CHECK (state <> 'LoggedOut' OR (extension_id IS NULL AND campaign_id IS NULL))
);
CREATE INDEX IF NOT EXISTS agents_ready
    ON agents (tenant_id, last_call_ended_at NULLS FIRST) WHERE state = 'Ready';
CREATE INDEX IF NOT EXISTS agents_reserved ON agents (reserved_until) WHERE state = 'Reserved';
ALTER TABLE agents ENABLE ROW LEVEL SECURITY;
ALTER TABLE agents FORCE ROW LEVEL SECURITY;
CREATE POLICY tenant_isolation_agents ON agents
    USING (tenant_id = (NULLIF(current_setting('app.tenant_id', true), ''))::uuid)
    WITH CHECK (tenant_id = (NULLIF(current_setting('app.tenant_id', true), ''))::uuid);
GRANT SELECT, INSERT, UPDATE, DELETE ON agents TO atsapbx_app;

-- The agent sweeper's one cross-tenant read (design D1; D-101, the 0016
-- pattern): a SELECT-only policy that applies only while app.agent_sweep
-- is 'on', set by this function alone for its single query and cleared
-- before it returns. It returns the ids of logged-in agents and nothing
-- else; the sweeper then reads and changes each agent under its tenant's
-- RLS.
CREATE POLICY agent_sweep_agents ON agents
    FOR SELECT USING (current_setting('app.agent_sweep', true) = 'on');

CREATE FUNCTION agent_sweep_candidates()
RETURNS TABLE (tenant_id UUID, principal_id UUID)
LANGUAGE plpgsql
SET search_path = pg_catalog, public
AS $$
BEGIN
    PERFORM set_config('app.agent_sweep', 'on', true);
    RETURN QUERY
        SELECT a.tenant_id, a.principal_id FROM agents a
         WHERE a.state <> 'LoggedOut'
         ORDER BY a.tenant_id, a.principal_id;
    PERFORM set_config('app.agent_sweep', '', true);
END
$$;

REVOKE ALL ON FUNCTION agent_sweep_candidates() FROM PUBLIC;

-- Created with the reason codes the first time the tenant adds a queue
-- member (design D1); absent means the defaults below.
CREATE TABLE IF NOT EXISTS tenant_agent_settings (
    tenant_id UUID PRIMARY KEY REFERENCES tenants(id) ON DELETE CASCADE,
    login_state VARCHAR(10) NOT NULL DEFAULT 'ready',
    offline_grace_seconds INT NOT NULL DEFAULT 60,
    CONSTRAINT tenant_agent_settings_login_state_check CHECK (login_state IN ('ready', 'not_ready')),
    CONSTRAINT tenant_agent_settings_grace_check CHECK (offline_grace_seconds BETWEEN 15 AND 600)
);
ALTER TABLE tenant_agent_settings ENABLE ROW LEVEL SECURITY;
ALTER TABLE tenant_agent_settings FORCE ROW LEVEL SECURITY;
CREATE POLICY tenant_isolation_tenant_agent_settings ON tenant_agent_settings
    USING (tenant_id = (NULLIF(current_setting('app.tenant_id', true), ''))::uuid)
    WITH CHECK (tenant_id = (NULLIF(current_setting('app.tenant_id', true), ''))::uuid);
GRANT SELECT, INSERT, UPDATE ON tenant_agent_settings TO atsapbx_app;
