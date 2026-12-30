-- self-signup-google task 1.2 (design D2, D3; D-111): installation sign-up
-- settings, the sign-up throttle, sign-up OAuth state, and trial tenants.
--
-- Numbered 0048, not the provisional 0041 (D-100): migrate never applies a
-- version below the database's current one, so as 0041 it was skipped
-- silently by every database already at 0045. Every statement is safe to
-- re-run, because a database migrated fresh while the file was 0041 has
-- already applied it and will apply it again as 0048.

-- One row, installation-scoped (no tenant RLS, like tenants). Sign-up is
-- off until a platform administrator turns it on.
CREATE TABLE IF NOT EXISTS installation_signup_settings (
    id BOOLEAN PRIMARY KEY DEFAULT TRUE CHECK (id),
    enabled BOOLEAN NOT NULL DEFAULT FALSE,
    residency_zone VARCHAR(50) NOT NULL DEFAULT 'EU',
    trial_days INT NOT NULL DEFAULT 14 CHECK (trial_days BETWEEN 1 AND 90),
    trial_max_extensions INT NOT NULL DEFAULT 5 CHECK (trial_max_extensions BETWEEN 1 AND 50),
    trial_max_concurrent_calls INT NOT NULL DEFAULT 2 CHECK (trial_max_concurrent_calls BETWEEN 1 AND 20),
    -- The seeded block-list is code (identity/domain/disposable_domains.txt);
    -- these are the operator's allow-list, additions and removals.
    allowed_domains TEXT[] NOT NULL DEFAULT '{}',
    blocked_domains TEXT[] NOT NULL DEFAULT '{}',
    unblocked_domains TEXT[] NOT NULL DEFAULT '{}',
    per_address_begins_per_hour INT NOT NULL DEFAULT 10 CHECK (per_address_begins_per_hour >= 1),
    per_address_trials_per_day INT NOT NULL DEFAULT 3 CHECK (per_address_trials_per_day >= 1),
    global_trials_per_hour INT NOT NULL DEFAULT 20 CHECK (global_trials_per_hour >= 1),
    global_trials_per_day INT NOT NULL DEFAULT 100 CHECK (global_trials_per_day >= 1),
    terms_url TEXT NOT NULL DEFAULT '',
    terms_version VARCHAR(40) NOT NULL DEFAULT '',
    operator_contact TEXT NOT NULL DEFAULT '',
    updated_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    updated_by UUID,
    -- OA-2: sign-up cannot be on without terms to accept.
    CONSTRAINT installation_signup_settings_terms CHECK (NOT enabled OR (terms_url <> '' AND terms_version <> ''))
);
INSERT INTO installation_signup_settings (id) VALUES (TRUE) ON CONFLICT DO NOTHING;
GRANT SELECT, UPDATE ON installation_signup_settings TO atsapbx_app;

-- Fixed-window counters. Keys are digests only (D-64): never an address
-- or an email.
CREATE TABLE IF NOT EXISTS signup_throttle (
    key_digest VARCHAR(64) NOT NULL CHECK (key_digest ~ '^[0-9a-f]{64}$'),
    bucket VARCHAR(16) NOT NULL,
    window_start TIMESTAMPTZ NOT NULL,
    count INT NOT NULL CHECK (count >= 0),
    PRIMARY KEY (key_digest, bucket, window_start)
);
CREATE INDEX IF NOT EXISTS signup_throttle_window_idx ON signup_throttle (window_start);
GRANT SELECT, INSERT, UPDATE, DELETE ON signup_throttle TO atsapbx_app;

-- Sign-up carries the company name and the accepted terms version
-- through Google, in the single-use state (DT-13).
ALTER TABLE oauth_login_states ADD COLUMN IF NOT EXISTS signup_company VARCHAR(100);
ALTER TABLE oauth_login_states ADD COLUMN IF NOT EXISTS signup_terms_version VARCHAR(40);
ALTER TABLE oauth_login_states DROP CONSTRAINT IF EXISTS oauth_login_states_purpose_valid;
ALTER TABLE oauth_login_states ADD CONSTRAINT oauth_login_states_purpose_valid
    CHECK (purpose IN ('SIGN_IN', 'LINK', 'INVITE', 'SIGNUP'));
ALTER TABLE oauth_login_states DROP CONSTRAINT IF EXISTS oauth_login_states_signup_fields;
ALTER TABLE oauth_login_states ADD CONSTRAINT oauth_login_states_signup_fields
    CHECK ((purpose = 'SIGNUP') = (signup_company IS NOT NULL AND signup_terms_version IS NOT NULL));

-- One row per signed-up tenant. The subject and mailbox digests are
-- unique installation-wide, not per tenant: that is "one trial per
-- mailbox, ever" (DT-14), and they survive conversion.
CREATE TABLE IF NOT EXISTS tenant_trials (
    tenant_id UUID PRIMARY KEY REFERENCES tenants(id),
    state VARCHAR(12) NOT NULL CHECK (state IN ('TRIAL', 'EXPIRED', 'PURGE_DUE', 'CONVERTED')),
    started_at TIMESTAMPTZ NOT NULL,
    ends_at TIMESTAMPTZ NOT NULL,
    expired_at TIMESTAMPTZ,
    purge_due_at TIMESTAMPTZ,
    converted_at TIMESTAMPTZ,
    -- NULL after conversion.
    max_extensions INT CHECK (max_extensions >= 1),
    max_concurrent_calls INT CHECK (max_concurrent_calls >= 1),
    outbound_approved_at TIMESTAMPTZ,
    outbound_approved_by UUID,
    reminded_at TIMESTAMPTZ,
    expiry_notified_at TIMESTAMPTZ,
    subject_digest VARCHAR(64) NOT NULL UNIQUE CHECK (subject_digest ~ '^[0-9a-f]{64}$'),
    mailbox_digest VARCHAR(64) NOT NULL UNIQUE CHECK (mailbox_digest ~ '^[0-9a-f]{64}$'),
    admin_user_id UUID NOT NULL REFERENCES users(id),
    email_domain VARCHAR(255) NOT NULL,
    source_digest VARCHAR(64) NOT NULL CHECK (source_digest ~ '^[0-9a-f]{64}$'),
    version BIGINT NOT NULL DEFAULT 1,
    CONSTRAINT tenant_trials_ends_after_start CHECK (ends_at > started_at),
    CONSTRAINT tenant_trials_limits_until_converted
        CHECK ((state = 'CONVERTED') = (max_extensions IS NULL AND max_concurrent_calls IS NULL))
);
ALTER TABLE tenant_trials ENABLE ROW LEVEL SECURITY;
ALTER TABLE tenant_trials FORCE ROW LEVEL SECURITY;
DROP POLICY IF EXISTS tenant_isolation_trials ON tenant_trials;
CREATE POLICY tenant_isolation_trials ON tenant_trials
    USING (tenant_id = (NULLIF(current_setting('app.tenant_id', true), ''))::uuid)
    WITH CHECK (tenant_id = (NULLIF(current_setting('app.tenant_id', true), ''))::uuid);
GRANT SELECT, INSERT, UPDATE ON tenant_trials TO atsapbx_app;
