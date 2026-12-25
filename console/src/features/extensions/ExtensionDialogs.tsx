import { useId, useState, type FormEvent } from "react";
import { toApiError } from "../../api/errors";
import { DeviceType, OutboundClass } from "../../api/gen/atsapbx/v1/pbx_pb";
import { Alert } from "../../components/Alert";
import { ConfirmDialog } from "../../components/ConfirmDialog";
import { Modal } from "../../components/Modal";
import { TextField } from "../../components/TextField";
import { useToast } from "../../components/Toast";
import { ExtensionInUse, useExtensionChanges, type Credentials, type ExtensionRow } from "./adapter";
import { deviceLabel, outboundLabel } from "./copy";

function failureText(err: unknown, action: string): string {
  const e = toApiError(err);
  if (e.kind === "forbidden") return `Your role cannot ${action} extensions.`;
  if (e.kind === "not-found") return "This extension no longer exists. It may have been removed.";
  return e.message;
}

// inUseText names the flows that still route to the extension, so the
// administrator knows which to change before deleting it.
function inUseText(number: string, flows: readonly string[]): string {
  if (flows.length === 0) return `Extension ${number} is still used by a call flow. Change that flow first, then delete it.`;
  const which = flows.length === 1 ? "the call flow" : "the call flows";
  const those = flows.length === 1 ? "that flow" : "those flows";
  return `Extension ${number} is still used by ${which} ${flows.join(", ")}. Change ${those} first, then delete it.`;
}

// EditExtensionDialog changes the name and device type. The number is the
// extension's identity in this tenant and is not edited (UpdateExtension
// carries no number).
// The form is mounted only while an extension is being edited, and anew
// for each, so it starts from that extension with no reset effect.
export function EditExtensionDialog({ extension, onClose }: { extension: ExtensionRow | null; onClose: () => void }) {
  if (extension === null) return null;
  return <EditExtensionForm key={extension.id} extension={extension} onClose={onClose} />;
}

function EditExtensionForm({ extension, onClose }: { extension: ExtensionRow; onClose: () => void }) {
  const titleId = useId();
  const deviceId = useId();
  const outboundId = useId();
  const { update } = useExtensionChanges();
  const toast = useToast();
  const [name, setName] = useState(extension.name);
  const [device, setDevice] = useState<DeviceType>(extension.device === DeviceType.UNSPECIFIED ? DeviceType.SIP : extension.device);
  const [outbound, setOutbound] = useState<OutboundClass>(extension.outbound);
  const [nameError, setNameError] = useState<string | null>(null);
  const [failure, setFailure] = useState<string | null>(null);
  const [busy, setBusy] = useState(false);


  async function onSubmit(ev: FormEvent) {
    ev.preventDefault();
    if (!extension) return;
    const trimmed = name.trim();
    if (!trimmed || trimmed.length > 100) {
      setNameError(!trimmed ? "Enter a name, like Reception." : "Use at most 100 characters.");
      return;
    }
    setBusy(true);
    setFailure(null);
    try {
      await update({ id: extension.id, name: trimmed, device, outbound });
      toast.show(`Extension ${extension.number} updated.`);
      onClose();
    } catch (err) {
      setFailure(failureText(err, "change"));
    } finally {
      setBusy(false);
    }
  }

  return (
    <Modal open={extension !== null} onClose={() => (busy ? undefined : onClose())} labelledBy={titleId}>
      <h2 id={titleId} className="modal-title">
        Edit extension {extension?.number}
      </h2>
      <form onSubmit={(e) => void onSubmit(e)} noValidate>
        <div className="modal-body">
          {failure ? <Alert tone="danger" title={failure} focusOnMount /> : null}
          <TextField label="Name" autoComplete="off" value={name} onChange={(e) => setName(e.target.value)} error={nameError} required />
          <div className="field">
            <label className="field-label" htmlFor={deviceId}>
              Device
            </label>
            <select id={deviceId} className="input" value={device} onChange={(e) => setDevice(Number(e.target.value))}>
              <option value={DeviceType.SIP}>{deviceLabel[DeviceType.SIP]}</option>
              <option value={DeviceType.WEBRTC}>{deviceLabel[DeviceType.WEBRTC]}</option>
            </select>
          </div>
          <div className="field">
            <label className="field-label" htmlFor={outboundId}>
              Outbound calling
            </label>
            <select id={outboundId} className="input" value={outbound} onChange={(e) => setOutbound(Number(e.target.value))}>
              <option value={OutboundClass.INTERNAL}>{outboundLabel[OutboundClass.INTERNAL]}</option>
              <option value={OutboundClass.NATIONAL}>{outboundLabel[OutboundClass.NATIONAL]}</option>
              <option value={OutboundClass.INTERNATIONAL}>{outboundLabel[OutboundClass.INTERNATIONAL]}</option>
            </select>
          </div>
        </div>
        <div className="modal-actions">
          <button type="button" className="button" onClick={onClose} disabled={busy}>
            Cancel
          </button>
          <button type="submit" className="button button-primary" disabled={busy}>
            Save changes
          </button>
        </div>
      </form>
    </Modal>
  );
}

