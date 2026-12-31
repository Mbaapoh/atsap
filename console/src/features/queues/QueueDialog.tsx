import { useId, useRef, useState, type FormEvent } from "react";
import { flushSync } from "react-dom";
import { Alert } from "../../components/Alert";
import { Modal } from "../../components/Modal";
import { TextField } from "../../components/TextField";
import {
  defaultSettings,
  describeFailure,
  QueueAnnounceMode,
  QueueJoinWhen,
  QueueLeaveWhen,
  QueueRefusal,
  QueueStrategy,
  type Destination,
  type QueueField,
  type QueueRow,
  type Settings,
} from "./adapter";
import { DestinationField, type Choice } from "./DestinationField";

export const strategyLabels: Record<QueueStrategy, string> = {
  [QueueStrategy.UNSPECIFIED]: "Not set",
  [QueueStrategy.RING_ALL]: "Ring all",
  [QueueStrategy.LONGEST_IDLE]: "Longest idle",
  [QueueStrategy.ROUND_ROBIN]: "Round robin",
  [QueueStrategy.FEWEST_CALLS]: "Fewest calls",
  [QueueStrategy.LINEAR]: "Linear",
  [QueueStrategy.RANDOM]: "Random",
};

// The six strategies in words an administrator can choose by (LLD-03 §3.3).
const strategyHelp: Record<QueueStrategy, string> = {
  [QueueStrategy.UNSPECIFIED]: "Choose how calls are offered to agents.",
  [QueueStrategy.RING_ALL]: "Rings every available member at once; the first to answer takes the call.",
  [QueueStrategy.LONGEST_IDLE]: "Offers the call to the member who has been free longest since their last queue call.",
  [QueueStrategy.ROUND_ROBIN]: "Takes turns through the members in their listed order, so each gets an equal share.",
  [QueueStrategy.FEWEST_CALLS]: "Offers the call to the member who has answered the fewest queue calls.",
  [QueueStrategy.LINEAR]: "Always tries the members in their listed order, starting with the first.",
  [QueueStrategy.RANDOM]: "Offers the call to a randomly chosen member.",
};

const strategies = [QueueStrategy.RING_ALL, QueueStrategy.LONGEST_IDLE, QueueStrategy.ROUND_ROBIN, QueueStrategy.FEWEST_CALLS, QueueStrategy.LINEAR, QueueStrategy.RANDOM];

type NumberKey =
  | "weight" | "ringSeconds" | "retrySeconds" | "autopauseAfterMissed" | "wrapupSeconds" | "maxWaitSeconds" | "maxWaiting"
  | "leaveGraceSeconds" | "announceFirstSeconds" | "announceEverySeconds" | "periodicEverySeconds" | "slThresholdSeconds" | "shortAbandonSeconds";

// Draft is the form: the numbers stay text while they are typed.
type Draft = Omit<Settings, NumberKey> & Record<NumberKey, string>;

// mapNumbers builds a record of the numeric fields from one function, so
// the conversions below are checked without a type assertion.
function mapNumbers<V>(f: (key: NumberKey) => V): Record<NumberKey, V> {
  return {
    weight: f("weight"),
    ringSeconds: f("ringSeconds"),
    retrySeconds: f("retrySeconds"),
    autopauseAfterMissed: f("autopauseAfterMissed"),
    wrapupSeconds: f("wrapupSeconds"),
    maxWaitSeconds: f("maxWaitSeconds"),
    maxWaiting: f("maxWaiting"),
    leaveGraceSeconds: f("leaveGraceSeconds"),
    announceFirstSeconds: f("announceFirstSeconds"),
    announceEverySeconds: f("announceEverySeconds"),
    periodicEverySeconds: f("periodicEverySeconds"),
    slThresholdSeconds: f("slThresholdSeconds"),
    shortAbandonSeconds: f("shortAbandonSeconds"),
  };
}

function toDraft(s: Settings): Draft {
  return { ...s, ...mapNumbers((k) => String(s[k])) };
}

function fromDraft(d: Draft): Settings {
  return { ...d, ...mapNumbers((k) => Math.trunc(Number(d[k])) || 0), name: d.name.trim(), number: d.number.trim() };
}

interface NumberSpec {
  key: NumberKey;
  label: string;
  hint: string;
}

const ringing: NumberSpec[] = [
  { key: "ringSeconds", label: "Ring time (seconds)", hint: "5 to 120. How long an offer rings an agent." },
  { key: "retrySeconds", label: "Retry after (seconds)", hint: "0 to 60. The pause before offering again when nobody answered." },
  { key: "autopauseAfterMissed", label: "Pause agent after missed calls", hint: "0 (off) to 10. An agent who misses this many offers in a row becomes Not ready." },
  { key: "wrapupSeconds", label: "Wrap-up (seconds)", hint: "0 to 600. After-call work before the agent is Ready again." },
];

