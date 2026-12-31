import { useId, useState, type FormEvent } from "react";
import { Alert } from "../../components/Alert";
import { Modal } from "../../components/Modal";
import { TextField } from "../../components/TextField";
import { asRefusal, LISTEN_REASON_REQUIRED_TEXT, VoicemailRefusal } from "./adapter";

interface Props {
  callerLabel: string;
  onClose: () => void;
  onListen: (reason: string) => Promise<void>;
}

// ListenReasonDialog asks an administrator for an audit reason before
// minting a playback URL for someone else's voicemail (pbx-voicemail design
// D9, BR-04). Refusals stay inside the open dialog.
export function ListenReasonDialog({ callerLabel, onClose, onListen }: Props) {
  const titleId = useId();
  const [reason, setReason] = useState("");
  const [refused, setRefused] = useState<VoicemailRefusal | null>(null);
  const [busy, setBusy] = useState(false);

  async function submit(ev: FormEvent) {
    ev.preventDefault();
    const trimmed = reason.trim();
    if (trimmed === "") {
      setRefused(new VoicemailRefusal(LISTEN_REASON_REQUIRED_TEXT, "reason"));
      return;
    }
    setRefused(null);
    setBusy(true);
    try {
      await onListen(trimmed);
    } catch (err) {
      setRefused(asRefusal(err));
      setBusy(false);
    }
  }

  return (
    <Modal open onClose={() => (busy ? undefined : onClose())} labelledBy={titleId}>
      <h2 id={titleId} className="modal-title">Listen to voicemail</h2>
      <form onSubmit={(e) => void submit(e)} noValidate>
        <div className="modal-body">
          <p>{`Message from ${callerLabel}. Your reason is recorded in the audit log.`}</p>
          {refused && refused.field === null ? <Alert tone="danger" title={refused.message} focusOnMount /> : null}
          <TextField
            label="Reason"
            hint="For example, a support ticket or quality review."
            error={refused?.field === "reason" ? refused.message : null}
            value={reason}
            onChange={(e) => { setReason(e.target.value); setRefused(null); }}
            required
          />
        </div>
        <div className="modal-actions">
          <button type="button" className="button" onClick={onClose} disabled={busy}>Cancel</button>
          <button type="submit" className="button button-primary" disabled={busy}>Listen</button>
        </div>
      </form>
    </Modal>
  );
}
