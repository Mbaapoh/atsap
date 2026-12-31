import { useId, useRef, useState, type FormEvent } from "react";
import { flushSync } from "react-dom";
import { ApiError, toApiError } from "../../api/errors";
import { Alert } from "../../components/Alert";
import { DataTable, type Column } from "../../components/DataTable";
import { Modal } from "../../components/Modal";
import { PageHeader } from "../../components/PageHeader";
import { TextField } from "../../components/TextField";
import { inUseNames } from "../../components/text";
import { useToast } from "../../components/Toast";
import { usePermissions } from "../auth/permissions";
import { useExtensionDirectory } from "../extensions/adapter";
import { useQueues } from "../queues/adapter";
import { useSchedules } from "../schedules/adapter";
import { mailboxLabel, useMailboxes } from "../voicemail/adapter";
import { FlowInUse, FlowRefusal, NumberTaken, useFlowChanges, useFlows, useFlowVersions, useHolidayChanges, useHolidays, type Flow, type FlowInput, type GraphInit } from "./adapter";
import { FlowEditor, type Named } from "./FlowEditor";
import { draftFromWire, draftToWire, localProblem, serverProblem, type Draft, type Problem } from "./graph";

const pageDescription = "A DID enters a call flow: schedules, menus and prompts that end at an extension, another flow, an external number or a hang-up.";

// inUseText names the flows that still enter a flow being deleted and the
// queues that send callers to it, so the administrator knows which to
// change first.
function inUseText(name: string, flows: readonly string[], queues: readonly string[]): string {
  if (flows.length === 0 && queues.length === 0) return `Call flow ${name} is still entered by another call flow. Change that flow first, then delete it.`;
  return `Call flow ${name} is still entered by ${inUseNames(flows, queues)}`;
}

// Call flows are offered to administrators only (console-review-fixes design
// decision 6). Anyone else reaching /flows is told why, and no flow or holiday
// request is sent: the queries live in FlowsAdmin, which is never mounted.
export function FlowsPage() {
  const { canAdminister } = usePermissions();
  if (canAdminister) return <FlowsAdmin />;
  return (
    <section className="page" aria-labelledby="page-title">
      <PageHeader title="Call flows" description={pageDescription} />
      <p>Managing call flows needs administrator rights. Ask a tenant administrator to change routing.</p>
    </section>
  );
}

