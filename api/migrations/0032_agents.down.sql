DROP FUNCTION IF EXISTS agent_sweep_candidates();
DROP TABLE IF EXISTS tenant_agent_settings;
DROP TABLE IF EXISTS agents;
DROP TABLE IF EXISTS agent_reason_codes;

-- Drop the principals key only if 0032 created it (its comment says so).
-- A key another change added first stays, with whatever depends on it.
DO $$
BEGIN
    IF EXISTS (
        SELECT 1 FROM pg_constraint
         WHERE conrelid = 'principals'::regclass AND conname = 'principals_tenant_id_key'
           AND obj_description(oid, 'pg_constraint') = 'added by 0032_agents'
    ) THEN
        ALTER TABLE principals DROP CONSTRAINT principals_tenant_id_key;
    END IF;
END $$;
