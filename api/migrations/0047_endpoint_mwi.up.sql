-- pbx-voicemail task 4.3 (design D8, SPIKE-V2): subscribing phones
-- (such as baresip) send SUBSCRIBE for message-summary, while browser
-- endpoints rely on unsolicited NOTIFY. Setting mailboxes on both
-- ps_endpoints and ps_aors causes Asterisk to answer 500 to SUBSCRIBE
-- unless mwi_subscribe_replaces_unsolicited = 'yes'.
--
-- ps_endpoints.mailboxes already exists (0004) and ps_aors.mailboxes
-- already exists (0006). Column-level grants are not needed:
-- asterisk_engine holds SELECT on the whole ps_endpoints and ps_aors
-- tables (0004), which covers columns added later.
ALTER TABLE ps_endpoints
    ADD COLUMN IF NOT EXISTS mwi_subscribe_replaces_unsolicited VARCHAR(5);
