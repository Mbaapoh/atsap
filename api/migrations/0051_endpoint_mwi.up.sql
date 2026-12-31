-- pbx-voicemail task 4.3 (design D8, SPIKE-V2; renumbered from 0047 to
-- 0051 per D-100 after 0048_self_signup landed on develop): subscribing
-- phones (such as baresip) send SUBSCRIBE for message-summary, while
-- browser endpoints rely on unsolicited NOTIFY. Setting mailboxes on both
-- ps_endpoints and ps_aors causes Asterisk to answer 500 to SUBSCRIBE
-- unless mwi_subscribe_replaces_unsolicited = 'yes'.
--
-- ps_endpoints.mailboxes already exists (0004) and ps_aors.mailboxes
-- already exists (0006). Column-level grants are not needed:
-- asterisk_engine holds SELECT on the whole ps_endpoints and ps_aors
-- tables (0004), which covers columns added later.
ALTER TABLE ps_endpoints
    ADD COLUMN IF NOT EXISTS mwi_subscribe_replaces_unsolicited VARCHAR(5);

-- Idempotent backfill for extensions projected before this migration so
-- existing phones and browser endpoints receive MWI without waiting for a
-- manual `atsap-api pbx reconcile --fix`. voicemail_mailboxes is FORCE RLS
-- (0036) and migrations run as atsapbx_app (NOBYPASSRLS) with no
-- app.tenant_id set, so RLS is lifted inside this migration transaction
-- (the pattern 0036 uses for extensions) and restored immediately after.
ALTER TABLE voicemail_mailboxes NO FORCE ROW LEVEL SECURITY;
ALTER TABLE voicemail_mailboxes DISABLE ROW LEVEL SECURITY;

UPDATE ps_endpoints e
SET mailboxes = 'vm_' || replace(m.id::text, '-', ''),
    mwi_subscribe_replaces_unsolicited = 'yes'
FROM voicemail_mailboxes m
WHERE e.id = 'e_' || replace(m.extension_id::text, '-', '')
  AND (
      e.mailboxes IS DISTINCT FROM ('vm_' || replace(m.id::text, '-', ''))
      OR e.mwi_subscribe_replaces_unsolicited IS DISTINCT FROM 'yes'
  );

UPDATE ps_aors a
SET mailboxes = 'vm_' || replace(m.id::text, '-', '')
FROM voicemail_mailboxes m
WHERE a.id = 'e_' || replace(m.extension_id::text, '-', '')
  AND a.mailboxes IS DISTINCT FROM ('vm_' || replace(m.id::text, '-', ''));

ALTER TABLE voicemail_mailboxes ENABLE ROW LEVEL SECURITY;
ALTER TABLE voicemail_mailboxes FORCE ROW LEVEL SECURITY;
