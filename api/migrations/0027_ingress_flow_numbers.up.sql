-- pbx-ivr-flow-graph task 1.6 (defect G7, D-77, D-101): a flow's number
-- is a DID of its tenant, so the shared carrier ingress attributes it
-- exactly as it does an inbound number. 0016's carrier_ingress_match
-- predates ivr_flows (0024) and read inbound_numbers only, so no carrier
-- call ever reached a flow.
--
-- ivr_flows is FORCE RLS like the tables 0016 reads; it gets the same
-- SELECT-only policy, applying only while app.ingress_lookup is 'on'.
-- The function is the only code that sets the flag, for its single
-- query, and clears it before returning. A number that is a flow in one
-- tenant and an inbound number in another behind the same address yields
-- two pairs, which the attributor refuses (ambiguity is never guessed).
CREATE POLICY ingress_lookup_ivr_flows ON ivr_flows
    FOR SELECT USING (current_setting('app.ingress_lookup', true) = 'on');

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
          AND (EXISTS (SELECT 1 FROM inbound_numbers n WHERE n.tenant_id = t.tenant_id AND n.number = dialled)
               OR EXISTS (SELECT 1 FROM ivr_flows f WHERE f.tenant_id = t.tenant_id AND f.number = dialled))
        ORDER BY t.tenant_id, t.id;
    PERFORM set_config('app.ingress_lookup', '', true);
END
$$;

REVOKE ALL ON FUNCTION carrier_ingress_match(INET, TEXT) FROM PUBLIC;
