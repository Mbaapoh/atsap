import { useId, useState, type FormEvent } from "react";
import { toApiError } from "../../api/errors";
import { Alert } from "../../components/Alert";
import { ConfirmDialog } from "../../components/ConfirmDialog";
import { DataTable, type Column } from "../../components/DataTable";
import { Modal } from "../../components/Modal";
import { PageHeader } from "../../components/PageHeader";
import { TextField } from "../../components/TextField";
import { useToast } from "../../components/Toast";
import { usePermissions } from "../auth/permissions";
import {
  ScheduleInUse,
  ScheduleOverride,
  useScheduleChanges,
  useSchedules,
  useSetTenantTimeZone,
  useTenantTimeZone,
  type Schedule,
  type ScheduleInput,
} from "./adapter";

const pageDescription = "Weekly opening hours in a time zone. A call flow's time condition asks a schedule whether it is open.";

// inUseText names the call flows that still use a schedule being deleted,
// so the administrator knows which to change first.
function inUseText(name: string, flows: readonly string[]): string {
  if (flows.length === 0) return `Schedule ${name} is still used by a call flow. Change that flow first, then delete it.`;
  const which = flows.length === 1 ? "the call flow" : "the call flows";
  const those = flows.length === 1 ? "that flow" : "those flows";
  return `Schedule ${name} is still used by ${which} ${flows.join(", ")}. Change ${those} first, then delete it.`;
}

// The zones offered: the browser's IANA list (every browser the console
// supports has Intl.supportedValuesOf, as does the test runtime). UTC is
// always offered: engines list canonical region zones only.
const browserZones = Intl.supportedValuesOf("timeZone");

// zoneOptions keeps the current value offered even if the list lacks it.
function zoneOptions(current: string): string[] {
  return [...new Set([current, "UTC", ...browserZones])].filter(Boolean);
}

// Days in display order, Monday first; weekday numbers are the wire's (0 is Sunday).
const days = [
  { weekday: 1, name: "Monday", short: "Mon" },
  { weekday: 2, name: "Tuesday", short: "Tue" },
  { weekday: 3, name: "Wednesday", short: "Wed" },
  { weekday: 4, name: "Thursday", short: "Thu" },
  { weekday: 5, name: "Friday", short: "Fri" },
  { weekday: 6, name: "Saturday", short: "Sat" },
  { weekday: 0, name: "Sunday", short: "Sun" },
];

function clock(minute: number): string {
  return `${String(Math.floor(minute / 60)).padStart(2, "0")}:${String(minute % 60).padStart(2, "0")}`;
}
// minutes reads a time input's "HH:MM". An emptied or malformed input is
// sent as -1 so the server refuses it (the server is authoritative); it is
// never guessed as midnight.
function minutes(v: string): number {
  const match = /^(\d{2}):(\d{2})$/.exec(v);
  if (!match) return -1;
  return Number(match[1]) * 60 + Number(match[2]);
}

// endMinutes reads an "Open until" input: 00:00 means the end of the day.
function endMinutes(v: string): number {
  const m = minutes(v);
  return m === 0 ? 1440 : m;
}

// hoursSummary groups the days that share a window: "Mon, Tue 08:00–17:00".
// The times are the schedule's local times, never converted.
function hoursSummary(s: Schedule): string {
  const windows = new Map<string, string[]>();
  for (const day of days) {
    for (const r of s.ranges.filter((x) => x.weekday === day.weekday)) {
      const key = `${clock(r.startMinute)}–${clock(r.endMinute)}`;
      windows.set(key, [...(windows.get(key) ?? []), day.short]);
    }
  }
  return [...windows].map(([window, names]) => `${names.join(", ")} ${window}`).join("; ") || "Never open";
}

const overrideChoices = [
  { value: ScheduleOverride.NONE, label: "Follow the schedule" },
  { value: ScheduleOverride.OPEN, label: "Open" },
  { value: ScheduleOverride.CLOSED, label: "Closed" },
  { value: ScheduleOverride.OPEN_UNTIL_NEXT, label: "Open until the next closing" },
  { value: ScheduleOverride.CLOSED_UNTIL_NEXT, label: "Closed until the next opening" },
];

const stateLabel: Record<ScheduleOverride, string> = {
  [ScheduleOverride.UNSPECIFIED]: "Following the schedule",
  [ScheduleOverride.NONE]: "Following the schedule",
  [ScheduleOverride.OPEN]: "Forced open",
  [ScheduleOverride.CLOSED]: "Forced closed",
  [ScheduleOverride.OPEN_UNTIL_NEXT]: "Open until",
  [ScheduleOverride.CLOSED_UNTIL_NEXT]: "Closed until",
};

// overrideState says what the schedule follows now; an "until next" end is
// shown in the schedule's own zone, not the browser's.
function overrideState(s: Schedule): string {
  if (!s.overrideUntil) return stateLabel[s.override];
  const end = new Intl.DateTimeFormat(undefined, { timeZone: s.timeZone, dateStyle: "medium", timeStyle: "short" }).format(s.overrideUntil);
  return `${stateLabel[s.override]} ${end}`;
}

