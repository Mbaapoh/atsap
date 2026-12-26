ALTER TABLE ps_endpoints
    DROP COLUMN IF EXISTS rtp_timeout_hold,
    DROP COLUMN IF EXISTS rtp_timeout;
