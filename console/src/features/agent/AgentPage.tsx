import { useEffect, useId, useRef, useState } from "react";
import { Alert } from "../../components/Alert";
import { PageHeader } from "../../components/PageHeader";
import { StatusBadge } from "../../components/StatusBadge";
import { useToast } from "../../components/Toast";
import { AgentState, useAgentChanges, useMyAgent, useOwnExtensions, useReasonCodes, describeFailure, type MyAgent, type MyQueue } from "./adapter";

const description = "Your availability for queue calls. Only Ready agents are offered calls.";

// stateText is the one line that says what the agent is; the live region
// announces it when (and only when) it changes.
const stateWords: Record<AgentState, string> = {
  [AgentState.UNSPECIFIED]: "Logged out",
  [AgentState.LOGGED_OUT]: "Logged out",
  [AgentState.READY]: "Ready",
  [AgentState.RESERVED]: "Ringing",
  [AgentState.BUSY]: "On a call",
  [AgentState.WRAP_UP]: "Wrap-up",
  [AgentState.NOT_READY]: "Not ready",
};

function stateText(a: MyAgent): string {
  return a.state === AgentState.NOT_READY ? `Not ready: ${a.reasonLabel || a.reasonCode}` : stateWords[a.state];
}

// useAutopauseToast tells the agent once, when the system (not they)
// paused them after missed calls. Opening the page on an agent who was
// already paused is not news and shows nothing.
function useAutopauseToast(agent: MyAgent | null | undefined) {
  const toast = useToast();
  const previous = useRef<MyAgent | null | undefined>(undefined);
  useEffect(() => {
    const before = previous.current;
    previous.current = agent;
    if (!before || !agent) return;
    if (agent.state === AgentState.NOT_READY && agent.reasonCode === "missed" && before.reasonCode !== "missed") {
      toast.show("You missed 2 calls and were set to Not ready", "warning");
    }
  }, [agent, toast]);
}

// useSecondsLeft counts down to until, ticking once a second; null when
// there is nothing to count.
function useSecondsLeft(until: Date | null): number | null {
  const [now, setNow] = useState(() => Date.now());
  useEffect(() => {
    if (!until) return undefined;
    const timer = setInterval(() => setNow(Date.now()), 1000);
    return () => clearInterval(timer);
  }, [until]);
  if (!until) return null;
  return Math.max(0, Math.ceil((until.getTime() - now) / 1000));
}

function clock(seconds: number): string {
  return `${Math.floor(seconds / 60)}:${String(seconds % 60).padStart(2, "0")}`;
}

export function AgentPage() {
  const mine = useMyAgent(true);
  useAutopauseToast(mine.data);
  return (
    <section className="page" aria-labelledby="page-title">
      <PageHeader title="Agent" description={description} />
      {mine.isPending ? <p role="status">Loading your agent status…</p> : null}
      {mine.isError ? <Alert tone="danger" title="Your agent status could not be loaded"><p>{mine.error.message}</p></Alert> : null}
      {mine.data === null ? (
        <div className="card">
          <p>You are not an agent</p>
          <p>Ask an administrator to add you to a queue. The Agent page appears once you are a member of one.</p>
        </div>
      ) : null}
      {mine.data ? <AgentPanel agent={mine.data} /> : null}
      {mine.data ? <MyQueues queues={mine.data.queues} /> : null}
    </section>
  );
}

function waitingText(n: number): string {
  if (n === 0) return "no callers waiting";
  return n === 1 ? "1 caller waiting" : `${n} callers waiting`;
}

// MyQueues lists the queues the agent takes calls from, with the callers
// waiting in each as of the last read (it re-reads with the agent).
function MyQueues({ queues }: { queues: MyQueue[] }) {
  const heading = useId();
  return (
    <section className="card" aria-labelledby={heading}>
      <h2 id={heading}>Your queues</h2>
      {queues.length === 0 ? (
        <p>You are not in any queue. Ask an administrator to add you to one.</p>
      ) : (
        <ul aria-labelledby={heading}>
          {queues.map((q) => (
            <li key={q.id}>{`${q.name}: ${waitingText(q.waiting)}${q.enabled ? "" : " (no calls offered to you)"}`}</li>
          ))}
        </ul>
      )}
    </section>
  );
}

