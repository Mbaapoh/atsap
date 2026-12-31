import { createContext, use, useId, useMemo, type ReactNode } from "react";
import { flushSync } from "react-dom";
import { parseQueueRef, queueRef } from "../queues/adapter";
import { parseVoicemailRef, voicemailRef } from "../voicemail/adapter";
import {
  addOption,
  allowListTarget,
  backToParentMenu,
  branchName,
  childSlots,
  chooseThen,
  entrySlot,
  fieldTarget,
  limitTarget,
  parentMenus,
  patchMenu,
  removeOption,
  repeatMenu,
  setOptionKey,
  setPrompt,
  setSchedule,
  setValue,
  slotKey,
  stepTarget,
  targetOf,
  thenOf,
  valueOf,
  walk,
  type DirectoryEntry,
  type Draft,
  type Problem,
  type Slot,
  type ThenKind,
  type Walk,
} from "./graph";

// The Call flows tree editor (pbx-ivr-flow-graph task 3.4). The tree is
// nested lists: each schedule, menu and play step is a fieldset named
// "Step <id>" holding only its own fields and its branches; a step reached
// from a branch sits in a list inside its parent step's list item. Every
// branch is a fieldset with a "Then" picker and the destination's field.

export interface Named {
  id: string;
  name: string;
}

interface EditorProps {
  draft: Draft;
  onChange: (d: Draft) => void;
  problem: Problem | null;
  extensions: readonly DirectoryEntry[];
  // flows are the call flows a branch may enter: never the one edited.
  flows: readonly Named[];
  schedules: readonly Named[];
  // queues are the queues a branch may enter (pbx-queues 2.6).
  queues: readonly Named[];
  // mailboxes are the mailboxes a branch may deposit to (pbx-voicemail 3.7).
  mailboxes: readonly Named[];
  // alertId is the dialog alert holding a server refusal's message: the
  // field it names is described by it.
  alertId: string;
  // onFieldEdit clears a refusal once the user edits the field it names.
  onFieldEdit: () => void;
}

interface EditorContext extends EditorProps {
  w: Walk;
  directoryId: string;
}

const Ctx = createContext<EditorContext | null>(null);

function useEditor(): EditorContext {
  const ctx = use(Ctx);
  if (!ctx) throw new Error("FlowEditor parts render inside FlowEditor");
  return ctx;
}

const thenLabels: [Exclude<ThenKind, "">, string][] = [
  ["menu", "Menu"],
  ["schedule", "Schedule"],
  ["play", "Play a prompt"],
  ["extension", "Extension"],
  ["flow", "Another call flow"],
  ["external", "External number"],
  ["queue", "Queue"],
  ["voicemail", "Voicemail"],
  ["voicemail_main", "Voicemail menu"],
  ["hangup", "Hang up"],
  ["step", "Another step"],
];

const stepLabels = { menu: "Menu", schedule: "Schedule", play: "Play a prompt" } as const;

function asThen(v: string): ThenKind {
  return thenLabels.find(([k]) => k === v)?.[0] ?? "";
}

// A v1 revision's schedule is synthetic (design D5): its id carries the
// UTC window it was converted from, in minutes from midnight.
const V1_SCHEDULE = /^v1-utc-(\d{4})-(\d{4})$/;

function clock(minute: number): string {
  return `${String(Math.floor(minute / 60)).padStart(2, "0")}:${String(minute % 60).padStart(2, "0")}`;
}

function unlistedSchedule(id: string): string {
  const m = V1_SCHEDULE.exec(id);
  if (m) return `UTC ${clock(Number(m[1]))}–${clock(Number(m[2]))}, every day (from an older version)`;
  return `${id} (no longer listed)`;
}

export function FlowEditor(props: EditorProps) {
  const w = useMemo(() => walk(props.draft), [props.draft]);
  const directoryId = useId();
  const top = ownedStep(props.draft, w, entrySlot);
  return (
    <Ctx value={{ ...props, w, directoryId }}>
      <datalist id={directoryId}>
        {props.extensions.map((x) => <option key={x.id} value={x.number}>{x.number}</option>)}
      </datalist>
      <BranchFields slot={entrySlot} />
      {top ? (
        <ul className="flow-steps" aria-label="Flow steps">
          <StepItem id={top} />
        </ul>
      ) : null}
    </Ctx>
  );
}

