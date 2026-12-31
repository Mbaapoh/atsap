-- Clear projected voicemail mailboxes before dropping
-- mwi_subscribe_replaces_unsolicited so Asterisk is never left with
-- mailboxes on both ps_endpoints and ps_aors without that flag (which
-- causes 500 on SUBSCRIBE).
UPDATE ps_endpoints
SET mailboxes = NULL
WHERE mailboxes LIKE 'vm\_%' ESCAPE '\';

UPDATE ps_aors
SET mailboxes = NULL
WHERE mailboxes LIKE 'vm\_%' ESCAPE '\';

ALTER TABLE ps_endpoints
    DROP COLUMN IF EXISTS mwi_subscribe_replaces_unsolicited;
