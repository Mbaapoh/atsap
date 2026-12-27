import { useId, useState, type FormEvent } from "react";
import { Alert } from "../../components/Alert";
import { Modal } from "../../components/Modal";
import { TextField } from "../../components/TextField";
import { asRefusal, type MailboxView, type VoicemailRefusal } from "./adapter";

interface Props {
  mailbox: MailboxView;
  // reset: an administrator setting someone else's PIN, which also clears
  // a lock (design D9).
  reset: boolean;
  onClose: () => void;
  // onSave sends the PIN; it throws what the dialog shows.
  onSave: (pin: string) => Promise<void>;
}

// PinDialog sets an extension's phone PIN, entered twice and never shown:
// both fields are password inputs, and nothing keeps the value after the
// dialog closes.
export function PinDialog({ mailbox, reset, onClose, onSave }: Props) {
  const titleId = useId();
  const [pin, setPin] = useState("");
  const [again, setAgain] = useState("");
  const [mismatch, setMismatch] = useState(false);
  const [refused, setRefused] = useState<VoicemailRefusal | null>(null);
  const [busy, setBusy] = useState(false);

  async function submit(ev: FormEvent) {
    ev.preventDefault();
    if (pin !== again) {
      setMismatch(true);
      return;
    }
    setRefused(null);
    setBusy(true);
    try {
      await onSave(pin);
    } catch (err) {
      setRefused(asRefusal(err));
      setBusy(false);
    }
  }

  return (
    <Modal open onClose={() => (busy ? undefined : onClose())} labelledBy={titleId}>
      <h2 id={titleId} className="modal-title">{`Set phone PIN for ${mailbox.number}`}</h2>
      <form onSubmit={(e) => void submit(e)} noValidate>
        <div className="modal-body">
          {refused && refused.field === null ? <Alert tone="danger" title={refused.message} focusOnMount /> : null}
          <p>
            {reset
              ? "The new PIN works at once on the phone, and setting it clears the lock after wrong PINs."
              : "The PIN opens your mailbox from a phone. It is never shown again."}
          </p>
          <TextField
            label="New PIN"
            hint="4 to 10 digits; not a run such as 1234, one repeated digit or the extension number."
            type="password"
            inputMode="numeric"
            autoComplete="new-password"
            error={refused?.field === "pin" ? refused.message : null}
            value={pin}
            onChange={(e) => { setPin(e.target.value); setRefused(null); setMismatch(false); }}
          />
          <TextField
            label="Enter the PIN again"
            type="password"
            inputMode="numeric"
            autoComplete="new-password"
            error={mismatch ? "The PINs do not match" : null}
            value={again}
            onChange={(e) => { setAgain(e.target.value); setMismatch(false); }}
          />
        </div>
        <div className="modal-actions">
          <button type="button" className="button" onClick={onClose} disabled={busy}>Cancel</button>
          <button type="submit" className="button button-primary" disabled={busy}>Save PIN</button>
        </div>
      </form>
    </Modal>
  );
}
