-- pbx-queues task 3.2 (design D7; LLD-03 §3.3.5): the queue event log,
-- the equivalent of Asterisk's queue_log. Every agent and entry transition
-- appends one row in its own transaction; reporting (LLD-09) reads it.
--
-- Append-only: the app role may SELECT and INSERT, nothing else. The app
-- role runs the migrations and so owns the table; an owner holds every
-- privilege until it revokes them from itself, which is done here and for
-- each partition. Only the RLS policies for SELECT and INSERT exist, so an
-- UPDATE or DELETE would match no row even if a privilege came back. The
-- 13-month retention drops whole partitions (LLD-09).
--
-- No foreign keys: the log outlives the queues, entries, calls and people
-- it names, and a cascade would need the DELETE the log refuses.
CREATE TABLE IF NOT EXISTS queue_events (
    id BIGSERIAL,
    tenant_id UUID NOT NULL,
    occurred_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    queue_id UUID,
    entry_id UUID,
    call_id UUID,
    principal_id UUID,
    event VARCHAR(24) NOT NULL,
    data JSONB NOT NULL DEFAULT '{}',
    PRIMARY KEY (tenant_id, occurred_at, id),
    CONSTRAINT queue_events_event_check CHECK (event IN (
        'ENTERQUEUE', 'OFFER', 'RINGNOANSWER', 'CONNECT', 'COMPLETECALLER', 'COMPLETEAGENT', 'TRANSFER',
        'ABANDON', 'EXITWITHTIMEOUT', 'EXITEMPTY', 'JOINEMPTY', 'FULL',
        'CALLBACK_REQUESTED', 'CALLBACK_ATTEMPT', 'CALLBACK_CONNECTED', 'CALLBACK_FAILED',
        'AGENT_LOGIN', 'AGENT_LOGOUT', 'AGENT_PAUSE', 'AGENT_READY', 'AGENT_WRAPUP', 'RESERVATION_EXPIRED',
        'MONITOR_START', 'MONITOR_MODE', 'MONITOR_STOP')),
    CONSTRAINT queue_events_data_check CHECK (jsonb_typeof(data) = 'object')
) PARTITION BY RANGE (occurred_at);
-- An entry's trail and an agent's history.
CREATE INDEX IF NOT EXISTS queue_events_entry ON queue_events (tenant_id, entry_id, occurred_at)
    WHERE entry_id IS NOT NULL;
CREATE INDEX IF NOT EXISTS queue_events_principal ON queue_events (tenant_id, principal_id, occurred_at)
    WHERE principal_id IS NOT NULL;
ALTER TABLE queue_events ENABLE ROW LEVEL SECURITY;
ALTER TABLE queue_events FORCE ROW LEVEL SECURITY;
CREATE POLICY tenant_read_queue_events ON queue_events FOR SELECT
    USING (tenant_id = (NULLIF(current_setting('app.tenant_id', true), ''))::uuid);
CREATE POLICY tenant_append_queue_events ON queue_events FOR INSERT
    WITH CHECK (tenant_id = (NULLIF(current_setting('app.tenant_id', true), ''))::uuid);
REVOKE UPDATE, DELETE, TRUNCATE ON queue_events FROM atsapbx_app;
GRANT SELECT, INSERT ON queue_events TO atsapbx_app;
GRANT USAGE ON SEQUENCE queue_events_id_seq TO atsapbx_app;

-- Creates the DEFAULT partition if missing and the monthly partitions
-- (UTC months) from from_month's month to months_ahead months after it,
-- each with the parent's RLS and the append-only privileges, since a
-- partition read directly is checked against its own. A month whose rows
-- already sit in DEFAULT cannot be attached (check_violation) and is
-- skipped: the rows stay readable there. Called by the migration, at
-- start-up and by the daily sweep (design D7).
CREATE FUNCTION queue_events_ensure_partitions(from_month DATE, months_ahead INT)
RETURNS VOID
LANGUAGE plpgsql
SET search_path = pg_catalog, public
AS $$
DECLARE
    first_month DATE := date_trunc('month', from_month)::date;
    month_start DATE;
    part TEXT;
    parts TEXT[] := '{}';
BEGIN
    IF months_ahead IS NULL OR months_ahead < 0 OR months_ahead > 24 THEN
        RAISE EXCEPTION 'months_ahead must be 0 to 24, got %', months_ahead;
    END IF;
    IF to_regclass('public.queue_events_default') IS NULL THEN
        CREATE TABLE public.queue_events_default PARTITION OF public.queue_events DEFAULT;
        parts := parts || 'queue_events_default'::text;
    END IF;
    FOR i IN 0..months_ahead LOOP
        month_start := (first_month + make_interval(months => i))::date;
        part := 'queue_events_' || to_char(month_start, 'YYYYMM');
        CONTINUE WHEN to_regclass('public.' || part) IS NOT NULL;
        BEGIN
            EXECUTE format('CREATE TABLE public.%I PARTITION OF public.queue_events FOR VALUES FROM (%L) TO (%L)',
                part, to_char(month_start, 'YYYY-MM-DD') || ' 00:00:00+00',
                to_char((month_start + interval '1 month')::date, 'YYYY-MM-DD') || ' 00:00:00+00');
            parts := parts || part;
        EXCEPTION WHEN check_violation THEN
            RAISE NOTICE 'queue_events: % has rows in the default partition; not created', part;
        END;
    END LOOP;
    FOREACH part IN ARRAY parts LOOP
        EXECUTE format('ALTER TABLE public.%I ENABLE ROW LEVEL SECURITY', part);
        EXECUTE format('ALTER TABLE public.%I FORCE ROW LEVEL SECURITY', part);
        EXECUTE format('CREATE POLICY tenant_read_queue_events ON public.%I FOR SELECT
            USING (tenant_id = (NULLIF(current_setting(''app.tenant_id'', true), ''''))::uuid)', part);
        EXECUTE format('CREATE POLICY tenant_append_queue_events ON public.%I FOR INSERT
            WITH CHECK (tenant_id = (NULLIF(current_setting(''app.tenant_id'', true), ''''))::uuid)', part);
        EXECUTE format('REVOKE UPDATE, DELETE, TRUNCATE ON public.%I FROM atsapbx_app', part);
        EXECUTE format('GRANT SELECT, INSERT ON public.%I TO atsapbx_app', part);
    END LOOP;
END
$$;

REVOKE ALL ON FUNCTION queue_events_ensure_partitions(DATE, INT) FROM PUBLIC;
GRANT EXECUTE ON FUNCTION queue_events_ensure_partitions(DATE, INT) TO atsapbx_app;

SELECT queue_events_ensure_partitions((NOW() AT TIME ZONE 'UTC')::date, 2);