// RotateSecretDialog confirms issuing a new SIP password; the old one stops
// working at once, so the phone needs the new one to register again.
export function RotateSecretDialog({ extension, onClose, onRotated }: { extension: ExtensionRow | null; onClose: () => void; onRotated: (c: Credentials) => void }) {
  const { rotate } = useExtensionChanges();
  const [busy, setBusy] = useState(false);
  const [failure, setFailure] = useState<string | null>(null);

  async function onConfirm() {
    if (!extension) return;
    setBusy(true);
    setFailure(null);
    try {
      const credentials = await rotate(extension.id);
      onClose();
      onRotated(credentials);
    } catch (err) {
      setFailure(failureText(err, "rotate passwords of"));
    } finally {
      setBusy(false);
    }
  }

  return (
    <ConfirmDialog
      open={extension !== null}
      title={`Rotate the SIP password of extension ${extension?.number ?? ""}?`}
      confirmLabel="Rotate password"
      destructive
      busy={busy}
      onConfirm={() => void onConfirm()}
      onCancel={() => {
        setFailure(null);
        onClose();
      }}
    >
      {failure ? (
        <Alert tone="danger" title={failure} focusOnMount />
      ) : (
        <p>The current password stops working at once. The phone stops registering until it is given the new one, which you will be shown once.</p>
      )}
    </ConfirmDialog>
  );
}

// DeleteExtensionDialog confirms deleting. Deprovisioning is immediate,
// and the server removes the extension's inbound numbers with it.
export function DeleteExtensionDialog({ extension, onClose }: { extension: ExtensionRow | null; onClose: () => void }) {
  const { remove } = useExtensionChanges();
  const toast = useToast();
  const [busy, setBusy] = useState(false);
  const [failure, setFailure] = useState<string | null>(null);

  async function onConfirm() {
    if (!extension) return;
    setBusy(true);
    setFailure(null);
    try {
      await remove(extension.id);
      toast.show(`Extension ${extension.number} deleted.`);
      onClose();
    } catch (err) {
      setFailure(err instanceof ExtensionInUse ? inUseText(extension.number, err.flows) : failureText(err, "delete"));
    } finally {
      setBusy(false);
    }
  }

  return (
    <ConfirmDialog
      open={extension !== null}
      title={`Delete extension ${extension?.number ?? ""}?`}
      confirmLabel="Delete extension"
      destructive
      busy={busy}
      onConfirm={() => void onConfirm()}
      onCancel={() => {
        setFailure(null);
        onClose();
      }}
    >
      {failure ? (
        <Alert tone="danger" title={failure} focusOnMount />
      ) : (
        <p>Its phone stops working at once, and any inbound numbers assigned to it are removed. This cannot be undone.</p>
      )}
    </ConfirmDialog>
  );
}