// Schedules are offered to administrators only, like call flows: anyone else
// is told why, and no schedule request is sent.
export function SchedulesPage() {
  const { canAdminister } = usePermissions();
  if (canAdminister) return <SchedulesAdmin />;
  return (
    <section className="page" aria-labelledby="page-title">
      <PageHeader title="Schedules" description={pageDescription} />
      <p>Managing schedules needs administrator rights. Ask a tenant administrator to change opening hours.</p>
    </section>
  );
}

function SchedulesAdmin() {
  const zone = useTenantTimeZone();
  const schedules = useSchedules();
  const { create, setOverride, remove } = useScheduleChanges();
  const saveZone = useSetTenantTimeZone();
  const toast = useToast();
  const [adding, setAdding] = useState(false);
  const [overriding, setOverriding] = useState<Schedule | null>(null);
  const [deleting, setDeleting] = useState<Schedule | null>(null);
  // A refusal belongs to the open dialog, or to the page when none is open.
  const [dialogError, setDialogError] = useState<string | null>(null);
  const [failure, setFailure] = useState<string | null>(null);
  const [busy, setBusy] = useState(false);

  const columns: Column<Schedule>[] = [
    { key: "name", header: "Name", render: (s) => s.name },
    { key: "zone", header: "Time zone", render: (s) => s.timeZone },
    { key: "hours", header: "Open hours (local)", render: hoursSummary },
    { key: "state", header: "State", render: overrideState },
  ];

  // run does one change: the busy flag, a toast on success, the refusal
  // where it belongs on failure. It says whether the change went through.
  async function run(work: () => Promise<void>, done: string, onError: (message: string) => void): Promise<boolean> {
    setBusy(true);
    setFailure(null);
    setDialogError(null);
    try {
      await work();
      toast.show(done);
      return true;
    } catch (err) {
      onError(err instanceof ScheduleInUse && deleting ? inUseText(deleting.name, err.flows) : toApiError(err).message);
      return false;
    } finally {
      setBusy(false);
    }
  }

  function closeDialogs() {
    setAdding(false);
    setOverriding(null);
    setDeleting(null);
    setDialogError(null);
  }

  return (
    <section className="page" aria-labelledby="page-title">
      <PageHeader
        title="Schedules"
        description={pageDescription}
        action={<button type="button" className="button button-primary" onClick={() => { setDialogError(null); setAdding(true); }} disabled={!zone.data}>Add schedule</button>}
      />
      {failure ? <Alert tone="danger" title={failure} focusOnMount /> : null}
      {zone.isError ? <Alert tone="danger" title="The tenant time zone could not be loaded"><p>{zone.error.message}</p></Alert> : null}
      <TenantZoneForm
        zone={zone.data}
        busy={busy}
        onSave={(next) => run(async () => { await saveZone(next); }, `Tenant time zone set to ${next}.`, setFailure)}
      />
      {schedules.isPending ? <p role="status">Loading schedules…</p> : null}
      {schedules.isError ? <Alert tone="danger" title="Schedules could not be loaded"><p>{schedules.error.message}</p></Alert> : null}
      {schedules.data ? (
        <DataTable
          caption="Schedules of this tenant"
          captionHidden
          columns={columns}
          rows={schedules.data}
          rowKey={(s) => s.id}
          rowActions={(s) => (
            <div className="row-actions">
              <button type="button" className="button" onClick={() => { setDialogError(null); setOverriding(s); }} disabled={busy}>Override…</button>
              <button type="button" className="button button-danger" onClick={() => { setDialogError(null); setDeleting(s); }} disabled={busy}>Delete…</button>
            </div>
          )}
          empty={<p>No schedules yet.</p>}
        />
      ) : null}

      {adding ? (
        <AddScheduleDialog
          tenantZone={zone.data ?? "UTC"}
          busy={busy}
          error={dialogError}
          onClose={closeDialogs}
          onCreate={(input) => run(async () => { await create(input); setAdding(false); }, `Schedule ${input.name} created.`, setDialogError)}
        />
      ) : null}
      {overriding ? (
        <OverrideDialog
          schedule={overriding}
          busy={busy}
          error={dialogError}
          onClose={closeDialogs}
          onSet={(override) => run(async () => { await setOverride({ id: overriding.id, override }); setOverriding(null); }, `Override set on ${overriding.name}.`, setDialogError)}
        />
      ) : null}
      {deleting ? (
        <ConfirmDialog
          open
          title={`Delete schedule ${deleting.name}?`}
          confirmLabel="Delete schedule"
          destructive
          busy={busy}
          onConfirm={() => void run(async () => { await remove(deleting.id); setDeleting(null); }, `Schedule ${deleting.name} deleted.`, setDialogError)}
          onCancel={closeDialogs}
        >
          {dialogError ? <Alert tone="danger" title={dialogError} focusOnMount /> : <p>A call flow can no longer use it. This cannot be undone.</p>}
        </ConfirmDialog>
      ) : null}
    </section>
  );
}

