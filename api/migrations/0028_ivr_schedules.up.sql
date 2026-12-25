-- pbx-ivr-flow-graph task 2.2 (design D4): schedules in a time zone.
--
-- tenants.time_zone is the tenant's IANA zone, UTC until an administrator
-- chooses one; a schedule created without a zone takes it. identity owns
-- the tenants table, so pbx reads the zone through a port (D-20), never
-- this column. The zone name is validated by the application (Go's zone
-- database); the database only refuses an empty one.
ALTER TABLE tenants ADD COLUMN time_zone VARCHAR(64) NOT NULL DEFAULT 'UTC';
ALTER TABLE tenants ADD CONSTRAINT tenants_time_zone_present_check CHECK (time_zone <> '');

-- A schedule is weekly ranges on the local wall clock of its zone, as a
-- JSON array [{weekday 0-6, start_minute, end_minute}], plus the manual
-- override. An "until next" override stores the instant it clears; the
-- other states have none.
CREATE TABLE IF NOT EXISTS ivr_schedules (
    tenant_id UUID NOT NULL REFERENCES tenants(id) ON DELETE CASCADE,
    id UUID NOT NULL,
    name VARCHAR(100) NOT NULL,
    time_zone VARCHAR(64) NOT NULL,
    ranges JSONB NOT NULL DEFAULT '[]',
    override VARCHAR(20) NOT NULL DEFAULT 'none',
    override_until TIMESTAMPTZ,
    created_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    updated_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    PRIMARY KEY (tenant_id, id),
    CONSTRAINT ivr_schedules_time_zone_present_check CHECK (time_zone <> ''),
    CONSTRAINT ivr_schedules_ranges_array_check CHECK (jsonb_typeof(ranges) = 'array'),
    CONSTRAINT ivr_schedules_override_check
        CHECK (override IN ('none', 'open', 'closed', 'open_until_next', 'closed_until_next')),
    CONSTRAINT ivr_schedules_override_until_check
        CHECK ((override IN ('open_until_next', 'closed_until_next')) = (override_until IS NOT NULL))
);
ALTER TABLE ivr_schedules ENABLE ROW LEVEL SECURITY;
ALTER TABLE ivr_schedules FORCE ROW LEVEL SECURITY;
CREATE POLICY tenant_isolation_ivr_schedules ON ivr_schedules
    USING (tenant_id = (NULLIF(current_setting('app.tenant_id', true), ''))::uuid)
    WITH CHECK (tenant_id = (NULLIF(current_setting('app.tenant_id', true), ''))::uuid);
GRANT SELECT, INSERT, UPDATE, DELETE ON ivr_schedules TO atsapbx_app;
