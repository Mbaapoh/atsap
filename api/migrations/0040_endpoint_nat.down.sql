ALTER TABLE ps_endpoints
    DROP COLUMN IF EXISTS force_rport,
    DROP COLUMN IF EXISTS rewrite_contact,
    DROP COLUMN IF EXISTS rtp_symmetric;
