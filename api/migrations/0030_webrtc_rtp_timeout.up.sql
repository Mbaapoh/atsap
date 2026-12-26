-- softphone-call-presence (task 2.2, design D3): a WEBRTC endpoint bounds
-- how long a call may stay up with no media from the browser, so the
-- engine ends a vanished browser leg and releases the far end. Asterisk's
-- default is 0 (never). NULL keeps that default, which is what a SIP
-- endpoint holds.
--
-- Column-level grants are not needed: asterisk_engine holds SELECT on the
-- whole ps_endpoints table (0004), which covers columns added later.
ALTER TABLE ps_endpoints
    ADD COLUMN rtp_timeout INTEGER,
    ADD COLUMN rtp_timeout_hold INTEGER;
