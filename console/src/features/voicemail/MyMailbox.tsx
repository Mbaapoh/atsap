import { useId, useState, type FormEvent } from "react";
import { Alert } from "../../components/Alert";
import { TextField } from "../../components/TextField";
import { useToast } from "../../components/Toast";
import { asRefusal, useVoicemailChanges, type Greetings, type MailboxView, type PinState, type VoicemailRefusal } from "./adapter";
import { PinDialog } from "./PinDialog";

export const pinLabels: Record<PinState, string> = { set: "PIN set", unset: "No PIN set", locked: "PIN locked" };

const greetingNames: [keyof Greetings, string][] = [
  ["unavailable", "Unavailable"],
  ["busy", "Busy"],
  ["name", "Name"],
  ["temporary", "Temporary"],
];

function greetingsText(g: Greetings): string {
  const recorded = greetingNames.filter(([k]) => g[k]).map(([, label]) => label);
  return recorded.length > 0 ? recorded.join(", ") : "None";
}

// MyMailbox is the owner's mailbox settings (design D10): notify email,
// the phone PIN and which greetings are recorded, with a chooser when the
// person owns several extensions.
export function MyMailbox({ mailboxes }: { mailboxes: readonly MailboxView[] }) {
  const headingId = useId();
  const chooserId = useId();
  const [chosen, setChosen] = useState(mailboxes[0]?.id ?? "");
  const mailbox = mailboxes.find((x) => x.id === chosen) ?? mailboxes[0];
  return (
    <section className="page-section" aria-labelledby={headingId}>
      <h2 id={headingId}>My mailbox</h2>
      {mailboxes.length > 1 ? (
        <div className="field">
          <label className="field-label" htmlFor={chooserId}>Mailbox</label>
          <select id={chooserId} className="input" value={mailbox?.id} onChange={(e) => setChosen(e.target.value)}>
            {mailboxes.map((x) => <option key={x.id} value={x.id}>{x.number}</option>)}
          </select>
        </div>
      ) : null}
      {/* Keyed on the saved address too, so the field shows the server's
          answer after a save. */}
      {mailbox ? <MailboxSettings key={`${mailbox.id}:${mailbox.notifyEmail}`} mailbox={mailbox} /> : null}
    </section>
  );
}

function MailboxSettings({ mailbox }: { mailbox: MailboxView }) {
  const { update, setPin } = useVoicemailChanges();
  const toast = useToast();
  const [email, setEmail] = useState(mailbox.notifyEmail);
  const [refused, setRefused] = useState<VoicemailRefusal | null>(null);
  const [busy, setBusy] = useState(false);
  const [pinOpen, setPinOpen] = useState(false);

  async function saveEmail(ev: FormEvent) {
    ev.preventDefault();
    setRefused(null);
    setBusy(true);
    try {
      await update({ id: mailbox.id, patch: { notifyEmail: email.trim() } });
      toast.show("Notify email saved.");
    } catch (err) {
      setRefused(asRefusal(err));
    } finally {
      setBusy(false);
    }
  }

  return (
    <>
      <p className="mailbox-name">{`${mailbox.number} · ${mailbox.name}`}</p>
      <dl className="facts">
        <div className="facts-row">
          <dt>Messages</dt>
          <dd>{`${String(mailbox.newCount)} new, ${String(mailbox.savedCount)} saved`}</dd>
        </div>
        <div className="facts-row">
          <dt>Greetings recorded</dt>
          <dd>{greetingsText(mailbox.greetings)}</dd>
        </div>
        <div className="facts-row">
          <dt>Phone PIN</dt>
          <dd>{pinLabels[mailbox.pin]}</dd>
        </div>
      </dl>
      {mailbox.pin === "locked" ? (
        <p>Wrong PINs were entered five times, so the PIN is locked; it unlocks after 15 minutes. A tenant administrator can reset it sooner.</p>
      ) : null}
      <button type="button" className="button" onClick={() => setPinOpen(true)}>Set phone PIN</button>

      <form onSubmit={(e) => void saveEmail(e)} noValidate>
        {refused && refused.field === null ? <Alert tone="danger" title={refused.message} focusOnMount /> : null}
        <TextField
          label="Notify email"
          hint="Where new-message notices go. Leave empty to use your sign-in email."
          type="email"
          autoComplete="email"
          error={refused?.field === "notifyEmail" ? refused.message : null}
          value={email}
          onChange={(e) => { setEmail(e.target.value); setRefused(null); }}
        />
        <button type="submit" className="button button-primary" disabled={busy}>Save notify email</button>
      </form>

      {pinOpen ? (
        <PinDialog
          mailbox={mailbox}
          reset={false}
          onClose={() => setPinOpen(false)}
          onSave={async (pin) => {
            await setPin({ extensionId: mailbox.extensionId, pin });
            toast.show("Phone PIN saved.");
            setPinOpen(false);
          }}
        />
      ) : null}
    </>
  );
}
