-- prod-readiness (task 1.4b, design D3): the endpoint-side NAT settings
-- every projected extension carries, desk phone and browser alike. The
-- engine runs behind the host's published ports and devices often sit
-- behind NAT of their own, so it must answer to a packet's source rather
-- than to the private address in a device's Contact or SDP:
-- rtp_symmetric (media), rewrite_contact and force_rport (signalling).
-- direct_media already exists (0004).
--
-- No backfill: NULL keeps Asterisk's defaults (rtp_symmetric and
-- rewrite_contact off, force_rport on), which is what a row projected
-- before this migration means. The projector reports those rows as drift
-- and `atsap-api pbx reconcile --fix` re-projects them. Trunk and
-- carrier-ingress endpoints are not written here and keep the defaults.
--
-- Column-level grants are not needed: asterisk_engine holds SELECT on the
-- whole ps_endpoints table (0004), which covers columns added later.
ALTER TABLE ps_endpoints
    ADD COLUMN rtp_symmetric VARCHAR(5),
    ADD COLUMN rewrite_contact VARCHAR(5),
    ADD COLUMN force_rport VARCHAR(5);
