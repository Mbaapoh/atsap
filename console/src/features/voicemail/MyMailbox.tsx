import { useId, useState, type FormEvent } from "react";
import { Alert } from "../../components/Alert";
import { ConfirmDialog } from "../../components/ConfirmDialog";
import { TextField } from "../../components/TextField";
import { useToast } from "../../components/Toast";
import {
  asRefusal,
  useVoicemailChanges,
  type GreetingKind,
  type Greetings,
  type MailboxView,
  type PinState,
  type VoicemailRefusal,
} from "./adapter";
import { MessagesPanel } from "./MessagesPanel";
import { PinDialog } from "./PinDialog";

export const pinLabels: Record<PinState, string> = { set: "PIN set", unset: "No PIN set", locked: "PIN locked" };

const greetingNames: [GreetingKind, string][] = [
  ["unavailable", "Unavailable"],
  ["busy", "Busy"],
  ["name", "Name"],
  ["temporary", "Temporary"],
];

function greetingsText(g: Greetings): string {
  const recorded = greetingNames.filter(([k]) => g[k]).map(([, label]) => label);
  return recorded.length > 0 ? recorded.join(", ") : "None";
}

// MyMailbox is the owner's mailbox settings and messages (design D10):
// New/Saved messages, notify email, the phone PIN, and recorded greetings
// (with the temporary override flag and per-greeting Delete), with a chooser
// when the person owns several extensions.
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
      {mailbox ? (
        <>
          <MailboxSettings key={`${mailbox.id}:${mailbox.notifyEmail}`} mailbox={mailbox} />
          <MessagesPanel key={`msgs:${mailbox.id}`} mailbox={mailbox} isOwner />
        </>
      ) : null}
    </section>
  );
}

function MailboxSettings({ mailbox }: { mailbox: MailboxView }) {
  const { update, setPin, deleteGreeting } = useVoicemailChanges();
  const toast = useToast();
  const [email, setEmail] = useState(mailbox.notifyEmail);
  const [refused, setRefused] = useState<VoicemailRefusal | null>(null);
  const [busy, setBusy] = useState(false);
  const [pinOpen, setPinOpen] = useState(false);
  const [deleteKind, setDeleteKind] = useState<{ kind: GreetingKind; label: string } | null>(null);
  const [greetingError, setGreetingError] = useState<string | null>(null);

  const recordedGreetings = greetingNames.filter(([k]) => mailbox.greetings[k]);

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

  async function confirmDeleteGreeting() {
    if (!deleteKind) return;
    const target = deleteKind;
    setGreetingError(null);
    setBusy(true);
    try {
      await deleteGreeting({ mailboxId: mailbox.id, kind: target.kind });
      setDeleteKind(null);
      toast.show(`${target.label} greeting deleted.`);
    } catch (err) {
      setDeleteKind(null);
      setGreetingError(asRefusal(err).message);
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

      {mailbox.greetings.temporary ? (
        <Alert tone="info" title="Temporary greeting is active and overrides all other greetings until deleted." />
      ) : null}
      {greetingError ? <Alert tone="danger" title={greetingError} focusOnMount /> : null}
      {recordedGreetings.length > 0 ? (
        <ul className="vm-greetings" aria-label="Recorded greetings">
          {recordedGreetings.map(([kind, label]) => (
            <li key={kind} className="vm-greeting-row">
              <span>
                {label}
                {kind === "temporary" ? " (overrides other greetings)" : ""}
              </span>
              <button
                type="button"
                className="button button-danger"
                disabled={busy}
                aria-label={`Delete ${label} greeting`}
                onClick={() => setDeleteKind({ kind, label })}
              >
                Delete
              </button>
            </li>
          ))}
        </ul>
      ) : null}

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

      <ConfirmDialog
        open={deleteKind !== null}
        title={deleteKind ? `Delete ${deleteKind.label} greeting?` : "Delete greeting?"}
        confirmLabel="Delete greeting"
        destructive
        busy={busy}
        onCancel={() => setDeleteKind(null)}
        onConfirm={() => void confirmDeleteGreeting()}
      >
        {deleteKind ? <p>{`Remove the recorded ${deleteKind.label.toLowerCase()} greeting? You can re-record it by phone.`}</p> : null}
      </ConfirmDialog>
    </>
  );
}
