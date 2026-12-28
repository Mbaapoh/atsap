-- pbx-voicemail task 1.2 (design D2; LLD-03 §3.4 item 5): every extension's
-- mailbox, its greetings, the tenant's voicemail settings and the phone
-- PIN. Narrowed from the LLD: no shared mailboxes (VQ-6), so extension_id
-- is required and voicemail_mailboxes has no pin_* columns, no
-- attach_audio (VQ-5) and no members table. A greeting names its audio by
-- the recording store's storage_key and store_ref (D11), never a file or
-- engine path, and adds the temporary kind (D6). The message table and the
-- purge queue are 0038's; the store's tables are 0037's.
--
-- Every table is FORCE RLS on app.tenant_id with the grant to atsapbx_app
-- only: the engine role reads none of them. The composite foreign keys
-- hold INV-10 in the schema: a mailbox, greeting or PIN can only name its
-- own tenant's extension or mailbox, and an extension delete takes them
-- with it.
CREATE TABLE IF NOT EXISTS voicemail_mailboxes (
    id UUID PRIMARY KEY,
    tenant_id UUID NOT NULL REFERENCES tenants(id) ON DELETE CASCADE,
    extension_id UUID NOT NULL,
    -- What *98 asks for: always the extension's number (extensions allow
    -- 20 digits, so the LLD's 16 is widened to match).
    number VARCHAR(20) NOT NULL,
    -- Spoken and shown; follows the extension's display name.
    name VARCHAR(100) NOT NULL,
    enabled BOOLEAN NOT NULL DEFAULT TRUE,
    -- NULL: notices go to the owner's sign-in email.
    notify_email VARCHAR(254),
    max_messages INT NOT NULL DEFAULT 100,
    max_message_seconds INT NOT NULL DEFAULT 180,
    -- The last day a "mailbox full" email was sent (one a day, D7).
    full_notified_on DATE,
    -- The last message-waiting publish (D8).
    last_mwi_at TIMESTAMPTZ,
    created_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    updated_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    CONSTRAINT voicemail_mailboxes_tenant_id_key UNIQUE (tenant_id, id),
    CONSTRAINT voicemail_mailboxes_tenant_number_key UNIQUE (tenant_id, number),
    CONSTRAINT voicemail_mailboxes_tenant_extension_key UNIQUE (tenant_id, extension_id),
    CONSTRAINT voicemail_mailboxes_extension_fkey FOREIGN KEY (tenant_id, extension_id)
        REFERENCES extensions (tenant_id, id) ON DELETE CASCADE,
    CONSTRAINT voicemail_mailboxes_number_check CHECK (number ~ '^[0-9]{2,20}$'),
    CONSTRAINT voicemail_mailboxes_name_check CHECK (name <> ''),
    CONSTRAINT voicemail_mailboxes_max_messages_check CHECK (max_messages BETWEEN 10 AND 1000),
    CONSTRAINT voicemail_mailboxes_max_seconds_check CHECK (max_message_seconds BETWEEN 10 AND 600)
);

-- The backfill: one enabled mailbox with the defaults for every extension
-- that exists now, of every tenant. extensions is FORCE RLS, so its
-- policy is lifted around the read (as 0012 and 0029 do) and restored at
-- once; the new table gets its RLS after the insert. Re-running after a
-- down is idempotent: the down drops the table.
ALTER TABLE extensions NO FORCE ROW LEVEL SECURITY;
ALTER TABLE extensions DISABLE ROW LEVEL SECURITY;
INSERT INTO voicemail_mailboxes (id, tenant_id, extension_id, number, name)
SELECT gen_random_uuid(), e.tenant_id, e.id, e.extension_number, e.display_name
FROM extensions e
ON CONFLICT (tenant_id, extension_id) DO NOTHING;
ALTER TABLE extensions ENABLE ROW LEVEL SECURITY;
ALTER TABLE extensions FORCE ROW LEVEL SECURITY;

ALTER TABLE voicemail_mailboxes ENABLE ROW LEVEL SECURITY;
ALTER TABLE voicemail_mailboxes FORCE ROW LEVEL SECURITY;
CREATE POLICY tenant_isolation_voicemail_mailboxes ON voicemail_mailboxes
    USING (tenant_id = (NULLIF(current_setting('app.tenant_id', true), ''))::uuid)
    WITH CHECK (tenant_id = (NULLIF(current_setting('app.tenant_id', true), ''))::uuid);
GRANT SELECT, INSERT, UPDATE, DELETE ON voicemail_mailboxes TO atsapbx_app;