// ownedStep is the step a branch shows below it: the step it reaches when
// it is the first branch to reach it.
function ownedStep(d: Draft, w: Walk, s: Slot): string | null {
  const t = targetOf(d, s);
  return w.owner.get(t) === slotKey(s) ? t : null;
}

// useField ties a control to the problem on its target: invalid when
// named and described by its message, which is the field's own for a
// local refusal and the dialog's alert for the server's. Editing the
// field clears the refusal.
function useField(target: string) {
  const { problem, alertId, onFieldEdit } = useEditor();
  const id = useId();
  const named = problem?.target === target ? problem : null;
  const ownId = named && !named.server ? `${id}-error` : undefined;
  return {
    control: {
      id,
      "aria-invalid": named ? true : undefined,
      "aria-describedby": named ? (ownId ?? alertId) : undefined,
      "data-field": target,
      onChangeCapture: named ? onFieldEdit : undefined,
    },
    error: ownId && named ? <p className="field-error" id={ownId}>{named.message}</p> : null,
  };
}

// focusIn moves focus, once the edit is rendered, to the first of the
// targets' fields still in scope, else to fallback.
function focusIn(scope: Element | null, targets: string[], fallback?: string) {
  const fields = Array.from(scope?.querySelectorAll<HTMLElement>("[data-field]") ?? []);
  for (const t of targets) {
    const f = fields.find((el) => el.dataset.field === t);
    if (f) return f.focus();
  }
  if (fallback) scope?.querySelector<HTMLElement>(fallback)?.focus();
  return undefined;
}

function Field({ label, target, children }: { label: string; target: string; children: (control: ReturnType<typeof useField>["control"]) => ReactNode }) {
  const { control, error } = useField(target);
  return (
    <div className="field">
      <label className="field-label" htmlFor={control.id}>{label}</label>
      {children(control)}
      {error}
    </div>
  );
}

function StepItem({ id }: { id: string }) {
  const { draft, w, onChange } = useEditor();
  const n = draft.nodes[id];
  if (n?.type !== "menu" && n?.type !== "schedule" && n?.type !== "play") return null;
  const below = childSlots(draft, id).map((s) => ownedStep(draft, w, s)).filter((s): s is string => s !== null);
  return (
    <li className="flow-step">
      <fieldset className="flow-step-fields">
        <legend>Step {id}: {stepLabels[n.type]}</legend>
        {n.type === "menu" ? (
          <>
            <Field label="Prompt" target={stepTarget(id)}>
              {(c) => <input {...c} className="input" value={n.prompt} onChange={(e) => onChange(setPrompt(draft, id, e.target.value))} />}
            </Field>
            <Field label="Timeout (seconds)" target={limitTarget(id, "timeout")}>
              {(c) => <input {...c} className="input" type="number" min={1} max={60} value={n.timeout} onChange={(e) => onChange(patchMenu(draft, id, { timeout: e.target.value }))} />}
            </Field>
            <Field label="Retries" target={limitTarget(id, "retries")}>
              {(c) => <input {...c} className="input" type="number" min={0} max={5} value={n.retries} onChange={(e) => onChange(patchMenu(draft, id, { retries: e.target.value }))} />}
            </Field>
            <label className="choice">
              <input type="checkbox" checked={n.directDial} onChange={(e) => onChange(patchMenu(draft, id, { directDial: e.target.checked }))} />
              Allow direct dial
            </label>
            <Field label="Allowed extensions (optional)" target={allowListTarget(id)}>
              {(c) => (
                <input
                  {...c}
                  className="input"
                  placeholder="e.g. 100, 200-299"
                  value={n.directDialAllow ?? ""}
                  onChange={(e) => onChange(patchMenu(draft, id, { directDialAllow: e.target.value }))}
                />
              )}
            </Field>
            {n.options.map((o, i) => (
              <OptionRow key={i} step={id} index={i} optionKey={o.key} />
            ))}
            <button type="button" className="button" data-add-option onClick={(e) => {
              const scope = e.currentTarget.closest(".flow-step-fields");
              flushSync(() => onChange(addOption(draft, id)));
              focusIn(scope, [fieldTarget({ from: id, branch: n.options.length }, "key")]);
            }}>Add option</button>
          </>
        ) : null}
        {n.type === "schedule" ? <ScheduleField id={id} scheduleId={n.scheduleId} /> : null}
        {n.type === "play" ? (
          <Field label="Prompt" target={stepTarget(id)}>
            {(c) => <input {...c} className="input" value={n.prompt} onChange={(e) => onChange(setPrompt(draft, id, e.target.value))} />}
          </Field>
        ) : null}
        {childSlots(draft, id).filter((s) => typeof s.branch !== "number").map((s) => <BranchFields key={slotKey(s)} slot={s} />)}
      </fieldset>
      {below.length > 0 ? (
        <ul className="flow-steps" aria-label={`Steps after ${id}`}>
          {below.map((b) => <StepItem key={b} id={b} />)}
        </ul>
      ) : null}
    </li>
  );
}