function FlowsAdmin() {
  const flows = useFlows();
  const holidays = useHolidays();
  const extensions = useExtensionDirectory();
  const schedules = useSchedules();
  const queues = useQueues();
  const mailboxes = useMailboxes(0, 200);
  const { create, publish, rollback, remove } = useFlowChanges();
  const holiday = useHolidayChanges();
  const toast = useToast();
  const [adding, setAdding] = useState(false);
  const [editing, setEditing] = useState<Flow | null>(null);
  const [versionsFor, setVersionsFor] = useState<Flow | null>(null);
  const [failure, setFailure] = useState<string | null>(null);
  // A rollback refusal belongs to the open Versions dialog.
  const [versionsError, setVersionsError] = useState<string | null>(null);
  const [busy, setBusy] = useState(false);
  // One failure is shown at a time: the latest one, where it happened.
  function pageFailure(err: unknown, message = toApiError(err).message) {
    setVersionsError(null);
    setFailure(message);
  }

  // The dialog shows extension numbers from the directory, read once when
  // it opens; opening it before the directory has loaded would show raw ids
  // and refuse the publish, so the dialog stays shut until it is here.
  const directoryReady = extensions.isSuccess;

  const columns: Column<Flow>[] = [
    { key: "number", header: "Number", render: (f) => f.number, numeric: true },
    { key: "name", header: "Name", render: (f) => f.name },
    { key: "version", header: "Version", render: (f) => `v${f.activeVersion}` },
  ];

  // A create or publish refusal belongs to the open dialog: these rethrow
  // it for the dialog to place on the step it names.
  async function onCreate(input: FlowInput) {
    setBusy(true);
    setFailure(null);
    try {
      await create(input);
      setAdding(false);
      toast.show(`Call flow ${input.name} created.`);
    } finally {
      setBusy(false);
    }
  }

  async function onPublish(flow: Flow, graph: GraphInit) {
    setBusy(true);
    setFailure(null);
    try {
      await publish({ id: flow.id, graph });
      setEditing(null);
      toast.show(`Call flow ${flow.name} published as v${flow.activeVersion + 1}.`);
    } finally {
      setBusy(false);
    }
  }

  async function onDelete(flow: Flow) {
    if (!window.confirm(`Delete call flow ${flow.name}? Its DID stops routing.`)) return;
    setBusy(true);
    try { await remove(flow.id); toast.show(`Call flow ${flow.name} deleted.`); }
    catch (err) { pageFailure(err, err instanceof FlowInUse ? inUseText(flow.name, err.flows, err.queues) : undefined); }
    finally { setBusy(false); }
  }

  return (
    <section className="page" aria-labelledby="page-title">
      <PageHeader
        title="Call flows"
        description={pageDescription}
        action={<button type="button" className="button button-primary" onClick={() => setAdding(true)} disabled={!directoryReady}>Add flow</button>}
      />
      {failure ? <Alert tone="danger" title={failure} /> : null}
      {flows.isPending ? <p role="status">Loading call flows…</p> : null}
      {extensions.isPending ? <p role="status">Loading extensions…</p> : null}
      {extensions.isError ? <Alert tone="danger" title="Extensions could not be loaded"><p>{extensions.error.message}</p></Alert> : null}
      {flows.isError ? <Alert tone="danger" title="Call flows could not be loaded"><p>{flows.error.message}</p></Alert> : null}
      {flows.data ? (
        <DataTable
          caption="Call flows of this tenant"
          captionHidden
          columns={columns}
          rows={flows.data}
          rowKey={(f) => f.id}
          rowActions={(f) => (
            <div className="row-actions">
              <button type="button" className="button" onClick={() => setEditing(f)} disabled={busy || !directoryReady}>Publish…</button>
              <button type="button" className="button" onClick={() => { setVersionsError(null); setVersionsFor(f); }} disabled={busy}>Versions</button>
              <button type="button" className="button button-danger" onClick={() => void onDelete(f)} disabled={busy}>Delete</button>
            </div>
          )}
          empty={<p>No call flows yet.</p>}
        />
      ) : null}

      <FlowDialog
        key={editing?.id ?? `new-${adding}`}
        open={adding || editing !== null}
        flow={editing}
        extensions={extensions.data ?? []}
        flows={(flows.data ?? []).filter((f) => f.id !== editing?.id).map((f) => ({ id: f.id, name: f.name }))}
        schedules={(schedules.data ?? []).map((s) => ({ id: s.id, name: s.name }))}
        queues={(queues.data ?? []).map((q) => ({ id: q.id, name: q.settings.name }))}
        mailboxes={(mailboxes.data ?? []).map((m) => ({ id: m.id, name: mailboxLabel(m) }))}
        busy={busy}
        onClose={() => { setAdding(false); setEditing(null); }}
        onCreate={onCreate}
        onPublish={onPublish}
      />
      <VersionsDialog
        busy={busy}
        flow={versionsFor}
        error={versionsError}
        onClose={() => { setVersionsFor(null); setVersionsError(null); }}
        onRollback={async (flow, version) => {
          if (!window.confirm(`Roll back ${flow.name} to v${version}? Calls to its DID use v${version} straight away.`)) return;
          setBusy(true);
          setFailure(null);
          setVersionsError(null);
          try { await rollback({ id: flow.id, version }); toast.show(`Call flow ${flow.name} rolled back to v${version}.`); setVersionsFor(null); }
          catch (err) { setVersionsError(toApiError(err).message); }
          finally { setBusy(false); }
        }}
      />

      <section aria-labelledby="holidays-title" className="overview-section">
        <div className="section-header"><h2 id="holidays-title">Holidays</h2></div>
        <HolidayForm busy={busy} onAdd={async (day, name) => {
          setBusy(true);
          try { await holiday.add({ day, name }); toast.show("Holiday added."); }
          catch (err) { pageFailure(err); }
          finally { setBusy(false); }
        }} />
        {holidays.data?.length ? (
          <DataTable caption="Holidays" captionHidden columns={[
            { key: "day", header: "Day", render: (h) => h.day },
            { key: "name", header: "Name", render: (h) => h.name || "—" },
          ]} rows={holidays.data} rowKey={(h) => h.day} rowActions={(h) => (
            <button type="button" className="button" onClick={() => void holiday.remove(h.day).catch((err: unknown) => pageFailure(err))} disabled={busy}>Remove</button>
          )} empty={<p>No holidays.</p>} />
        ) : null}
      </section>
    </section>
  );
}