const waiting: NumberSpec[] = [
  { key: "maxWaitSeconds", label: "Maximum wait (seconds)", hint: "30 to 7200. A caller waiting longer goes to the overflow destination." },
  { key: "maxWaiting", label: "Maximum waiting callers", hint: "1 to 500. One more caller goes to the full destination." },
  { key: "leaveGraceSeconds", label: "Leave grace (seconds)", hint: "0 to 300. How long nobody may be logged in before waiting callers leave." },
];

const announcing: NumberSpec[] = [
  { key: "announceFirstSeconds", label: "First announcement after (seconds)", hint: "0 to 120. When the caller first hears their position or wait." },
  { key: "announceEverySeconds", label: "Repeat announcement every (seconds)", hint: "0 (once) or 30 to 600." },
  { key: "periodicEverySeconds", label: "Periodic prompt every (seconds)", hint: "0 (off) or 30 to 600." },
];

const reporting: NumberSpec[] = [
  { key: "slThresholdSeconds", label: "Service level threshold (seconds)", hint: "5 to 600. Reports count calls answered within this time." },
  { key: "shortAbandonSeconds", label: "Short abandon threshold (seconds)", hint: "0 to 30. Callers who hang up sooner are reported apart." },
];

interface Refused {
  message: string;
  field: QueueField | null;
  stale: boolean;
}

interface Props {
  // queue is the queue being edited, or null to add one.
  queue: QueueRow | null;
  extensions: readonly Choice[];
  flows: readonly Choice[];
  queues: readonly Choice[];
  mailboxes: readonly Choice[];
  onClose: () => void;
  // onSave sends the settings; it throws a QueueRefusal the dialog shows.
  onSave: (settings: Settings) => Promise<void>;
  // onReload re-reads the queue and rebuilds the dialog from it; a new
  // queue has nothing to reload.
  onReload?: () => Promise<void>;
}

