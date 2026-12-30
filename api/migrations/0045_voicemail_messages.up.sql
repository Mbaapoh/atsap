-- pbx-voicemail task 3.2 (design D2, D7, D11, D12; renumbered from
-- provisional 0038 per D-100 after 0044_recording_store): voicemail
-- messages, purge queue with AFTER DELETE cascade triggers, and the four
-- D-101 flag-gated cross-tenant scan functions.
--
-- Every table is FORCE RLS on app.tenant_id with grants to atsapbx_app
-- only: asterisk_engine gets nothing.

CREATE TABLE IF NOT EXISTS voicemail_messages (
    id UUID PRIMARY KEY,
    tenant_id UUID NOT NULL REFERENCES tenants(id) ON DELETE CASCADE,
    mailbox_id UUID NOT NULL,
    folder VARCHAR(8) NOT NULL DEFAULT 'new',
    caller_number VARCHAR(32) NOT NULL DEFAULT '',
    caller_name VARCHAR(100) NOT NULL DEFAULT '',
    duration_ms INT NOT NULL,
    storage_key TEXT NOT NULL,
    store_ref TEXT NOT NULL,
    received_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    expires_at TIMESTAMPTZ NOT NULL,
    notified_at TIMESTAMPTZ,
    notify_failed BOOLEAN NOT NULL DEFAULT FALSE,
    notify_attempts INT NOT NULL DEFAULT 0,
    next_notify_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    CONSTRAINT voicemail_messages_mailbox_fkey FOREIGN KEY (tenant_id, mailbox_id)
        REFERENCES voicemail_mailboxes (tenant_id, id) ON DELETE CASCADE,
    CONSTRAINT voicemail_messages_storage_key_key UNIQUE (tenant_id, storage_key),
    CONSTRAINT voicemail_messages_folder_check CHECK (folder IN ('new', 'saved')),
    CONSTRAINT voicemail_messages_duration_check CHECK (duration_ms >= 2000),
    CONSTRAINT voicemail_messages_storage_key_check CHECK (storage_key <> ''),
    CONSTRAINT voicemail_messages_store_ref_check CHECK (store_ref <> ''),
    CONSTRAINT voicemail_messages_notify_attempts_check CHECK (notify_attempts >= 0)
);

CREATE INDEX IF NOT EXISTS voicemail_messages_due_notices_idx
    ON voicemail_messages (next_notify_at, id)
    WHERE notified_at IS NULL AND NOT notify_failed;

CREATE INDEX IF NOT EXISTS voicemail_messages_expires_idx
    ON voicemail_messages (expires_at, id);

CREATE INDEX IF NOT EXISTS voicemail_messages_mailbox_folder_idx
    ON voicemail_messages (tenant_id, mailbox_id, folder, received_at DESC);

ALTER TABLE voicemail_messages ENABLE ROW LEVEL SECURITY;
ALTER TABLE voicemail_messages FORCE ROW LEVEL SECURITY;
CREATE POLICY tenant_isolation_voicemail_messages ON voicemail_messages
    USING (tenant_id = (NULLIF(current_setting('app.tenant_id', true), ''))::uuid)
    WITH CHECK (tenant_id = (NULLIF(current_setting('app.tenant_id', true), ''))::uuid);
GRANT SELECT, INSERT, UPDATE, DELETE ON voicemail_messages TO atsapbx_app;

-- Purge queue filled by AFTER DELETE triggers on voicemail_messages and
-- voicemail_greetings so a cascade from a deleted extension still queues
-- its encrypted audio for deletion.
CREATE TABLE IF NOT EXISTS voicemail_purge_queue (
    id UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    tenant_id UUID NOT NULL REFERENCES tenants(id) ON DELETE CASCADE,
    storage_key TEXT NOT NULL,
    store_ref TEXT NOT NULL,
    reason VARCHAR(24) NOT NULL DEFAULT 'deleted',
    enqueued_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    CONSTRAINT voicemail_purge_queue_storage_key_check CHECK (storage_key <> ''),
    CONSTRAINT voicemail_purge_queue_store_ref_check CHECK (store_ref <> '')
);

CREATE INDEX IF NOT EXISTS voicemail_purge_queue_enqueued_idx
    ON voicemail_purge_queue (enqueued_at, id);

ALTER TABLE voicemail_purge_queue ENABLE ROW LEVEL SECURITY;
ALTER TABLE voicemail_purge_queue FORCE ROW LEVEL SECURITY;
CREATE POLICY tenant_isolation_voicemail_purge_queue ON voicemail_purge_queue
    USING (tenant_id = (NULLIF(current_setting('app.tenant_id', true), ''))::uuid)
    WITH CHECK (tenant_id = (NULLIF(current_setting('app.tenant_id', true), ''))::uuid);
GRANT SELECT, INSERT, DELETE ON voicemail_purge_queue TO atsapbx_app;

