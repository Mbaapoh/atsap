import { useState } from "react";
import { Alert } from "../../components/Alert";
import { PageHeader } from "../../components/PageHeader";
import { useToast } from "../../components/Toast";
import { usePermissions } from "../auth/permissions";
import { useOwnedMailboxes, useVoicemailChanges } from "./adapter";
import { MailboxAdmin } from "./MailboxAdmin";
import { MyMailbox } from "./MyMailbox";
import { SettingsDialog } from "./SettingsDialog";

const description = "Every extension has a mailbox. Callers leave messages there, and its owner hears them by phone or here.";

const noMailbox = "There is no mailbox for you. A mailbox comes with an extension assigned to you; ask a tenant administrator for one.";

// VoicemailPage (pbx-voicemail task 1.5): the owner's mailbox settings and,
// for an administrator, every mailbox and the tenant's settings. A member
// without pbx.self.voicemail is told there is no mailbox for them and no
// voicemail request is sent.
export function VoicemailPage() {
  const { selfVoicemail, administersVoicemail } = usePermissions();
  const [settingsOpen, setSettingsOpen] = useState(false);
  const { saveSettings } = useVoicemailChanges();
  const toast = useToast();
  return (
    <section className="page" aria-labelledby="page-title">
      <PageHeader
        title="Voicemail"
        description={description}
        action={administersVoicemail ? <button type="button" className="button" onClick={() => setSettingsOpen(true)}>Voicemail settings</button> : undefined}
      />
      {selfVoicemail ? <OwnMailboxes admin={administersVoicemail} /> : <p>{noMailbox}</p>}
      {administersVoicemail ? <MailboxAdmin /> : null}
      {settingsOpen ? (
        <SettingsDialog
          onClose={() => setSettingsOpen(false)}
          onSave={async (s) => {
            await saveSettings(s);
            toast.show("Voicemail settings saved.");
            setSettingsOpen(false);
          }}
        />
      ) : null}
    </section>
  );
}

// OwnMailboxes shows the caller's own mailboxes; an administrator who owns
// none sees only the list below.
function OwnMailboxes({ admin }: { admin: boolean }) {
  const owned = useOwnedMailboxes(true);
  if (owned.isPending) return <p role="status">Loading your mailbox…</p>;
  if (owned.isError) return <Alert tone="danger" title="Your mailbox could not be loaded"><p>{owned.error.message}</p></Alert>;
  if (owned.data.length > 0) return <MyMailbox mailboxes={owned.data} />;
  return admin ? null : <p>{noMailbox}</p>;
}