function AgentPanel({ agent }: { agent: MyAgent }) {
  const changes = useAgentChanges();
  const loggedOut = agent.state === AgentState.LOGGED_OUT;
  const reasons = useReasonCodes();
  const own = useOwnExtensions(loggedOut);
  const [failure, setFailure] = useState<string | null>(null);
  const [busy, setBusy] = useState(false);
  const [extension, setExtension] = useState("");
  const [reason, setReason] = useState("");
  const reasonId = useId();
  const extensionId = useId();
  const left = useSecondsLeft(agent.state === AgentState.WRAP_UP ? agent.wrapUpUntil : null);

  const selectable = (reasons.data ?? []).filter((r) => r.enabled);
  const chosenReason = selectable.some((r) => r.code === reason) ? reason : (selectable.find((r) => r.isDefault) ?? selectable[0])?.code ?? "";
  const extensions = own.data ?? [];
  const chosenExtension = extensions.some((e) => e.id === extension) ? extension : extensions.length === 1 ? (extensions[0]?.id ?? "") : "";

  // act runs one change and shows its refusal, in console words, in place.
  async function act(work: () => Promise<void>) {
    setBusy(true);
    setFailure(null);
    try {
      await work();
    } catch (err) {
      setFailure(describeFailure(err));
    } finally {
      setBusy(false);
    }
  }

  const pending =
    agent.pendingState === AgentState.LOGGED_OUT
      ? "Logged out after this call"
      : agent.pendingState === AgentState.NOT_READY
        ? "Not ready after this call"
        : null;
  const pendingReason = reasons.data?.find((r) => r.code === agent.pendingReasonCode)?.label ?? agent.pendingReasonCode;

  return (
    <div className="card">
      {failure ? <Alert tone="danger" title={failure} focusOnMount /> : null}
      <div role="status" aria-label="Agent status">
        <p>
          <strong>{stateText(agent)}</strong>
        </p>
        {pending ? <StatusBadge tone="warning" label={pending} /> : null}
      </div>
      {!loggedOut ? <p>{`Extension ${agent.extensionNumber}`}</p> : null}
      {pending && agent.pendingState === AgentState.NOT_READY && pendingReason ? <p>{`Reason: ${pendingReason}`}</p> : null}
      {left !== null ? (
        <p>
          {`Wrap-up ends in ${clock(left)}`}{" "}
          <button type="button" className="button" disabled={busy} onClick={() => void act(changes.finishWrapUp)}>
            Finish wrap-up
          </button>
        </p>
      ) : null}

      {loggedOut ? (
        <form
          className="filters"
          onSubmit={(e) => {
            e.preventDefault();
            void act(() => changes.login(chosenExtension));
          }}
        >
          {extensions.length > 1 ? (
            <div className="field">
              <label className="field-label" htmlFor={extensionId}>Extension</label>
              <select id={extensionId} className="input" value={chosenExtension} onChange={(e) => setExtension(e.target.value)}>
                <option value="">Choose an extension</option>
                {extensions.map((e) => (
                  <option key={e.id} value={e.id}>{e.name ? `${e.number} ${e.name}` : e.number}</option>
                ))}
              </select>
            </div>
          ) : null}
          <button type="submit" className="button button-primary" disabled={busy}>Log in</button>
        </form>
      ) : (
        <div className="filters">
          <button
            type="button"
            className="button button-primary"
            disabled={busy}
            onClick={() => void act(() => changes.setState({ ready: true, version: agent.version }))}
          >
            Ready
          </button>
          <div className="field">
            <label className="field-label" htmlFor={reasonId}>Reason</label>
            <select id={reasonId} className="input" value={chosenReason} onChange={(e) => setReason(e.target.value)}>
              {selectable.map((r) => (
                <option key={r.code} value={r.code}>{r.label}</option>
              ))}
            </select>
          </div>
          <button
            type="button"
            className="button"
            disabled={busy || chosenReason === ""}
            onClick={() => void act(() => changes.setState({ ready: false, reasonCode: chosenReason, version: agent.version }))}
          >
            Not ready
          </button>
          <button type="button" className="button" disabled={busy} onClick={() => void act(changes.logout)}>
            Log out
          </button>
        </div>
      )}
    </div>
  );
}