CREATE FUNCTION enqueue_voicemail_audio_purge()
RETURNS TRIGGER
LANGUAGE plpgsql
SET search_path = pg_catalog, public
AS $$
BEGIN
    -- Skip during tenant-level cascade teardown when the parent tenant
    -- row is already gone.
    IF EXISTS (SELECT 1 FROM tenants WHERE id = OLD.tenant_id) THEN
        INSERT INTO voicemail_purge_queue (tenant_id, storage_key, store_ref, reason)
        VALUES (OLD.tenant_id, OLD.storage_key, OLD.store_ref, 'deleted');
    END IF;
    RETURN OLD;
END
$$;

CREATE TRIGGER trg_voicemail_messages_purge
    AFTER DELETE ON voicemail_messages
    FOR EACH ROW EXECUTE FUNCTION enqueue_voicemail_audio_purge();

CREATE TRIGGER trg_voicemail_greetings_purge
    AFTER DELETE ON voicemail_greetings
    FOR EACH ROW EXECUTE FUNCTION enqueue_voicemail_audio_purge();

-- D-101 flag-gated cross-tenant reads (0016/0044 pattern): SELECT-only
-- policies apply solely while app.voicemail_scan is 'on', set and cleared
-- inside each function. Every function returns ids only.
CREATE POLICY voicemail_scan_messages ON voicemail_messages
    FOR SELECT USING (current_setting('app.voicemail_scan', true) = 'on');
CREATE POLICY voicemail_scan_purge_queue ON voicemail_purge_queue
    FOR SELECT USING (current_setting('app.voicemail_scan', true) = 'on');
CREATE POLICY voicemail_scan_mailboxes ON voicemail_mailboxes
    FOR SELECT USING (current_setting('app.voicemail_scan', true) = 'on');

CREATE FUNCTION voicemail_due_notices(lim INT)
RETURNS TABLE (tenant_id UUID, id UUID)
LANGUAGE plpgsql
SET search_path = pg_catalog, public
AS $$
BEGIN
    PERFORM set_config('app.voicemail_scan', 'on', true);
    RETURN QUERY
        SELECT m.tenant_id, m.id
        FROM voicemail_messages m
        WHERE m.notified_at IS NULL
          AND NOT m.notify_failed
          AND m.next_notify_at <= NOW()
        ORDER BY m.next_notify_at, m.id
        LIMIT GREATEST(lim, 1);
    PERFORM set_config('app.voicemail_scan', '', true);
END
$$;
REVOKE ALL ON FUNCTION voicemail_due_notices(INT) FROM PUBLIC;
GRANT EXECUTE ON FUNCTION voicemail_due_notices(INT) TO atsapbx_app;

CREATE FUNCTION voicemail_expired(lim INT)
RETURNS TABLE (tenant_id UUID, id UUID)
LANGUAGE plpgsql
SET search_path = pg_catalog, public
AS $$
BEGIN
    PERFORM set_config('app.voicemail_scan', 'on', true);
    RETURN QUERY
        SELECT m.tenant_id, m.id
        FROM voicemail_messages m
        WHERE m.expires_at <= NOW()
        ORDER BY m.expires_at, m.id
        LIMIT GREATEST(lim, 1);
    PERFORM set_config('app.voicemail_scan', '', true);
END
$$;
REVOKE ALL ON FUNCTION voicemail_expired(INT) FROM PUBLIC;
GRANT EXECUTE ON FUNCTION voicemail_expired(INT) TO atsapbx_app;

CREATE FUNCTION voicemail_purge_due(lim INT)
RETURNS TABLE (tenant_id UUID, id UUID)
LANGUAGE plpgsql
SET search_path = pg_catalog, public
AS $$
BEGIN
    PERFORM set_config('app.voicemail_scan', 'on', true);
    RETURN QUERY
        SELECT q.tenant_id, q.id
        FROM voicemail_purge_queue q
        ORDER BY q.enqueued_at, q.id
        LIMIT GREATEST(lim, 1);
    PERFORM set_config('app.voicemail_scan', '', true);
END
$$;
REVOKE ALL ON FUNCTION voicemail_purge_due(INT) FROM PUBLIC;
GRANT EXECUTE ON FUNCTION voicemail_purge_due(INT) TO atsapbx_app;

CREATE FUNCTION voicemail_mwi_changed(p_since TIMESTAMPTZ)
RETURNS TABLE (tenant_id UUID, mailbox_id UUID)
LANGUAGE plpgsql
SET search_path = pg_catalog, public
AS $$
BEGIN
    PERFORM set_config('app.voicemail_scan', 'on', true);
    RETURN QUERY
        SELECT m.tenant_id, m.id
        FROM voicemail_mailboxes m
        WHERE m.last_mwi_at IS NULL OR m.updated_at > m.last_mwi_at OR m.updated_at >= p_since
        ORDER BY m.tenant_id, m.id;
    PERFORM set_config('app.voicemail_scan', '', true);
END
$$;
REVOKE ALL ON FUNCTION voicemail_mwi_changed(TIMESTAMPTZ) FROM PUBLIC;
GRANT EXECUTE ON FUNCTION voicemail_mwi_changed(TIMESTAMPTZ) TO atsapbx_app;