function ScheduleField({ id, scheduleId }: { id: string; scheduleId: string }) {
  const { draft, schedules, onChange } = useEditor();
  const listed = schedules.some((s) => s.id === scheduleId);
  return (
    <Field label="Schedule" target={stepTarget(id)}>
      {(c) => (
        <select {...c} className="input" value={scheduleId} onChange={(e) => onChange(setSchedule(draft, id, e.target.value))}>
          <option value="">Choose a schedule</option>
          {scheduleId !== "" && !listed ? <option value={scheduleId}>{unlistedSchedule(scheduleId)}</option> : null}
          {schedules.map((s) => <option key={s.id} value={s.id}>{s.name}</option>)}
        </select>
      )}
    </Field>
  );
}

function OptionRow({ step, index, optionKey }: { step: string; index: number; optionKey: string }) {
  const { draft, onChange } = useEditor();
  const slot = { from: step, branch: index };
  const parents = parentMenus(draft, step);
  return (
    <BranchFields
      slot={slot}
      lead={
        <Field label="Key" target={fieldTarget(slot, "key")}>
          {(c) => <input {...c} className="input input-key" value={optionKey} onChange={(e) => onChange(setOptionKey(draft, step, index, e.target.value))} />}
        </Field>
      }
      trail={
        <div className="flow-option-actions">
          <button
            type="button"
            className="button"
            onClick={() => onChange(repeatMenu(draft, step, index))}
          >
            Repeat this menu
          </button>
          {parents.length > 1 ? (
            <select
              className="input"
              aria-label={`Back to previous menu for option ${index + 1}`}
              value=""
              onChange={(e) => {
                if (e.target.value !== "") onChange(backToParentMenu(draft, step, index, e.target.value));
              }}
            >
              <option value="">Back to previous menu…</option>
              {parents.map((p) => (
                <option key={p} value={p}>Step {p}</option>
              ))}
            </select>
          ) : (
            <>
              <button
                type="button"
                className="button"
                disabled={parents.length === 0}
                onClick={() => onChange(backToParentMenu(draft, step, index))}
              >
                Back to previous menu
              </button>
              {parents.length === 0 ? <span className="hint">No previous menu</span> : null}
            </>
          )}
          <button type="button" className="button" aria-label={`Remove option ${index + 1}`} onClick={(e) => {
            // Focus goes to the row that takes this one's place, else the
            // one before it, else Add option: never back to the page.
            const scope = e.currentTarget.closest(".flow-step-fields");
            flushSync(() => onChange(removeOption(draft, step, index)));
            const rows = index > 0 ? [index, index - 1] : [index];
            focusIn(scope, rows.map((i) => fieldTarget({ from: step, branch: i }, "key")), "[data-add-option]");
          }}>
            Remove
          </button>
        </div>
      }
    />
  );
}

