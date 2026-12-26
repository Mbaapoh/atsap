-- softphone-keypad-ringtone (task 2.1, R7): a WEBRTC endpoint sends DTMF
-- as RFC 4733 telephone-events, so the engine must say so explicitly.
-- NULL keeps the engine default, which is what a SIP endpoint holds.
--
-- No grant needed: asterisk_engine holds SELECT on the whole ps_endpoints
-- table (0004), which covers columns added later.
ALTER TABLE ps_endpoints
    ADD COLUMN dtmf_mode TEXT;
