-- voicemail-mwi-wiring (pbx-voicemail design D8; claimed migration
-- 0052): a mailbox's updated_at follows its messages, so the 60 s MWI
-- reconciler (voicemail_mwi_changed: updated_at > last_mwi_at) repairs
-- a failed lamp publish after a save or mark-new, a delete, a phone
-- retrieval action or a retention expiry. Before this only the deposit
-- completer touched the mailbox.
--
-- The trigger runs as the invoker under FORCE RLS: it touches only a
-- mailbox of the tenant whose transaction changed the message, and
-- nothing (no error) when the mailbox is already gone, as in a
-- mailbox-delete cascade. Notice-column updates do not count.
--
-- It never waits for the mailbox row: SKIP LOCKED. Deleting an
-- extension locks its mailbox and then its messages, while a message
-- action locks the message first; waiting here would deadlock against
-- it (#77 review). When the row is locked, the holder is an extension
-- delete (the mailbox is going away) or a deposit (which touches the
-- mailbox itself), and the path's own direct publish still runs.

CREATE OR REPLACE FUNCTION voicemail_messages_touch_mailbox()
RETURNS TRIGGER
LANGUAGE plpgsql
SET search_path = pg_catalog, public
AS $$
BEGIN
    IF TG_OP IN ('UPDATE', 'DELETE') THEN
        UPDATE voicemail_mailboxes m
        SET updated_at = GREATEST(m.updated_at, NOW())
        WHERE m.id IN (
            SELECT l.id FROM voicemail_mailboxes l
            WHERE l.tenant_id = OLD.tenant_id AND l.id = OLD.mailbox_id
            FOR NO KEY UPDATE SKIP LOCKED);
    END IF;
    IF TG_OP IN ('INSERT', 'UPDATE') THEN
        UPDATE voicemail_mailboxes m
        SET updated_at = GREATEST(m.updated_at, NOW())
        WHERE m.id IN (
            SELECT l.id FROM voicemail_mailboxes l
            WHERE l.tenant_id = NEW.tenant_id AND l.id = NEW.mailbox_id
            FOR NO KEY UPDATE SKIP LOCKED);
    END IF;
    RETURN NULL;
END
$$;
REVOKE ALL ON FUNCTION voicemail_messages_touch_mailbox() FROM PUBLIC;

-- Re-appliable (a database forced back to an older version re-runs it).
DROP TRIGGER IF EXISTS trg_voicemail_messages_touch_mailbox ON voicemail_messages;
CREATE TRIGGER trg_voicemail_messages_touch_mailbox
    AFTER INSERT OR DELETE OR UPDATE OF folder, mailbox_id ON voicemail_messages
    FOR EACH ROW EXECUTE FUNCTION voicemail_messages_touch_mailbox();
