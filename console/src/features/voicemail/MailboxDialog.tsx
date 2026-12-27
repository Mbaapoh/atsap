import { useId, useRef, useState, type FormEvent } from "react";
import { flushSync } from "react-dom";
import { Alert } from "../../components/Alert";
import { Modal } from "../../components/Modal";
import { TextField } from "../../components/TextField";
import { asRefusal, type MailboxPatch, type MailboxView, type VoicemailRefusal } from "./adapter";

interface Props {
  mailbox: MailboxView;
  onClose: () => void;
  // onSave sends the change; it throws what the dialog shows.
  onSave: (patch: MailboxPatch) => Promise<void>;
}

// MailboxDialog is the administrator's edit of one mailbox: enabled, the
// notify email and the two limits (design D9). A refusal stays in the open
// dialog, on the field it names.
export function MailboxDialog({ mailbox, onClose, onSave }: Props) {
  const titleId = useId();
  const formRef = useRef<HTMLFormElement>(null);
  const [enabled, setEnabled] = useState(mailbox.enabled);
  const [email, setEmail] = useState(mailbox.notifyEmail);
  const [maxMessages, setMaxMessages] = useState(String(mailbox.maxMessages));
  const [maxSeconds, setMaxSeconds] = useState(String(mailbox.maxMessageSeconds));
  const [refused, setRefused] = useState<VoicemailRefusal | null>(null);
  const [busy, setBusy] = useState(false);

  async function submit(ev: FormEvent) {
    ev.preventDefault();
    setRefused(null);
    setBusy(true);
    try {
      await onSave({ enabled, notifyEmail: email.trim(), maxMessages: Math.trunc(Number(maxMessages)), maxMessageSeconds: Math.trunc(Number(maxSeconds)) });
    } catch (err) {
      const r = asRefusal(err);
      flushSync(() => { setRefused(r); setBusy(false); });
      if (r.field) formRef.current?.querySelector<HTMLElement>(`[data-field="${r.field}"]`)?.focus();
    }
  }

  const fieldError = (f: string) => (refused?.field === f ? refused.message : null);
  const changed = () => setRefused(null);

  return (
    <Modal open onClose={() => (busy ? undefined : onClose())} labelledBy={titleId}>
      <h2 id={titleId} className="modal-title">{`Edit mailbox ${mailbox.number}`}</h2>
      <form ref={formRef} onSubmit={(e) => void submit(e)} noValidate>
        <div className="modal-body">
          {refused && refused.field === null ? <Alert tone="danger" title={refused.message} focusOnMount /> : null}
          <label className="choice">
            <input type="checkbox" checked={enabled} onChange={(e) => { setEnabled(e.target.checked); changed(); }} />
            Mailbox enabled
          </label>
          <TextField
            label="Notify email"
            hint="Where new-message notices go. Empty: the owner's sign-in email."
            type="email"
            data-field="notifyEmail"
            error={fieldError("notifyEmail")}
            value={email}
            onChange={(e) => { setEmail(e.target.value); changed(); }}
          />
          <TextField
            label="Maximum messages"
            hint="10 to 1000."
            type="number"
            data-field="maxMessages"
            error={fieldError("maxMessages")}
            value={maxMessages}
            onChange={(e) => { setMaxMessages(e.target.value); changed(); }}
          />
          <TextField
            label="Maximum message length (seconds)"
            hint="10 to 600."
            type="number"
            data-field="maxMessageSeconds"
            error={fieldError("maxMessageSeconds")}
            value={maxSeconds}
            onChange={(e) => { setMaxSeconds(e.target.value); changed(); }}
          />
        </div>
        <div className="modal-actions">
          <button type="button" className="button" onClick={onClose} disabled={busy}>Cancel</button>
          <button type="submit" className="button button-primary" disabled={busy}>Save mailbox</button>
        </div>
      </form>
    </Modal>
  );
}
