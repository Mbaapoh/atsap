-- voicemail-mwi-wiring (pbx-voicemail design D8; claimed migration
-- 0052): a mailbox's updated_at follows its messages, so the 60 s MWI
-- reconciler (voicemail_mwi_changed: updated_at > last_mwi_at) sees
-- every count change: a deposit, a save or mark-new, a delete, a
-- retention expiry. Before this, only RunCountChange touched the
-- mailbox, and nothing called it, so a missed publish (or a deposit,
-- which never publishes) left the phone lamp wrong until a restart.
--
-- The trigger runs as the invoker under FORCE RLS: it updates only a
-- mailbox of the tenant whose transaction changed the message, and
-- touches nothing (no error) when the mailbox is already gone, as in a
-- mailbox-delete cascade. Changes to notice columns do not count.

CREATE FUNCTION voicemail_messages_touch_mailbox()
RETURNS TRIGGER
LANGUAGE plpgsql
SET search_path = pg_catalog, public
AS $$
BEGIN
    IF TG_OP IN ('UPDATE', 'DELETE') THEN
        UPDATE voicemail_mailboxes
        SET updated_at = GREATEST(updated_at, NOW())
        WHERE tenant_id = OLD.tenant_id AND id = OLD.mailbox_id;
    END IF;
    IF TG_OP IN ('INSERT', 'UPDATE') THEN
        UPDATE voicemail_mailboxes
        SET updated_at = GREATEST(updated_at, NOW())
        WHERE tenant_id = NEW.tenant_id AND id = NEW.mailbox_id;
    END IF;
    RETURN NULL;
END
$$;
REVOKE ALL ON FUNCTION voicemail_messages_touch_mailbox() FROM PUBLIC;

CREATE TRIGGER trg_voicemail_messages_touch_mailbox
    AFTER INSERT OR DELETE OR UPDATE OF folder, mailbox_id ON voicemail_messages
    FOR EACH ROW EXECUTE FUNCTION voicemail_messages_touch_mailbox();
