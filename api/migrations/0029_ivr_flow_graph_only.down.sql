-- Restores the NOT NULL v1 hours. A graph-only revision (schema_version 2,
-- no v1 columns) gets the placeholder window 0-0: the 0026-0028 code reads
-- a v2 row from its graph and never from these columns. RLS is lifted
-- around the update (as 0014's down does) so it reaches every tenant's
-- rows; the table's grants are unchanged.
ALTER TABLE ivr_flow_versions DROP CONSTRAINT IF EXISTS ivr_flow_versions_v1_hours_check;
ALTER TABLE ivr_flow_versions NO FORCE ROW LEVEL SECURITY;
ALTER TABLE ivr_flow_versions DISABLE ROW LEVEL SECURITY;
UPDATE ivr_flow_versions SET business_start_minute = 0 WHERE business_start_minute IS NULL;
UPDATE ivr_flow_versions SET business_end_minute = 0 WHERE business_end_minute IS NULL;
ALTER TABLE ivr_flow_versions ENABLE ROW LEVEL SECURITY;
ALTER TABLE ivr_flow_versions FORCE ROW LEVEL SECURITY;
ALTER TABLE ivr_flow_versions ALTER COLUMN business_start_minute SET NOT NULL;
ALTER TABLE ivr_flow_versions ALTER COLUMN business_end_minute SET NOT NULL;
