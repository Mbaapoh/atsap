import { useId, useRef, useState, type FormEvent } from "react";
import { flushSync } from "react-dom";
import { Alert } from "../../components/Alert";
import { DataTable, type Column } from "../../components/DataTable";
import { Modal } from "../../components/Modal";
import { TextField } from "../../components/TextField";
import { useToast } from "../../components/Toast";
import { describeFailure, QueueRefusal, useMemberChanges, usePeople, useQueueMembers, type Member, type QueueField } from "./adapter";

interface Refused {
  message: string;
  field: QueueField | null;
}

interface Props {
  queueId: string;
  queueName: string;
  // canEdit shows the controls that change members (pbx.queue.write).
  canEdit: boolean;
  onClose: () => void;
}

// MembersDialog lists a queue's members by position and, for an
// administrator, adds, changes and removes them. A refusal stays in the
// dialog, on the field it names or in an alert.
export function MembersDialog({ queueId, queueName, canEdit, onClose }: Props) {
  const titleId = useId();
  const personId = useId();
  const formRef = useRef<HTMLFormElement>(null);
  const detail = useQueueMembers(queueId);
  const people = usePeople(canEdit);
  const { add, update, remove } = useMemberChanges(queueId);
  const toast = useToast();
  const members = detail.data?.members ?? [];
  const [editing, setEditing] = useState<string | null>(null);
  const [person, setPerson] = useState("");
  // position null follows the next free one until the person types.
  const [position, setPosition] = useState<string | null>(null);
  const [penalty, setPenalty] = useState("0");
  const [enabled, setEnabled] = useState(true);
  const [refused, setRefused] = useState<Refused | null>(null);
  const [busy, setBusy] = useState(false);

  const nextPosition = String(members.reduce((n, m) => Math.max(n, m.position), 0) + 1);

  function reset() {
    setEditing(null);
    setPerson("");
    setPosition(null);
    setPenalty("0");
    setEnabled(true);
    setRefused(null);
  }

  function show(r: Refused) {
    flushSync(() => setRefused(r));
    if (r.field) formRef.current?.querySelector<HTMLElement>(`[data-field="${r.field}"]`)?.focus();
  }

  // run performs one change and shows its refusal where it happened.
  async function run(work: () => Promise<void>, done: string): Promise<boolean> {
    setBusy(true);
    setRefused(null);
    try {
      await work();
      toast.show(done);
      return true;
    } catch (err) {
      show(err instanceof QueueRefusal ? err : { message: describeFailure(err), field: null });
      return false;
    } finally {
      setBusy(false);
    }
  }

  async function submit(ev: FormEvent) {
    ev.preventDefault();
    if (person === "") return show({ message: "Choose a person", field: "person" });
    const input = { principalId: person, position: Math.trunc(Number(position ?? nextPosition)) || 0, penalty: Math.trunc(Number(penalty)) || 0, enabled };
    const name = people.data?.find((p) => p.principalId === person)?.name ?? members.find((m) => m.principalId === person)?.name ?? "Member";
    const ok = await run(() => (editing ? update(input) : add(input)), editing ? `${name} saved.` : `${name} added.`);
    if (ok) reset();
    return undefined;
  }

  function startEdit(m: Member) {
    setEditing(m.principalId);
    setPerson(m.principalId);
    setPosition(String(m.position));
    setPenalty(String(m.penalty));
    setEnabled(m.enabled);
    setRefused(null);
  }

  function onRemove(m: Member) {
    if (!window.confirm(`Remove ${m.name} from ${queueName}? A call they are on continues.`)) return;
    void run(() => remove(m.principalId), `${m.name} removed.`);
  }

  const fieldError = (f: QueueField) => (refused?.field === f ? refused.message : null);
  const clear = () => setRefused(null);

  const columns: Column<Member>[] = [
    { key: "position", header: "Order", render: (m) => m.position, numeric: true },
    { key: "name", header: "Name", render: (m) => m.name },
    { key: "penalty", header: "Penalty", render: (m) => m.penalty, numeric: true },
    { key: "state", header: "State", render: (m) => (m.enabled ? "Enabled" : "Disabled") },
  ];

  return (
    <Modal open onClose={() => (busy ? undefined : onClose())} labelledBy={titleId} className="modal flow-dialog">
      <h2 id={titleId} className="modal-title">Members of {queueName}</h2>
      <div className="modal-body">
        {refused && refused.field === null ? <Alert tone="danger" title={refused.message} focusOnMount /> : null}
        {detail.isPending ? <p role="status">Loading members…</p> : null}
        {detail.isError ? <Alert tone="danger" title="Members could not be loaded"><p>{detail.error.message}</p></Alert> : null}
        {detail.data ? (
          <DataTable
            caption={`Members of ${queueName}`}
            captionHidden
            columns={columns}
            rows={members}
            rowKey={(m) => m.principalId}
            rowActions={
              canEdit
                ? (m) => (
                    <div className="row-actions">
                      <button type="button" className="button" aria-label={`Edit ${m.name}`} disabled={busy} onClick={() => startEdit(m)}>Edit</button>
                      <button type="button" className="button button-danger" aria-label={`Remove ${m.name}`} disabled={busy} onClick={() => onRemove(m)}>Remove</button>
                    </div>
                  )
                : undefined
            }
            empty={<p>No members yet.</p>}
          />
        ) : null}
        {canEdit ? (
          <form ref={formRef} aria-label="Add or change a member" onSubmit={(e) => void submit(e)} noValidate>
            <div className="field">
              <label className="field-label" htmlFor={personId}>Person</label>
              <select
                id={personId}
                data-field="person"
                className="input"
                value={person}
                disabled={editing !== null}
                aria-invalid={fieldError("person") ? true : undefined}
                aria-describedby={fieldError("person") ? `${personId}-error` : undefined}
                onChange={(e) => { setPerson(e.target.value); clear(); }}
              >
                <option value="">Choose a person</option>
                {(people.data ?? []).map((p) => <option key={p.principalId} value={p.principalId}>{p.name}</option>)}
              </select>
              {fieldError("person") ? <p className="field-error" id={`${personId}-error`}>{fieldError("person")}</p> : null}
              <p className="field-hint">A person must own an extension to take queue calls.</p>
            </div>
            <TextField
              label="Position"
              hint="1 to 500. The order linear and round robin use."
              type="number"
              data-field="position"
              error={fieldError("position")}
              value={position ?? nextPosition}
              onChange={(e) => { setPosition(e.target.value); clear(); }}
            />
            <TextField
              label="Penalty"
              hint="0 to 9. Members with a lower penalty are offered calls first."
              type="number"
              data-field="penalty"
              error={fieldError("penalty")}
              value={penalty}
              onChange={(e) => { setPenalty(e.target.value); clear(); }}
            />
            <label className="choice">
              <input type="checkbox" checked={enabled} onChange={(e) => setEnabled(e.target.checked)} />
              Enabled
            </label>
            <div className="modal-actions">
              {editing ? <button type="button" className="button" onClick={reset} disabled={busy}>Cancel change</button> : null}
              <button type="submit" className="button button-primary" disabled={busy}>{editing ? "Save member" : "Add member"}</button>
            </div>
          </form>
        ) : null}
      </div>
      <div className="modal-actions">
        <button type="button" className="button" onClick={onClose} disabled={busy}>Close</button>
      </div>
    </Modal>
  );
}
