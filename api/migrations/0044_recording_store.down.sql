DROP FUNCTION IF EXISTS storage_kek_ids_in_use();
DROP FUNCTION IF EXISTS storage_keys_wrapped_by(TEXT, INT);
DROP FUNCTION IF EXISTS recording_spool_known(TEXT[]);
DROP FUNCTION IF EXISTS recording_handoffs_due(INT);

DROP POLICY IF EXISTS recording_scan_recording_handoffs ON recording_handoffs;
DROP POLICY IF EXISTS recording_scan_tenant_storage_keys ON tenant_storage_keys;

DROP TABLE IF EXISTS recording_handoffs;
DROP TABLE IF EXISTS tenant_storage_keys;
