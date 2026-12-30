DROP TABLE IF EXISTS tenant_trials;
DELETE FROM oauth_login_states WHERE purpose = 'SIGNUP';
ALTER TABLE oauth_login_states DROP CONSTRAINT IF EXISTS oauth_login_states_signup_fields;
ALTER TABLE oauth_login_states DROP CONSTRAINT IF EXISTS oauth_login_states_purpose_valid;
ALTER TABLE oauth_login_states ADD CONSTRAINT oauth_login_states_purpose_valid
    CHECK (purpose IN ('SIGN_IN', 'LINK', 'INVITE'));
ALTER TABLE oauth_login_states DROP COLUMN IF EXISTS signup_terms_version;
ALTER TABLE oauth_login_states DROP COLUMN IF EXISTS signup_company;
DROP TABLE IF EXISTS signup_throttle;
DROP TABLE IF EXISTS installation_signup_settings;