export function QueueDialog({ queue, extensions, flows, queues, mailboxes, onClose, onSave, onReload }: Props) {
  const titleId = useId();
  const strategyId = useId();
  const helpId = useId();
  const formRef = useRef<HTMLFormElement>(null);
  const [draft, setDraft] = useState<Draft>(() => toDraft(queue?.settings ?? defaultSettings));
  const [refused, setRefused] = useState<Refused | null>(null);
  const [busy, setBusy] = useState(false);

  function show(r: Refused) {
    flushSync(() => setRefused(r));
    if (r.field) formRef.current?.querySelector<HTMLElement>(`[data-field="${r.field}"]`)?.focus();
  }

  function patch(p: Partial<Draft>) {
    setDraft((d) => ({ ...d, ...p }));
    // A refusal on a field clears once the form changes; a stale one stays
    // until the queue is reloaded.
    setRefused((r) => (r?.stale ? r : null));
  }

  async function submit(ev: FormEvent) {
    ev.preventDefault();
    if (draft.overflow.kind === "") return show({ message: "Choose where calls go after the maximum wait", field: "overflow", stale: false });
    setRefused(null);
    setBusy(true);
    try {
      await onSave(fromDraft(draft));
    } catch (err) {
      show(err instanceof QueueRefusal ? err : { message: describeFailure(err), field: null, stale: false });
    } finally {
      setBusy(false);
    }
    return undefined;
  }

  const fieldError = (f: string) => (refused?.field === f ? refused.message : null);

  function number(spec: NumberSpec) {
    return (
      <TextField
        key={spec.key}
        label={spec.label}
        hint={spec.hint}
        type="number"
        data-field={spec.key}
        error={fieldError(spec.key)}
        value={draft[spec.key]}
        onChange={(e) => patch({ [spec.key]: e.target.value })}
      />
    );
  }

  function destination(legend: string, key: "overflow" | "noAgents" | "full", optional: boolean) {
    return (
      <DestinationField
        legend={legend}
        field={key}
        value={draft[key]}
        optional={optional}
        extensions={extensions}
        flows={flows}
        queues={queues}
        mailboxes={mailboxes}
        error={fieldError(key)}
        onChange={(d: Destination) => patch({ [key]: d })}
      />
    );
  }

  return (
    <Modal open onClose={() => (busy ? undefined : onClose())} labelledBy={titleId} className="modal flow-dialog">
      <h2 id={titleId} className="modal-title">{queue ? `Edit ${queue.settings.name}` : "Add a queue"}</h2>
      <form ref={formRef} onSubmit={(e) => void submit(e)} noValidate>
        <div className="modal-body">
          {refused && refused.field === null ? (
            <Alert tone="danger" title={refused.message} focusOnMount>
              {refused.stale && onReload ? (
                <button type="button" className="button" disabled={busy} onClick={() => void onReload()}>Reload queue</button>
              ) : null}
            </Alert>
          ) : null}

          <fieldset className="queue-group">
            <legend>General</legend>
            <TextField label="Name" data-field="name" error={fieldError("name")} value={draft.name} onChange={(e) => patch({ name: e.target.value })} required />
            <TextField label="Number (optional)" hint="Shown in the console only; callers cannot dial it yet." value={draft.number} onChange={(e) => patch({ number: e.target.value })} />
            <div className="field">
              <label className="field-label" htmlFor={strategyId}>Strategy</label>
              <select id={strategyId} className="input" aria-describedby={helpId} value={String(draft.strategy)} onChange={(e) => patch({ strategy: Number(e.target.value) })}>
                {draft.strategy === QueueStrategy.UNSPECIFIED ? <option value={String(QueueStrategy.UNSPECIFIED)}>Choose…</option> : null}
                {strategies.map((s) => <option key={s} value={String(s)}>{strategyLabels[s]}</option>)}
              </select>
              <p className="field-hint" id={helpId}>{strategyHelp[draft.strategy]}</p>
            </div>
            <TextField label="Weight" hint="0 to 9. Agents are offered callers of a higher-weight queue first." type="number" value={draft.weight} onChange={(e) => patch({ weight: e.target.value })} />
            <label className="choice">
              <input type="checkbox" checked={draft.enabled} onChange={(e) => patch({ enabled: e.target.checked })} />
              Queue enabled
            </label>
          </fieldset>

          <fieldset className="queue-group">
            <legend>Ringing and agents</legend>
            {ringing.map(number)}
            <label className="choice">
              <input type="checkbox" checked={draft.ringInUse} onChange={(e) => patch({ ringInUse: e.target.checked })} />
              Ring agents already on a call
            </label>
          </fieldset>

          <fieldset className="queue-group">
            <legend>Waiting callers</legend>
            {waiting.map(number)}
            <SelectField
              label="Callers can join"
              value={draft.joinWhen}
              onChange={(v) => patch({ joinWhen: v })}
              options={[
                [QueueJoinWhen.ALWAYS, "Always"],
                [QueueJoinWhen.STAFFED, "When an agent is logged in"],
                [QueueJoinWhen.READY, "When an agent is ready"],
              ]}
            />
            <SelectField
              label="Callers leave when"
              value={draft.leaveWhen}
              onChange={(v) => patch({ leaveWhen: v })}
              options={[
                [QueueLeaveWhen.NEVER, "Never"],
                [QueueLeaveWhen.UNSTAFFED, "No agent is logged in"],
              ]}
            />
          </fieldset>

          <fieldset className="queue-group">
            <legend>Destinations</legend>
            {destination("Overflow destination", "overflow", false)}
            {destination("No-agents destination", "noAgents", true)}
            {destination("Full destination", "full", true)}
          </fieldset>

          <fieldset className="queue-group">
            <legend>Announcements</legend>
            <SelectField
              label="Announce"
              value={draft.announceMode}
              onChange={(v) => patch({ announceMode: v })}
              options={[
                [QueueAnnounceMode.NONE, "Nothing"],
                [QueueAnnounceMode.POSITION, "Position in the queue"],
                [QueueAnnounceMode.EWT, "Estimated wait time"],
                [QueueAnnounceMode.BOTH, "Position and estimated wait"],
              ]}
            />
            {announcing.map(number)}
            <TextField label="Join prompt" hint="A sound name played once when the caller joins; optional." value={draft.joinPrompt} onChange={(e) => patch({ joinPrompt: e.target.value })} />
            <TextField label="Periodic prompt" hint="A sound name played repeatedly while the caller waits; optional." value={draft.periodicPrompt} onChange={(e) => patch({ periodicPrompt: e.target.value })} />
            <TextField label="Agent announcement prompt" hint="A sound name played to the agent only, on answer; optional." value={draft.agentAnnouncePrompt} onChange={(e) => patch({ agentAnnouncePrompt: e.target.value })} />
          </fieldset>

          <fieldset className="queue-group">
            <legend>Reporting</legend>
            {reporting.map(number)}
          </fieldset>
        </div>
        <div className="modal-actions">
          <button type="button" className="button" onClick={onClose} disabled={busy}>Cancel</button>
          <button type="submit" className="button button-primary" disabled={busy || refused?.stale === true}>{queue ? "Save queue" : "Create queue"}</button>
        </div>
      </form>
    </Modal>
  );
}

function SelectField<T extends number>({ label, value, options, onChange }: { label: string; value: T; options: [T, string][]; onChange: (v: T) => void }) {
  const id = useId();
  return (
    <div className="field">
      <label className="field-label" htmlFor={id}>{label}</label>
      <select id={id} className="input" value={String(value)} onChange={(e) => {
        const picked = options.find(([v]) => String(v) === e.target.value);
        if (picked) onChange(picked[0]);
      }}>
        {options.map(([v, text]) => <option key={v} value={String(v)}>{text}</option>)}
      </select>
    </div>
  );
}
