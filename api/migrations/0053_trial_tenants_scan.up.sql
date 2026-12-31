-- self-signup-google 3.2 (design D4, D-101): the trial sweeper's one
-- cross-tenant read. tenant_trials is FORCE RLS on app.tenant_id and the
-- app owns it without BYPASSRLS, so, as in 0016, a SELECT-only policy
-- applies only while app.trial_scan is 'on'. trial_tenants_scan() is the
-- only code that sets it, for its single query, and clears it before
-- returning, within the caller's transaction (an error aborts the
-- transaction, which reverts the local setting). It returns ids and
-- states only; the sweeper then locks and changes each trial under its
-- own tenant.
--
-- Re-appliable: CI forces older versions and migrates up again.

DROP POLICY IF EXISTS tenant_trials_scan ON tenant_trials;
CREATE POLICY tenant_trials_scan ON tenant_trials
    FOR SELECT USING (current_setting('app.trial_scan', true) = 'on');

-- Candidates at horizon (the sweeper passes now + 3 days): active trials
-- whose end, or reminder, falls before it, and expired trials whose
-- purge-due mark does. The sweeper re-checks each under its lock
-- (domain.DueEvents), so an early candidate is harmless.
CREATE OR REPLACE FUNCTION trial_tenants_scan(horizon TIMESTAMPTZ)
RETURNS TABLE (tenant_id UUID, state VARCHAR)
LANGUAGE plpgsql
SET search_path = pg_catalog, public
AS $$
BEGIN
    PERFORM set_config('app.trial_scan', 'on', true);
    RETURN QUERY
        SELECT t.tenant_id, t.state
        FROM tenant_trials t
        WHERE (t.state = 'TRIAL' AND t.ends_at <= horizon)
           OR (t.state = 'EXPIRED' AND t.expired_at + INTERVAL '30 days' <= horizon)
        ORDER BY t.ends_at, t.tenant_id;
    PERFORM set_config('app.trial_scan', '', true);
END
$$;

REVOKE ALL ON FUNCTION trial_tenants_scan(TIMESTAMPTZ) FROM PUBLIC;
GRANT EXECUTE ON FUNCTION trial_tenants_scan(TIMESTAMPTZ) TO atsapbx_app;
