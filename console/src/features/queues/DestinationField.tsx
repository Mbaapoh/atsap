import { useId } from "react";
import { parseVoicemailRef, voicemailRef } from "../voicemail/adapter";
import { queueRef, parseQueueRef, noDestination, type Destination } from "./adapter";

export interface Choice {
  id: string;
  label: string;
}

interface DestinationFieldProps {
  legend: string;
  value: Destination;
  onChange: (d: Destination) => void;
  // optional adds "Not set": the destination may stay unset.
  optional: boolean;
  extensions: readonly Choice[];
  flows: readonly Choice[];
  queues: readonly Choice[];
  mailboxes: readonly Choice[];
  // error is the console's refusal text for this destination, tied to the
  // Type picker (the field the refusal names).
  error: string | null;
  // field is the data-field of the Type picker, where focus goes on a refusal.
  field: string;
}

const kinds: { kind: string; label: string }[] = [
  { kind: "hangup", label: "Hang up" },
  { kind: "extension", label: "Extension" },
  { kind: "flow", label: "Another call flow" },
  { kind: "external", label: "External number" },
  { kind: "queue", label: "Queue" },
  { kind: "voicemail", label: "Voicemail" },
];

// unlisted keeps a saved choice the lists no longer offer visible and selected.
function unlisted(list: readonly Choice[], ref: string) {
  return ref !== "" && !list.some((c) => c.id === ref) ? <option value={ref}>{ref} (no longer listed)</option> : null;
}

// DestinationField picks where a call goes: one of the flow destination
// kinds the queue contract accepts (extension, flow, external, hangup,
// queue) with the field of the kind. A queue also takes a priority 0-9. It
// mirrors the "Then" picker of the Call flows editor.
export function DestinationField({ legend, value, onChange, optional, extensions, flows, queues, mailboxes, error, field }: DestinationFieldProps) {
  const id = useId();
  const errorId = error ? `${id}-error` : undefined;
  const choose = (kind: string) => onChange(kind === "queue" ? { kind, ref: queueRef({ queueId: "", priority: 0 }) } : kind === "" ? noDestination : { kind, ref: "" });
  const target = parseQueueRef(value.ref);
  const mailboxId = parseVoicemailRef(value.ref);
  return (
    <fieldset className="queue-destination">
      <legend>{legend}</legend>
      <div className="field">
        <label className="field-label" htmlFor={`${id}-type`}>Type</label>
        <select
          data-field={field}
          id={`${id}-type`}
          className="input"
          value={value.kind}
          aria-invalid={error ? true : undefined}
          aria-describedby={errorId}
          onChange={(e) => choose(e.target.value)}
        >
          <option value="">{optional ? "Not set" : "Choose…"}</option>
          {kinds.map((k) => <option key={k.kind} value={k.kind}>{k.label}</option>)}
        </select>
        {error ? <p className="field-error" id={errorId}>{error}</p> : null}
      </div>
      {value.kind === "extension" ? (
        <div className="field">
          <label className="field-label" htmlFor={`${id}-ext`}>Extension</label>
          <select id={`${id}-ext`} className="input" value={value.ref} onChange={(e) => onChange({ kind: "extension", ref: e.target.value })}>
            <option value="">Choose an extension</option>
            {unlisted(extensions, value.ref)}
            {extensions.map((x) => <option key={x.id} value={x.id}>{x.label}</option>)}
          </select>
        </div>
      ) : null}
      {value.kind === "flow" ? (
        <div className="field">
          <label className="field-label" htmlFor={`${id}-flow`}>Call flow</label>
          <select id={`${id}-flow`} className="input" value={value.ref} onChange={(e) => onChange({ kind: "flow", ref: e.target.value })}>
            <option value="">Choose a call flow</option>
            {unlisted(flows, value.ref)}
            {flows.map((f) => <option key={f.id} value={f.id}>{f.label}</option>)}
          </select>
        </div>
      ) : null}
      {value.kind === "external" ? (
        <div className="field">
          <label className="field-label" htmlFor={`${id}-ext-number`}>External number</label>
          <input id={`${id}-ext-number`} className="input" inputMode="tel" placeholder="+237…" value={value.ref} onChange={(e) => onChange({ kind: "external", ref: e.target.value })} />
        </div>
      ) : null}
      {value.kind === "queue" ? (
        <>
          <div className="field">
            <label className="field-label" htmlFor={`${id}-queue`}>Queue</label>
            <select id={`${id}-queue`} className="input" value={target.queueId} onChange={(e) => onChange({ kind: "queue", ref: queueRef({ ...target, queueId: e.target.value }) })}>
              <option value="">Choose a queue</option>
              {unlisted(queues, target.queueId)}
              {queues.map((q) => <option key={q.id} value={q.id}>{q.label}</option>)}
            </select>
          </div>
          <div className="field">
            <label className="field-label" htmlFor={`${id}-priority`}>Priority</label>
            <input
              id={`${id}-priority`}
              className="input input-key"
              type="number"
              min={0}
              max={9}
              value={target.priority}
              onChange={(e) => onChange({ kind: "queue", ref: queueRef({ ...target, priority: Math.min(9, Math.max(0, Math.trunc(Number(e.target.value)) || 0)) }) })}
            />
          </div>
        </>
      ) : null}
      {value.kind === "voicemail" ? (
        <div className="field">
          <label className="field-label" htmlFor={`${id}-voicemail`}>Mailbox</label>
          <select
            id={`${id}-voicemail`}
            className="input"
            value={mailboxId}
            onChange={(e) => onChange({ kind: "voicemail", ref: e.target.value ? voicemailRef(e.target.value) : "" })}
          >
            <option value="">Choose a mailbox</option>
            {unlisted(mailboxes, mailboxId)}
            {mailboxes.map((m) => <option key={m.id} value={m.id}>{m.label}</option>)}
          </select>
        </div>
      ) : null}
    </fieldset>
  );
}
