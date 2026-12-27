import { useId, useState, type FormEvent } from "react";
import { Alert } from "../../components/Alert";
import { DataTable, type Column } from "../../components/DataTable";
import { TextField } from "../../components/TextField";
import { useToast } from "../../components/Toast";
import {
  AgentLoginState,
  useAgentSettings,
  useReasonCodeChanges,
  useReasonCodes,
  useSaveAgentSettings,
  type ReasonCode,
  describeFailure,
} from "../agent/adapter";

// The administrator's sections of the Queues screen: the tenant's reason
// codes and agent policy (pbx-queues design D1, LLD-03 §3.1.1). Task 2.6
// moved them from the Agent page to the Queues screen.
export function AgentAdmin() {
  return (
    <>
      <ReasonCodesSection />
      <SettingsSection />
    </>
  );
}

interface Draft {
  code: string;
  label: string;
  phoneDigits: string;
  productive: boolean;
  alertAfterMinutes: string;
  isDefault: boolean;
}

const emptyDraft: Draft = { code: "", label: "", phoneDigits: "", productive: false, alertAfterMinutes: "", isDefault: false };

function ReasonCodesSection() {
  const heading = useId();
  const codes = useReasonCodes();
  const { save, disable } = useReasonCodeChanges();
  const toast = useToast();
  const [draft, setDraft] = useState<Draft>(emptyDraft);
  const [failure, setFailure] = useState<string | null>(null);
  const [busy, setBusy] = useState(false);

  async function run(work: () => Promise<void>, done: string): Promise<boolean> {
    setBusy(true);
    setFailure(null);
    try {
      await work();
      toast.show(done);
      return true;
    } catch (err) {
      setFailure(describeFailure(err));
      return false;
    } finally {
      setBusy(false);
    }
  }

  async function submit(ev: FormEvent) {
    ev.preventDefault();
    const minutes = draft.alertAfterMinutes.trim() === "" ? 0 : Number(draft.alertAfterMinutes);
    const saved = await run(
      () => save({ code: draft.code.trim(), label: draft.label.trim(), phoneDigits: draft.phoneDigits.trim(), productive: draft.productive, alertAfterMinutes: minutes, isDefault: draft.isDefault }),
      `Reason code ${draft.code.trim()} saved.`,
    );
    if (saved) setDraft(emptyDraft);
  }

  const columns: Column<ReasonCode>[] = [
    { key: "code", header: "Code", render: (r) => r.code },
    { key: "label", header: "Label", render: (r) => r.label },
    { key: "digits", header: "Phone digits", render: (r) => r.phoneDigits || "None" },
    { key: "flags", header: "Notes", render: (r) => [r.isDefault ? "Default" : "", r.productive ? "Productive" : "", r.enabled ? "" : "Disabled"].filter(Boolean).join(", ") },
  ];

  return (
    <section className="card" aria-labelledby={heading}>
      <h2 id={heading}>Reason codes</h2>
      <p>The reasons an agent can give for being Not ready. A code is never deleted, only disabled, so reports keep it.</p>
      {failure ? <Alert tone="danger" title={failure} focusOnMount /> : null}
      {codes.isPending ? <p role="status">Loading reason codes…</p> : null}
      {codes.isError ? <Alert tone="danger" title="Reason codes could not be loaded"><p>{codes.error.message}</p></Alert> : null}
      {codes.data ? (
        <DataTable
          caption="Reason codes of this tenant"
          captionHidden
          columns={columns}
          rows={codes.data}
          rowKey={(r) => r.code}
          rowActions={(r) => (
            <div className="row-actions">
              <button
                type="button"
                className="button"
                aria-label={`Edit ${r.label}`}
                onClick={() => setDraft({ code: r.code, label: r.label, phoneDigits: r.phoneDigits, productive: r.productive, alertAfterMinutes: r.alertAfterMinutes ? String(r.alertAfterMinutes) : "", isDefault: r.isDefault })}
              >
                Edit
              </button>
              {r.enabled ? (
                <button type="button" className="button button-danger" aria-label={`Disable ${r.label}`} disabled={busy} onClick={() => void run(() => disable(r.code), `Reason code ${r.code} disabled.`)}>
                  Disable
                </button>
              ) : null}
            </div>
          )}
          empty={<p>No reason codes yet.</p>}
        />
      ) : null}
      <form onSubmit={(e) => void submit(e)} aria-label="Add or change a reason code">
        <TextField label="Code" hint="Capital letters, digits and _, starting with a letter." value={draft.code} onChange={(e) => setDraft({ ...draft, code: e.target.value })} />
        <TextField label="Label" value={draft.label} onChange={(e) => setDraft({ ...draft, label: e.target.value })} />
        <TextField label="Phone digits" hint="One or two digits a phone feature code uses; optional." value={draft.phoneDigits} onChange={(e) => setDraft({ ...draft, phoneDigits: e.target.value })} />
        <TextField label="Alert after (minutes)" hint="The live view marks an agent this long in the reason; optional." inputMode="numeric" value={draft.alertAfterMinutes} onChange={(e) => setDraft({ ...draft, alertAfterMinutes: e.target.value })} />
        <label className="check">
          <input type="checkbox" checked={draft.productive} onChange={(e) => setDraft({ ...draft, productive: e.target.checked })} /> Counts as productive
        </label>
        <label className="check">
          <input type="checkbox" checked={draft.isDefault} onChange={(e) => setDraft({ ...draft, isDefault: e.target.checked })} /> Default reason
        </label>
        <button type="submit" className="button button-primary" disabled={busy}>Save reason code</button>
      </form>
    </section>
  );
}