-- One greeting of each kind per mailbox. The temporary greeting, while
-- recorded, is played instead of the others (D6).
CREATE TABLE IF NOT EXISTS voicemail_greetings (
    tenant_id UUID NOT NULL,
    mailbox_id UUID NOT NULL,
    kind VARCHAR(12) NOT NULL,
    -- The RecordingStore key and the backend it was written to (D11).
    storage_key TEXT NOT NULL,
    store_ref TEXT NOT NULL,
    duration_ms INT NOT NULL,
    updated_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    PRIMARY KEY (tenant_id, mailbox_id, kind),
    CONSTRAINT voicemail_greetings_mailbox_fkey FOREIGN KEY (tenant_id, mailbox_id)
        REFERENCES voicemail_mailboxes (tenant_id, id) ON DELETE CASCADE,
    CONSTRAINT voicemail_greetings_kind_check CHECK (kind IN ('unavailable', 'busy', 'name', 'temporary')),
    CONSTRAINT voicemail_greetings_storage_key_check CHECK (storage_key <> ''),
    CONSTRAINT voicemail_greetings_store_ref_check CHECK (store_ref <> ''),
    CONSTRAINT voicemail_greetings_duration_check CHECK (duration_ms > 0)
);
ALTER TABLE voicemail_greetings ENABLE ROW LEVEL SECURITY;
ALTER TABLE voicemail_greetings FORCE ROW LEVEL SECURITY;
CREATE POLICY tenant_isolation_voicemail_greetings ON voicemail_greetings
    USING (tenant_id = (NULLIF(current_setting('app.tenant_id', true), ''))::uuid)
    WITH CHECK (tenant_id = (NULLIF(current_setting('app.tenant_id', true), ''))::uuid);
GRANT SELECT, INSERT, UPDATE, DELETE ON voicemail_greetings TO atsapbx_app;

-- The tenant's voicemail policy, created on first save; absent means the
-- defaults below.
CREATE TABLE IF NOT EXISTS tenant_voicemail_settings (
    tenant_id UUID PRIMARY KEY REFERENCES tenants(id) ON DELETE CASCADE,
    retention_days INT NOT NULL DEFAULT 180,
    email_link_days INT NOT NULL DEFAULT 7,
    require_pin_own_device BOOLEAN NOT NULL DEFAULT TRUE,
    CONSTRAINT tenant_voicemail_settings_retention_check CHECK (retention_days BETWEEN 7 AND 3650),
    CONSTRAINT tenant_voicemail_settings_link_days_check CHECK (email_link_days BETWEEN 1 AND 30)
);
ALTER TABLE tenant_voicemail_settings ENABLE ROW LEVEL SECURITY;
ALTER TABLE tenant_voicemail_settings FORCE ROW LEVEL SECURITY;
CREATE POLICY tenant_isolation_tenant_voicemail_settings ON tenant_voicemail_settings
    USING (tenant_id = (NULLIF(current_setting('app.tenant_id', true), ''))::uuid)
    WITH CHECK (tenant_id = (NULLIF(current_setting('app.tenant_id', true), ''))::uuid);
GRANT SELECT, INSERT, UPDATE ON tenant_voicemail_settings TO atsapbx_app;

-- The phone PIN, shared by voicemail and (later) hot-desking: an Argon2id
-- hash, never logged or returned, and the brute-force window (five
-- failures in 15 minutes lock it for 15 minutes, D9).
CREATE TABLE IF NOT EXISTS extension_pins (
    tenant_id UUID NOT NULL,
    extension_id UUID NOT NULL,
    pin_hash TEXT NOT NULL,
    failures INT NOT NULL DEFAULT 0,
    window_started_at TIMESTAMPTZ,
    locked_until TIMESTAMPTZ,
    changed_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    PRIMARY KEY (tenant_id, extension_id),
    CONSTRAINT extension_pins_extension_fkey FOREIGN KEY (tenant_id, extension_id)
        REFERENCES extensions (tenant_id, id) ON DELETE CASCADE,
    CONSTRAINT extension_pins_hash_check CHECK (pin_hash <> ''),
    CONSTRAINT extension_pins_failures_check CHECK (failures >= 0)
);
ALTER TABLE extension_pins ENABLE ROW LEVEL SECURITY;
ALTER TABLE extension_pins FORCE ROW LEVEL SECURITY;
CREATE POLICY tenant_isolation_extension_pins ON extension_pins
    USING (tenant_id = (NULLIF(current_setting('app.tenant_id', true), ''))::uuid)
    WITH CHECK (tenant_id = (NULLIF(current_setting('app.tenant_id', true), ''))::uuid);
GRANT SELECT, INSERT, UPDATE, DELETE ON extension_pins TO atsapbx_app;