function FlowDialog({ open, flow, extensions, flows, schedules, queues, mailboxes, busy, onClose, onCreate, onPublish }: {
  open: boolean; flow: Flow | null; extensions: { id: string; number: string }[]; flows: Named[]; schedules: Named[]; queues: Named[]; mailboxes: Named[]; busy: boolean;
  onClose: () => void; onCreate: (i: FlowInput) => Promise<void>; onPublish: (f: Flow, g: GraphInit) => Promise<void>;
}) {
  const titleId = useId();
  const alertId = useId();
  const formRef = useRef<HTMLFormElement>(null);
  const [number, setNumber] = useState(flow?.number ?? "");
  const [name, setName] = useState(flow?.name ?? "");
  // The draft starts from the whole active revision, read once on open;
  // extensions the directory no longer lists show as their raw id.
  const [initial] = useState(() => draftFromWire(flow?.graph, extensions));
  const [draft, setDraft] = useState<Draft>(initial.draft);
  // One refusal at a time: a field's (local or the server's, naming a
  // node) or, when the server names no node, the dialog's alert.
  const [problem, setProblem] = useState<Problem | null>(null);
  const [alert, setAlert] = useState<string | null>(null);
  // The server's refusal of the DID number, shown on that field.
  const [numberError, setNumberError] = useState<string | null>(null);
  const numberRef = useRef<HTMLInputElement>(null);

  // focusField moves focus to the field a refusal names, once it is
  // rendered invalid (CONSOLE-DESIGN "Forms").
  function focusField(target: string) {
    const fields = formRef.current?.querySelectorAll<HTMLElement>("[data-field]") ?? [];
    Array.from(fields).find((f) => f.dataset.field === target)?.focus();
  }

  function refuse(p: Problem) {
    flushSync(() => { setAlert(null); setProblem(p); });
    focusField(p.target);
  }

  async function submit(ev: FormEvent) {
    ev.preventDefault();
    const local = localProblem(draft, extensions, initial.retired);
    if (local) return refuse(local);
    setProblem(null);
    setAlert(null);
    setNumberError(null);
    const graph = draftToWire(draft, extensions);
    try {
      if (flow) await onPublish(flow, graph);
      else await onCreate({ number, name, graph });
    } catch (err) {
      if (err instanceof NumberTaken) {
        flushSync(() => setNumberError(err.fieldText));
        numberRef.current?.focus();
        return undefined;
      }
      const placed = err instanceof FlowRefusal ? serverProblem(draft, err.node, err.reason) : null;
      if (placed) return refuse(placed);
      setAlert(err instanceof FlowRefusal ? new ApiError("invalid").message : toApiError(err).message);
    }
    return undefined;
  }

  function change(d: Draft) {
    setDraft(d);
    // A local refusal clears once its form changes; the server's once its
    // field does (onFieldEdit) or on the next attempt.
    if (problem && !problem.server) setProblem(null);
  }

  return (
    <Modal open={open} onClose={() => (busy ? undefined : onClose())} labelledBy={titleId} className="modal flow-dialog">
      <h2 id={titleId} className="modal-title">{flow ? `Publish ${flow.name}` : "Add a call flow"}</h2>
      <form ref={formRef} onSubmit={(e) => void submit(e)} noValidate>
        <div className="modal-body">
          {alert ? <Alert tone="danger" title={alert} focusOnMount /> : null}
          {problem?.server ? <div id={alertId}><Alert tone="danger" title={problem.message} /></div> : null}
          {!flow ? <TextField label="DID number" value={number} onChange={(e) => { setNumber(e.target.value); setNumberError(null); }} error={numberError} inputRef={numberRef} required /> : <p>DID: <strong>{flow.number}</strong></p>}
          {!flow ? <TextField label="Name" value={name} onChange={(e) => setName(e.target.value)} required /> : null}
          <FlowEditor draft={draft} onChange={change} problem={problem} alertId={alertId} onFieldEdit={() => setProblem(null)} extensions={extensions} flows={flows} schedules={schedules} queues={queues} mailboxes={mailboxes} />
        </div>
        <div className="modal-actions">
          <button type="button" className="button" onClick={onClose} disabled={busy}>Cancel</button>
          <button type="submit" className="button button-primary" disabled={busy}>{flow ? "Publish version" : "Create flow"}</button>
        </div>
      </form>
    </Modal>
  );
}

function VersionsDialog({ flow, error, busy, onClose, onRollback }: { flow: Flow | null; error: string | null; busy: boolean; onClose: () => void; onRollback: (f: Flow, v: number) => Promise<void> }) {
  const versions = useFlowVersions(flow?.id ?? null);
  if (!flow) return null;
  return (
    <Modal open onClose={onClose} labelledBy="versions-title">
      <h2 id="versions-title" className="modal-title">Versions of {flow.name}</h2>
      <div className="modal-body">
        {error ? <Alert tone="danger" title={error} focusOnMount /> : null}
        {versions.isPending ? <p role="status">Loading versions…</p> : null}
        <DataTable caption="Flow versions" captionHidden columns={[
          { key: "version", header: "Version", render: (v) => `v${v.version}` },
          { key: "published", header: "Published", render: (v) => v.publishedAt?.toLocaleString() ?? "—" },
        ]} rows={versions.data ?? []} rowKey={(v) => String(v.version)} rowActions={(v) => (
          v.version === flow.activeVersion ? null : (
            <button type="button" className="button" onClick={() => void onRollback(flow, v.version)} disabled={busy}>Roll back</button>
          )
        )} empty={<p>No versions.</p>} />
      </div>
      <div className="modal-actions"><button type="button" className="button" onClick={onClose} disabled={busy}>Close</button></div>
    </Modal>
  );
}

function HolidayForm({ busy, onAdd }: { busy: boolean; onAdd: (day: string, name: string) => Promise<void> }) {
  const dayId = useId();
  const nameId = useId();
  const [day, setDay] = useState("");
  const [name, setName] = useState("");
  return (
    <form className="filter-bar" onSubmit={(e) => { e.preventDefault(); if (day) void onAdd(day, name); setName(""); }}>
      <div className="field"><label className="field-label" htmlFor={dayId}>Day</label><input id={dayId} className="input" type="date" value={day} onChange={(e) => setDay(e.target.value)} /></div>
      <div className="field"><label className="field-label" htmlFor={nameId}>Name</label><input id={nameId} className="input" value={name} onChange={(e) => setName(e.target.value)} /></div>
      <button type="submit" className="button" disabled={busy || !day}>Add holiday</button>
    </form>
  );
}
