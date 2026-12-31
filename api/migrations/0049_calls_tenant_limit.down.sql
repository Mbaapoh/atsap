DROP INDEX IF EXISTS calls_live_by_tenant;
ALTER TABLE calls DROP COLUMN IF EXISTS limit_admitted_boot;
ALTER TABLE calls DROP COLUMN IF EXISTS limit_admitted_at;
