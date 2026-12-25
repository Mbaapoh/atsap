-- Drops the graph. A v2 row keeps its v1 columns, which the store writes
-- alongside the graph, so the 0025 code still reads it.
ALTER TABLE ivr_flow_versions DROP CONSTRAINT IF EXISTS ivr_flow_versions_graph_object_check;
ALTER TABLE ivr_flow_versions DROP CONSTRAINT IF EXISTS ivr_flow_versions_graph_present_check;
ALTER TABLE ivr_flow_versions DROP CONSTRAINT IF EXISTS ivr_flow_versions_schema_version_check;
ALTER TABLE ivr_flow_versions DROP COLUMN IF EXISTS graph;
ALTER TABLE ivr_flow_versions DROP COLUMN IF EXISTS schema_version;
