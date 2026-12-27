import { useEffect, useId, useState } from "react";
import { Alert } from "../../components/Alert";
import { DataTable, type Column } from "../../components/DataTable";
import { usePermissions } from "../auth/permissions";
import { AgentState, useQueueLive, type LiveAgent, type LiveCaller, type QueueLive } from "./adapter";

// The queue status panel (pbx-queues task 5.2, design D8): every queue's
// snapshot, re-read every 5 s while the page is visible, with how old it
// is. It needs pbx.queue.read; anyone without it (an agent) is not offered
// the panel at all, and no request is sent.
export function QueueStatusPanel() {
  const { readsQueues } = usePermissions();
  return readsQueues ? <StatusPanel /> : null;
}

const stateWords: Record<AgentState, string> = {
  [AgentState.UNSPECIFIED]: "Logged out",
  [AgentState.LOGGED_OUT]: "Logged out",
  [AgentState.READY]: "Ready",
  [AgentState.RESERVED]: "Ringing",
  [AgentState.BUSY]: "On a call",
  [AgentState.WRAP_UP]: "Wrap-up",
  [AgentState.NOT_READY]: "Not ready",
};

// duration says a span in words: "40 s", "1 min 35 s", "2 h 5 min".
function duration(ms: number): string {
  const s = Math.max(0, Math.floor(ms / 1000));
  if (s < 60) return `${String(s)} s`;
  const min = Math.floor(s / 60);
  if (min < 60) return s % 60 === 0 ? `${String(min)} min` : `${String(min)} min ${String(s % 60)} s`;
  const h = Math.floor(min / 60);
  return min % 60 === 0 ? `${String(h)} h` : `${String(h)} h ${String(min % 60)} min`;
}

// age says how old a snapshot is, in whole seconds then minutes.
function age(ms: number): string {
  const s = Math.max(0, Math.floor(ms / 1000));
  return s < 60 ? `Updated ${String(s)} s ago` : `Updated ${String(Math.floor(s / 60))} min ago`;
}

// useNow is the clock, re-read every second while the panel is shown, so
// the age and the agents' time in state move between polls.
function useNow(): number {
  const [now, setNow] = useState(() => Date.now());
  useEffect(() => {
    const id = setInterval(() => setNow(Date.now()), 1000);
    return () => clearInterval(id);
  }, []);
  return now;
}

function stateText(a: LiveAgent): string {
  return a.state === AgentState.NOT_READY && a.reason !== "" ? `Not ready: ${a.reason}` : stateWords[a.state];
}

function pendingText(a: LiveAgent): string | null {
  if (a.pending === AgentState.NOT_READY) return "then Not ready";
  if (a.pending === AgentState.LOGGED_OUT) return "then logged out";
  return null;
}

// countsLine is the chosen queue's counts in one sentence: the polite live
// region announces it when, and only when, a figure changes.
function countsLine(q: QueueLive): string {
  const waiting = q.waiting > 0 ? `${q.name}: ${String(q.waiting)} waiting, longest ${duration(q.longestWaitMs)}.` : `${q.name}: 0 waiting.`;
  const c = q.counts;
  return `${waiting} Agents: ${String(c.ready)} ready, ${String(c.reserved)} ringing, ${String(c.busy)} on a call, ${String(c.wrapUp)} in wrap-up, ${String(c.notReady)} not ready, ${String(c.loggedOut)} logged out.`;
}

const summaryColumns: Column<QueueLive>[] = [
  { key: "name", header: "Queue", render: (q) => q.name },
  { key: "waiting", header: "Waiting", render: (q) => q.waiting, numeric: true },
  { key: "longest", header: "Longest wait", render: (q) => (q.waiting > 0 ? duration(q.longestWaitMs) : "—"), numeric: true },
  { key: "ready", header: "Ready", render: (q) => q.counts.ready, numeric: true },
  { key: "reserved", header: "Ringing", render: (q) => q.counts.reserved, numeric: true },
  { key: "busy", header: "On a call", render: (q) => q.counts.busy, numeric: true },
  { key: "wrapUp", header: "Wrap-up", render: (q) => q.counts.wrapUp, numeric: true },
  { key: "notReady", header: "Not ready", render: (q) => q.counts.notReady, numeric: true },
  { key: "loggedOut", header: "Logged out", render: (q) => q.counts.loggedOut, numeric: true },
];

