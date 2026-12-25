DROP TABLE IF EXISTS ivr_schedules;
ALTER TABLE tenants DROP CONSTRAINT IF EXISTS tenants_time_zone_present_check;
ALTER TABLE tenants DROP COLUMN IF EXISTS time_zone;
