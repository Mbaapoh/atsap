-- Restores migration 0016's carrier_ingress_match exactly: inbound
-- numbers only.
CREATE OR REPLACE FUNCTION carrier_ingress_match(source INET, dialled TEXT)
RETURNS TABLE (tenant_id UUID, trunk_id UUID)
LANGUAGE plpgsql
SET search_path = pg_catalog, public
AS $$
BEGIN
    PERFORM set_config('app.ingress_lookup', 'on', true);
    RETURN QUERY
        SELECT t.tenant_id, t.id
        FROM carrier_trunks t
        WHERE (source = ANY (t.resolved_addresses)
               OR EXISTS (SELECT 1 FROM unnest(t.inbound_addresses) AS r WHERE source <<= r))
          AND EXISTS (SELECT 1 FROM inbound_numbers n WHERE n.tenant_id = t.tenant_id AND n.number = dialled)
        ORDER BY t.tenant_id, t.id;
    PERFORM set_config('app.ingress_lookup', '', true);
END
$$;

REVOKE ALL ON FUNCTION carrier_ingress_match(INET, TEXT) FROM PUBLIC;

DROP POLICY IF EXISTS ingress_lookup_ivr_flows ON ivr_flows;