function TenantZoneForm({ zone, busy, onSave }: {
  zone: string | undefined; busy: boolean; onSave: (zone: string) => Promise<boolean>;
}) {
  const id = useId();
  // draft is the administrator's unsaved choice; once saved, the select shows
  // the zone the server answered.
  const [draft, setDraft] = useState<string | null>(null);
  const value = draft ?? zone ?? "";
  async function submit(ev: FormEvent) {
    ev.preventDefault();
    if (await onSave(value)) setDraft(null);
  }
  return (
    <form className="filters" onSubmit={(e) => void submit(e)}>
      <div className="field">
        <label className="field-label" htmlFor={id}>Tenant time zone</label>
        <select id={id} className="input" value={value} onChange={(e) => setDraft(e.target.value)} disabled={zone === undefined}>
          {zoneOptions(value).map((z) => <option key={z} value={z}>{z}</option>)}
        </select>
      </div>
      <button type="submit" className="button" disabled={busy || zone === undefined}>Save time zone</button>
    </form>
  );
}

function AddScheduleDialog({ tenantZone, busy, error, onClose, onCreate }: {
  tenantZone: string; busy: boolean; error: string | null; onClose: () => void; onCreate: (input: ScheduleInput) => Promise<boolean>;
}) {
  const titleId = useId();
  const zoneId = useId();
  const [name, setName] = useState("");
  const [timeZone, setTimeZone] = useState(tenantZone);
  // ticked follows `days`: one flag per day, Monday first.
  const [ticked, setTicked] = useState(() => days.map(() => false));
  const [start, setStart] = useState("08:00");
  const [end, setEnd] = useState("17:00");

  function submit(ev: FormEvent) {
    ev.preventDefault();
    // One range per ticked day, in weekday order.
    const ranges = days.filter((_, i) => ticked[i]).map((d) => ({ weekday: d.weekday, startMinute: minutes(start), endMinute: endMinutes(end) }));
    void onCreate({ name, timeZone, ranges });
  }

  return (
    <Modal open onClose={onClose} labelledBy={titleId}>
      <h2 id={titleId} className="modal-title">Add a schedule</h2>
      <form onSubmit={submit} noValidate>
        <div className="modal-body">
          {error ? <Alert tone="danger" title={error} focusOnMount /> : null}
          <TextField label="Name" value={name} onChange={(e) => setName(e.target.value)} required />
          <div className="field">
            <label className="field-label" htmlFor={zoneId}>Time zone</label>
            <select id={zoneId} className="input" value={timeZone} onChange={(e) => setTimeZone(e.target.value)}>
              {zoneOptions(timeZone).map((z) => <option key={z} value={z}>{z}</option>)}
            </select>
          </div>
          <fieldset className="field choice-group">
            <legend className="field-label">Open on</legend>
            {days.map((d, i) => (
              <label key={d.weekday} className="choice">
                <input type="checkbox" checked={ticked[i]} onChange={(e) => setTicked(ticked.with(i, e.target.checked))} /> {d.name}
              </label>
            ))}
          </fieldset>
          <TextField label="Open from" type="time" value={start} onChange={(e) => setStart(e.target.value)} />
          <TextField label="Open until" type="time" value={end} onChange={(e) => setEnd(e.target.value)} hint="Local time in the schedule's zone." />
        </div>
        <div className="modal-actions">
          <button type="button" className="button" onClick={onClose} disabled={busy}>Cancel</button>
          <button type="submit" className="button button-primary" disabled={busy}>Create schedule</button>
        </div>
      </form>
    </Modal>
  );
}

function OverrideDialog({ schedule, busy, error, onClose, onSet }: {
  schedule: Schedule; busy: boolean; error: string | null; onClose: () => void; onSet: (override: ScheduleOverride) => Promise<boolean>;
}) {
  const titleId = useId();
  const legendId = useId();
  const [choice, setChoice] = useState(schedule.override);
  return (
    <Modal open onClose={onClose} labelledBy={titleId}>
      <h2 id={titleId} className="modal-title">Override {schedule.name}</h2>
      <form onSubmit={(e) => { e.preventDefault(); void onSet(choice); }}>
        <div className="modal-body">
          {error ? <Alert tone="danger" title={error} focusOnMount /> : null}
          <fieldset className="field choice-group" role="radiogroup" aria-labelledby={legendId}>
            <legend id={legendId} className="field-label">Override</legend>
            {overrideChoices.map((c) => (
              <label key={c.value} className="choice">
                <input type="radio" name="override" checked={choice === c.value} onChange={() => setChoice(c.value)} /> {c.label}
              </label>
            ))}
          </fieldset>
          <p className="field-hint">An &ldquo;until the next&rdquo; override clears itself at the schedule&rsquo;s next change.</p>
        </div>
        <div className="modal-actions">
          <button type="button" className="button" onClick={onClose} disabled={busy}>Cancel</button>
          <button type="submit" className="button button-primary" disabled={busy}>Set override</button>
        </div>
      </form>
    </Modal>
  );
}