const callerColumns: Column<LiveCaller>[] = [
  { key: "position", header: "Position", render: (c) => c.position, numeric: true },
  { key: "number", header: "Caller", render: (c) => c.number || "Withheld" },
  { key: "waited", header: "Waited", render: (c) => duration(c.waitedMs), numeric: true },
  { key: "priority", header: "Priority", render: (c) => c.priority, numeric: true },
  { key: "status", header: "Status", render: (c) => (c.ringing ? "Ringing an agent" : "Waiting") },
];

function StatusPanel() {
  const heading = useId();
  const pickerId = useId();
  const live = useQueueLive();
  const now = useNow();
  const [chosen, setChosen] = useState<string | null>(null);

  const queues = live.data ?? [];
  const shown = queues.find((q) => q.queueId === chosen) ?? queues.find((q) => q.waiting > 0) ?? queues[0];
  const builtAt = shown?.generatedAt?.getTime() ?? live.dataUpdatedAt;

  const agentColumns: Column<LiveAgent>[] = [
    { key: "name", header: "Agent", render: (a) => a.name },
    {
      key: "state",
      header: "State",
      render: (a) => {
        const pending = pendingText(a);
        return (
          <>
            <span>{stateText(a)}</span>
            {pending ? <span className="field-hint"> ({pending})</span> : null}
          </>
        );
      },
    },
    { key: "for", header: "For", render: (a) => (a.since ? duration(now - a.since.getTime()) : "—"), numeric: true },
    { key: "enabled", header: "In this queue", render: (a) => (a.enabled ? "Enabled" : "Disabled") },
  ];

  return (
    <section className="card" aria-labelledby={heading}>
      <h2 id={heading}>Queue status</h2>
      {live.isPending ? <p role="status">Loading queue status…</p> : null}
      {live.isError && !live.data ? (
        <Alert tone="danger" title="Queue status could not be loaded">
          <p>{live.error.message}</p>
        </Alert>
      ) : null}
      {live.isError && live.data ? (
        <Alert tone="warning" title="Queue status could not be refreshed">
          <p>The figures below are from the last successful read. It is tried again every 5 seconds.</p>
        </Alert>
      ) : null}
      {live.data && !shown ? <p>No queues to show yet.</p> : null}
      {shown ? (
        <>
          <p>{age(now - builtAt)}</p>
          <DataTable caption="Status by queue" captionHidden columns={summaryColumns} rows={queues} rowKey={(q) => q.queueId} />
          <div className="filters">
            <div className="field">
              <label className="field-label" htmlFor={pickerId}>Show details for</label>
              <select id={pickerId} className="input" value={shown.queueId} onChange={(e) => setChosen(e.target.value)}>
                {queues.map((q) => <option key={q.queueId} value={q.queueId}>{q.name}</option>)}
              </select>
            </div>
          </div>
          <p role="status" aria-live="polite" aria-atomic="true">{countsLine(shown)}</p>
          <h3>Waiting callers</h3>
          <DataTable
            caption={`Waiting callers in ${shown.name}`}
            captionHidden
            columns={callerColumns}
            rows={shown.callers}
            rowKey={(c) => c.id}
            empty={<p>No callers waiting.</p>}
          />
          <h3>Agents</h3>
          <DataTable
            caption={`Agents in ${shown.name}`}
            captionHidden
            columns={agentColumns}
            rows={shown.agents}
            rowKey={(a) => a.principalId}
            empty={<p>No members.</p>}
          />
        </>
      ) : null}
    </section>
  );
}