function SettingsSection() {
  const heading = useId();
  const loginId = useId();
  const settings = useAgentSettings();
  const save = useSaveAgentSettings();
  const toast = useToast();
  const [loginState, setLoginState] = useState<AgentLoginState | null>(null);
  const [grace, setGrace] = useState<string | null>(null);
  const [failure, setFailure] = useState<string | null>(null);
  const [busy, setBusy] = useState(false);

  const shownLogin = loginState ?? settings.data?.loginState ?? AgentLoginState.READY;
  const shownGrace = grace ?? String(settings.data?.offlineGraceSeconds ?? "");

  async function submit(ev: FormEvent) {
    ev.preventDefault();
    setBusy(true);
    setFailure(null);
    try {
      await save({ loginState: shownLogin, offlineGraceSeconds: Number(shownGrace) });
      setLoginState(null);
      setGrace(null);
      toast.show("Agent settings saved.");
    } catch (err) {
      setFailure(describeFailure(err));
    } finally {
      setBusy(false);
    }
  }

  return (
    <section className="card" aria-labelledby={heading}>
      <h2 id={heading}>Agent settings</h2>
      {failure ? <Alert tone="danger" title={failure} focusOnMount /> : null}
      {settings.isError ? <Alert tone="danger" title="Agent settings could not be loaded"><p>{settings.error.message}</p></Alert> : null}
      <form onSubmit={(e) => void submit(e)} aria-label="Agent settings">
        <div className="field">
          <label className="field-label" htmlFor={loginId}>State after login</label>
          <select id={loginId} className="input" value={String(shownLogin)} disabled={!settings.data} onChange={(e) => setLoginState(Number(e.target.value))}>
            <option value={String(AgentLoginState.READY)}>Ready</option>
            <option value={String(AgentLoginState.NOT_READY)}>Not ready</option>
          </select>
        </div>
        <TextField
          label="Offline grace (seconds)"
          hint="How long a phone may be offline before the agent becomes Not ready: 15 to 600."
          type="number"
          value={shownGrace}
          disabled={!settings.data}
          onChange={(e) => setGrace(e.target.value)}
        />
        <button type="submit" className="button button-primary" disabled={busy || !settings.data}>Save settings</button>
      </form>
    </section>
  );
}
