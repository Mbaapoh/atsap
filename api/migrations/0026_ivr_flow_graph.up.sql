-- IVR flow graph (D-91, pbx-ivr-flow-graph design D5): a revision is stored
-- whole as a versioned graph. Rows written before this migration are
-- schema_version 1 with no graph; they are converted on read and never
-- rewritten. New publishes write schema_version 2 with the graph. The v1
-- columns stay readable. Revisions remain immutable: the app role keeps
-- SELECT and INSERT only, and RLS is unchanged.
ALTER TABLE ivr_flow_versions ADD COLUMN schema_version INT NOT NULL DEFAULT 1;
ALTER TABLE ivr_flow_versions ADD COLUMN graph JSONB;
ALTER TABLE ivr_flow_versions ADD CONSTRAINT ivr_flow_versions_schema_version_check
    CHECK (schema_version >= 1);
-- A v1 row has no graph; every later version carries one.
ALTER TABLE ivr_flow_versions ADD CONSTRAINT ivr_flow_versions_graph_present_check
    CHECK ((schema_version = 1) = (graph IS NULL));
ALTER TABLE ivr_flow_versions ADD CONSTRAINT ivr_flow_versions_graph_object_check
    CHECK (graph IS NULL OR jsonb_typeof(graph) = 'object');