function BranchFields({ slot, lead, trail }: { slot: Slot; lead?: ReactNode; trail?: ReactNode }) {
  const { draft, w, flows, queues, mailboxes, directoryId, onChange } = useEditor();
  const kind = thenOf(draft, w, slot);
  const value = valueOf(draft, slot);
  const otherSteps = w.steps.filter((id) => id !== slot.from);
  const valueTarget = fieldTarget(slot, "value");
  const change = (v: string) => onChange(setValue(draft, slot, v));
  return (
    <fieldset className="flow-branch">
      <legend>{branchName(slot)}</legend>
      {lead}
      <Field label="Then" target={fieldTarget(slot, "then")}>
        {(c) => (
          <select {...c} className="input" value={kind} onChange={(e) => onChange(chooseThen(draft, w, slot, asThen(e.target.value)))}>
            <option value="">Choose…</option>
            {thenLabels.map(([k, label]) => (
              <option key={k} value={k} disabled={k === "step" && kind !== "step" && otherSteps.length === 0}>{label}</option>
            ))}
          </select>
        )}
      </Field>
      {kind === "extension" ? (
        <Field label="Extension" target={valueTarget}>
          {(c) => <input {...c} className="input" list={directoryId} inputMode="numeric" value={value} onChange={(e) => change(e.target.value)} />}
        </Field>
      ) : null}
      {kind === "flow" ? (
        <Field label="Call flow" target={valueTarget}>
          {(c) => (
            <select {...c} className="input" value={value} onChange={(e) => change(e.target.value)}>
              <option value="">Choose a call flow</option>
              {value !== "" && !flows.some((f) => f.id === value) ? <option value={value}>{value} (no longer listed)</option> : null}
              {flows.map((f) => <option key={f.id} value={f.id}>{f.name}</option>)}
            </select>
          )}
        </Field>
      ) : null}
      {kind === "external" ? (
        <Field label="External number" target={valueTarget}>
          {(c) => <input {...c} className="input" inputMode="tel" placeholder="+237…" value={value} onChange={(e) => change(e.target.value)} />}
        </Field>
      ) : null}
      {kind === "queue" ? <QueueFields value={value} queues={queues} target={valueTarget} onChange={change} /> : null}
      {kind === "voicemail" ? <VoicemailFields value={value} mailboxes={mailboxes} target={valueTarget} onChange={change} /> : null}
      {kind === "step" ? (
        <Field label="Step" target={valueTarget}>
          {(c) => (
            <select {...c} className="input" value={value} onChange={(e) => change(e.target.value)}>
              {w.steps.map((id) => <option key={id} value={id}>Step {id}</option>)}
            </select>
          )}
        </Field>
      ) : null}
      {trail}
    </fieldset>
  );
}

// QueueFields is a queue destination: the queue and its priority (0-9),
// stored together as the JSON ref the API takes.
function QueueFields({ value, queues, target, onChange }: { value: string; queues: readonly Named[]; target: string; onChange: (ref: string) => void }) {
  const { queueId, priority } = parseQueueRef(value);
  return (
    <>
      <Field label="Queue" target={target}>
        {(c) => (
          <select {...c} className="input" value={queueId} onChange={(e) => onChange(queueRef({ queueId: e.target.value, priority }))}>
            <option value="">Choose a queue</option>
            {queueId !== "" && !queues.some((q) => q.id === queueId) ? <option value={queueId}>{queueId} (no longer listed)</option> : null}
            {queues.map((q) => <option key={q.id} value={q.id}>{q.name}</option>)}
          </select>
        )}
      </Field>
      <Field label="Priority" target={`${target}:priority`}>
        {(c) => (
          <input
            {...c}
            className="input input-key"
            type="number"
            min={0}
            max={9}
            value={priority}
            onChange={(e) => onChange(queueRef({ queueId, priority: Math.min(9, Math.max(0, Math.trunc(Number(e.target.value)) || 0)) }))}
          />
        )}
      </Field>
    </>
  );
}

// VoicemailFields is a voicemail destination: the mailbox id stored as
// the JSON ref {"mailbox_id": "<uuid>"} the API takes (pbx-voicemail 3.7).
function VoicemailFields({ value, mailboxes, target, onChange }: { value: string; mailboxes: readonly Named[]; target: string; onChange: (ref: string) => void }) {
  const mailboxId = parseVoicemailRef(value);
  return (
    <Field label="Mailbox" target={target}>
      {(c) => (
        <select {...c} className="input" value={mailboxId} onChange={(e) => onChange(e.target.value ? voicemailRef(e.target.value) : "")}>
          <option value="">Choose a mailbox</option>
          {mailboxId !== "" && !mailboxes.some((m) => m.id === mailboxId) ? <option value={mailboxId}>{mailboxId} (no longer listed)</option> : null}
          {mailboxes.map((m) => <option key={m.id} value={m.id}>{m.name}</option>)}
        </select>
      )}
    </Field>
  );
}
