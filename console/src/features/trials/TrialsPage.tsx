import { useId, useState } from "react";
import { Alert } from "../../components/Alert";
import { DataTable, type Column } from "../../components/DataTable";
import { EmptyState } from "../../components/EmptyState";
import { PageHeader } from "../../components/PageHeader";
import { Pager } from "../../components/Pager";
import { RowActions, type RowAction } from "../../components/RowActions";
import { StatusBadge } from "../../components/StatusBadge";
import type { Tone } from "../../components/icons";
import { usePermissions } from "../auth/permissions";
import { trialStateOrder, useTrials, type TrialRow, type TrialStateView } from "./adapter";
import { endText, extensionsText, purgeDueText, trialStateLabels } from "./copy";
import { TrialActionDialog, type PendingAction } from "./TrialDialogs";

// TrialsPage lists every self-signed-up trial for platform administrators
// (self-signup-google design D10, spec "The Trials view lists every
// trial"), with the purge-due count and the row actions. Everyone else is
// told the page is not theirs and trials are never requested.
export function TrialsPage({ now }: { now?: Date }) {
  const { isPlatformAdmin } = usePermissions();
  if (!isPlatformAdmin) {
    return (
      <>
        <PageHeader title="Trials" />
        <Alert tone="warning" title="Only a platform administrator can manage trials." />
      </>
    );
  }
  return <TrialsList now={now} />;
}

const stateTones: Record<TrialStateView, Tone> = {
  active: "success",
  expired: "warning",
  "purge-due": "danger",
  converted: "info",
};

const dateFormat = new Intl.DateTimeFormat(undefined, { dateStyle: "medium" });

function actionsFor(row: TrialRow, open: (p: PendingAction) => void): RowAction[] {
  const at = (kind: PendingAction["kind"]) => () => open({ row, kind });
  const out: RowAction[] = [];
  if (!row.outboundApproved && (row.state === "active" || row.state === "expired")) {
    out.push({ label: "Approve outbound calls", onSelect: at("approve") });
  }
  out.push({ label: "Extend trial", onSelect: at("extend") });
  out.push({ label: "Convert to full account", onSelect: at("convert") });
  if (row.state === "active") out.push({ label: "End trial now", onSelect: at("end"), destructive: true });
  return out;
}

function TrialsList({ now: fixedNow }: { now?: Date }) {
  // Days left are counted from when the page opened; tests pin it.
  const [now] = useState(() => fixedNow ?? new Date());
  const [state, setState] = useState<TrialStateView | "">("");
  const [page, setPage] = useState(0);
  const [pending, setPending] = useState<PendingAction | null>(null);
  const stateId = useId();
  const trials = useTrials(state, page);

  const columns: Column<TrialRow>[] = [
    {
      key: "company",
      header: "Company",
      render: (r) => (
        <>
          <span>{r.company}</span>
          <span className="cell-detail">{r.adminEmail}</span>
        </>
      ),
    },
    { key: "state", header: "State", render: (r) => <StatusBadge tone={stateTones[r.state]} label={trialStateLabels[r.state]} /> },
    {
      key: "ends",
      header: "Ends",
      render: (r) => (
        <>
          <span>{endText(r, now)}</span>
          {r.endsAt && r.state !== "converted" ? <span className="cell-detail">{dateFormat.format(r.endsAt)}</span> : null}
        </>
      ),
    },
    { key: "extensions", header: "Extensions", numeric: true, render: (r) => extensionsText(r) },
    {
      key: "outbound",
      header: "Outbound calls",
      render: (r) => (r.outboundApproved ? <StatusBadge tone="success" label="Approved" /> : <StatusBadge tone="neutral" label="Needs approval" />),
    },
  ];

  const data = trials.data;
  return (
    <>
      <PageHeader title="Trials" description="Companies created by self sign-up. Approve outbound calls, extend, end or convert a trial." />
      {data && data.purgeDueCount > 0 ? <Alert tone="warning" title={purgeDueText(data.purgeDueCount)} /> : null}
      <div className="filters" role="group" aria-label="Trial filters">
        <div className="field">
          <label className="field-label" htmlFor={stateId}>
            State
          </label>
          <select
            id={stateId}
            className="input"
            value={state}
            onChange={(e) => {
              setState(trialStateOrder.find((s) => s === e.target.value) ?? "");
              setPage(0);
            }}
          >
            <option value="">All states</option>
            {trialStateOrder.map((s) => (
              <option key={s} value={s}>
                {trialStateLabels[s]}
              </option>
            ))}
          </select>
        </div>
      </div>
      {trials.isError ? (
        <Alert tone="danger" title={trials.error.kind === "forbidden" ? "Only a platform administrator can manage trials." : trials.error.message} />
      ) : !data ? (
        <p role="status">Loading trials…</p>
      ) : (
        <>
          <DataTable
            caption="Trials"
            captionHidden
            columns={columns}
            rows={data.rows}
            rowKey={(r) => r.tenantId}
            rowActions={(r) => (r.state === "converted" ? null : <RowActions label={r.company} actions={actionsFor(r, setPending)} />)}
            empty={
              <EmptyState title={state === "" ? "No trials yet" : `No ${trialStateLabels[state].toLowerCase()} trials`}>
                {state === ""
                  ? "A company appears here when someone signs up with Google. Turn sign-up on in Sign-up settings."
                  : "Choose another state to see other trials."}
              </EmptyState>
            }
          />
          <Pager page={page} rowCount={data.rows.length} onPage={setPage} label="Trial pages" />
        </>
      )}
      <TrialActionDialog pending={pending} onClose={() => setPending(null)} />
    </>
  );
}
