import { useId, useRef, useState, type FormEvent } from "react";
import { flushSync } from "react-dom";
import { Alert } from "../../components/Alert";
import { Modal } from "../../components/Modal";
import { TextField } from "../../components/TextField";
import { asRefusal, useVoicemailSettings, type VoicemailRefusal, type VoicemailSettings } from "./adapter";

interface Props {
  onClose: () => void;
  // onSave replaces the settings whole; it throws what the dialog shows.
  onSave: (s: VoicemailSettings) => Promise<void>;
}

// SettingsDialog is the tenant's Voicemail settings (retention, link days,
// the PIN on the mailbox's own phone). The form is built once the settings
// are read.
export function SettingsDialog({ onClose, onSave }: Props) {
  const titleId = useId();
  const settings = useVoicemailSettings();
  return (
    <Modal open onClose={onClose} labelledBy={titleId}>
      <h2 id={titleId} className="modal-title">Voicemail settings</h2>
      {settings.data ? (
        <SettingsForm initial={settings.data} onClose={onClose} onSave={onSave} />
      ) : (
        <>
          <div className="modal-body">
            {settings.isError ? (
              <Alert tone="danger" title="The settings could not be loaded"><p>{settings.error.message}</p></Alert>
            ) : (
              <p role="status">Loading the settings…</p>
            )}
          </div>
          <div className="modal-actions">
            <button type="button" className="button" onClick={onClose}>Cancel</button>
          </div>
        </>
      )}
    </Modal>
  );
}

function SettingsForm({ initial, onClose, onSave }: Props & { initial: VoicemailSettings }) {
  const formRef = useRef<HTMLFormElement>(null);
  const [retention, setRetention] = useState(String(initial.retentionDays));
  const [linkDays, setLinkDays] = useState(String(initial.emailLinkDays));
  const [requirePin, setRequirePin] = useState(initial.requirePinOwnDevice);
  const [refused, setRefused] = useState<VoicemailRefusal | null>(null);
  const [busy, setBusy] = useState(false);

  async function submit(ev: FormEvent) {
    ev.preventDefault();
    setRefused(null);
    setBusy(true);
    try {
      await onSave({ retentionDays: Math.trunc(Number(retention)), emailLinkDays: Math.trunc(Number(linkDays)), requirePinOwnDevice: requirePin });
    } catch (err) {
      const r = asRefusal(err);
      flushSync(() => { setRefused(r); setBusy(false); });
      if (r.field) formRef.current?.querySelector<HTMLElement>(`[data-field="${r.field}"]`)?.focus();
    }
  }

  const fieldError = (f: string) => (refused?.field === f ? refused.message : null);

  return (
    <form ref={formRef} onSubmit={(e) => void submit(e)} noValidate>
      <div className="modal-body">
        {refused && refused.field === null ? <Alert tone="danger" title={refused.message} focusOnMount /> : null}
        <TextField
          label="Keep messages for (days)"
          hint="7 to 3650. Older messages are deleted."
          type="number"
          data-field="retentionDays"
          error={fieldError("retentionDays")}
          value={retention}
          onChange={(e) => { setRetention(e.target.value); setRefused(null); }}
        />
        <TextField
          label="Message links last (days)"
          hint="1 to 30. How long the link in a notice email opens its message."
          type="number"
          data-field="emailLinkDays"
          error={fieldError("emailLinkDays")}
          value={linkDays}
          onChange={(e) => { setLinkDays(e.target.value); setRefused(null); }}
        />
        <label className="choice">
          <input type="checkbox" checked={requirePin} onChange={(e) => { setRequirePin(e.target.checked); setRefused(null); }} />
          Ask for the PIN on the mailbox&apos;s own phone
        </label>
      </div>
      <div className="modal-actions">
        <button type="button" className="button" onClick={onClose} disabled={busy}>Cancel</button>
        <button type="submit" className="button button-primary" disabled={busy}>Save settings</button>
      </div>
    </form>
  );
}
