-- Graph-only revisions (pbx-ivr-flow-graph task 3.3, design D5): a
-- revision published as a graph has no v1 form, so it stores no v1
-- columns. The two NOT NULL v1 columns become nullable; a v1 row keeps
-- them, because it is converted on read from those columns. Existing rows
-- are not rewritten. Revisions stay immutable: grants and RLS are
-- unchanged.
ALTER TABLE ivr_flow_versions ALTER COLUMN business_start_minute DROP NOT NULL;
ALTER TABLE ivr_flow_versions ALTER COLUMN business_end_minute DROP NOT NULL;
ALTER TABLE ivr_flow_versions ADD CONSTRAINT ivr_flow_versions_v1_hours_check
    CHECK (schema_version <> 1 OR (business_start_minute IS NOT NULL AND business_end_minute IS NOT NULL));
