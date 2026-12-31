-- self-signup-google task 2.3 (design D6): a trial tenant's concurrent-call
-- limit. Screening admits a call under the limit by stamping
-- limit_admitted_at, inside one transaction that holds a per-tenant
-- advisory lock and counts the tenant's admitted calls that are not yet
-- terminated. The call row already exists (it is saved before screening),
-- so the stamp, not the row, is what the next setup counts: two setups at
-- once are ordered by the lock, and a call refused or still in screening
-- never counts against the limit.
--
-- Only calls of a tenant with a limit are ever stamped; every other call
-- keeps NULL and is screened exactly as before. Safe to re-run.

ALTER TABLE calls ADD COLUMN IF NOT EXISTS limit_admitted_at TIMESTAMPTZ;

-- The count under the lock reads only this index.
CREATE INDEX IF NOT EXISTS calls_live_by_tenant ON calls (tenant_id)
    WHERE limit_admitted_at IS NOT NULL AND state <> 'Terminated';
