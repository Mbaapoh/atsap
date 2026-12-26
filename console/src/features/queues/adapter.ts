import { create } from "@bufbuild/protobuf";
import { timestampDate, type Timestamp } from "@bufbuild/protobuf/wkt";
import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { useApiClients } from "../../api/ApiProvider";
import { callApi, errorDetail, findErrorDetails, toApiError, type ApiError, type ApiErrorKind } from "../../api/errors";
import {
  AgentState,
  FlowDestinationSchema,
  QueueAnnounceMode,
  QueueEntryStatus,
  QueueInUseSchema,
  QueueJoinWhen,
  QueueLeaveWhen,
  QueueSettingsSchema,
  QueueStrategy,
  type FlowDestination,
  type Queue as WireQueue,
  type QueueMember as WireMember,
  type QueueSettings as WireSettings,
  type QueueSnapshot as WireSnapshot,
} from "../../api/gen/atsapbx/v1/pbx_pb";
import { PrincipalStatus } from "../../api/gen/atsapbx/v1/identity_pb";
import { useSession } from "../auth/adapter";

export { AgentState, QueueAnnounceMode, QueueJoinWhen, QueueLeaveWhen, QueueStrategy };

// The queue feature adapter (pbx-queues task 2.6, the frozen 2.0c contract):
// queues and their members as view models, and every refusal as console
// copy. The server's text is compared against the fixed texts the contract
// documents and shown from this file, never rendered as sent.

// Destination is a flow destination as the forms hold it: kind "" is unset.
// A queue destination's ref is the JSON {"queue_id", "priority"}.
export interface Destination {
  kind: string;
  ref: string;
}

export const noDestination: Destination = { kind: "", ref: "" };

// QueueTarget is a queue destination's ref, read.
export interface QueueTarget {
  queueId: string;
  priority: number;
}

export function queueRef(t: QueueTarget): string {
  return JSON.stringify({ queue_id: t.queueId, priority: t.priority });
}

// parseQueueRef reads a queue destination's ref; an unreadable one is an
// unset queue at priority 0.
export function parseQueueRef(ref: string): QueueTarget {
  try {
    const v: unknown = JSON.parse(ref);
    if (typeof v === "object" && v !== null) {
      const id = "queue_id" in v && typeof v.queue_id === "string" ? v.queue_id : "";
      const priority = "priority" in v && typeof v.priority === "number" ? v.priority : 0;
      return { queueId: id, priority };
    }
  } catch {
    // Not JSON: treated as unset below.
  }
  return { queueId: "", priority: 0 };
}

// Settings is a queue's configuration, every field a value (a zero is a
// value, the contract's "no keep or default").
export interface Settings {
  name: string;
  number: string;
  strategy: QueueStrategy;
  weight: number;
  ringSeconds: number;
  retrySeconds: number;
  ringInUse: boolean;
  autopauseAfterMissed: number;
  wrapupSeconds: number;
  maxWaitSeconds: number;
  maxWaiting: number;
  joinWhen: QueueJoinWhen;
  leaveWhen: QueueLeaveWhen;
  leaveGraceSeconds: number;
  overflow: Destination;
  noAgents: Destination;
  full: Destination;
  joinPrompt: string;
  announceMode: QueueAnnounceMode;
  announceFirstSeconds: number;
  announceEverySeconds: number;
  periodicPrompt: string;
  periodicEverySeconds: number;
  agentAnnouncePrompt: string;
  slThresholdSeconds: number;
  shortAbandonSeconds: number;
  enabled: boolean;
}

// defaultSettings are the contract's documented defaults for a new queue;
// the overflow is left for the administrator to choose.
export const defaultSettings: Settings = {
  name: "",
  number: "",
  strategy: QueueStrategy.LONGEST_IDLE,
  weight: 0,
  ringSeconds: 15,
  retrySeconds: 5,
  ringInUse: false,
  autopauseAfterMissed: 2,
  wrapupSeconds: 15,
  maxWaitSeconds: 600,
  maxWaiting: 50,
  joinWhen: QueueJoinWhen.STAFFED,
  leaveWhen: QueueLeaveWhen.UNSTAFFED,
  leaveGraceSeconds: 30,
  overflow: noDestination,
  noAgents: noDestination,
  full: noDestination,
  joinPrompt: "",
  announceMode: QueueAnnounceMode.BOTH,
  announceFirstSeconds: 15,
  announceEverySeconds: 60,
  periodicPrompt: "",
  periodicEverySeconds: 0,
  agentAnnouncePrompt: "",
  slThresholdSeconds: 20,
  shortAbandonSeconds: 5,
  enabled: true,
};

export interface QueueRow {
  id: string;
  // etag is opaque and sent back on the next update.
  etag: string;
  memberCount: number;
  settings: Settings;
}

export interface Member {
  principalId: string;
  name: string;
  position: number;
  penalty: number;
  enabled: boolean;
}

export interface MemberInput {
  principalId: string;
  position: number;
  penalty: number;
  enabled: boolean;
}

// Person is a tenant member who may be added to a queue.
export interface Person {
  principalId: string;
  name: string;
}

const destinationOf = (d: FlowDestination | undefined): Destination => ({ kind: d?.kind ?? "", ref: d?.ref ?? "" });

function toSettings(s: WireSettings | undefined): Settings {
  if (!s) return defaultSettings;
  return {
    name: s.name,
    number: s.number,
    strategy: s.strategy,
    weight: s.weight,
    ringSeconds: s.ringSeconds,
    retrySeconds: s.retrySeconds,
    ringInUse: s.ringInUse,
    autopauseAfterMissed: s.autopauseAfterMissed,
    wrapupSeconds: s.wrapupSeconds,
    maxWaitSeconds: s.maxWaitSeconds,
    maxWaiting: s.maxWaiting,
    joinWhen: s.joinWhen,
    leaveWhen: s.leaveWhen,
    leaveGraceSeconds: s.leaveGraceSeconds,
    overflow: destinationOf(s.overflowDestination),
    noAgents: destinationOf(s.noAgentsDestination),
    full: destinationOf(s.fullDestination),
    joinPrompt: s.joinPrompt,
    announceMode: s.announceMode,
    announceFirstSeconds: s.announceFirstSeconds,
    announceEverySeconds: s.announceEverySeconds,
    periodicPrompt: s.periodicPrompt,
    periodicEverySeconds: s.periodicEverySeconds,
    agentAnnouncePrompt: s.agentAnnouncePrompt,
    slThresholdSeconds: s.slThresholdSeconds,
    shortAbandonSeconds: s.shortAbandonSeconds,
    enabled: s.enabled,
  };
}

function toWireDestination(d: Destination): FlowDestination | undefined {
  return d.kind === "" ? undefined : create(FlowDestinationSchema, { kind: d.kind, ref: d.kind === "hangup" ? "" : d.ref });
}

function toWireSettings(s: Settings): WireSettings {
  return create(QueueSettingsSchema, {
    ...s,
    overflowDestination: toWireDestination(s.overflow),
    noAgentsDestination: toWireDestination(s.noAgents),
    fullDestination: toWireDestination(s.full),
  });
}

function toRow(q: WireQueue): QueueRow {
  return { id: q.queueId, etag: q.etag, memberCount: q.memberCount, settings: toSettings(q.settings) };
}

function toMember(m: WireMember): Member {
  return { principalId: m.principalId, name: m.displayName, position: m.position, penalty: m.penalty, enabled: m.enabled };
}

// ---- Refusals ----

// QueueField names the form field a refusal belongs to.
export type QueueField = "name" | "overflow" | "announceEverySeconds" | "person" | "position" | "penalty";

// QueueRefusal is a refused queue or member change: its message is console
// copy (a known fixed text or the generic text for the error's kind), safe
// to show where the user acted.
export class QueueRefusal extends Error {
  // field is the field the refusal names, when it names one.
  readonly field: QueueField | null;
  // stale: someone else changed the queue (ABORTED); reload it first.
  readonly stale: boolean;

  constructor(message: string, field: QueueField | null, stale: boolean) {
    super(message);
    this.name = "QueueRefusal";
    this.field = field;
    this.stale = stale;
  }
}

// documentedRefusals is the ONE table of the refusal texts the frozen 2.0c
// contract documents (docs/API.md, the queue and member RPC rows), each keyed
// by the Connect code (as its console kind) and the documented text. The
// server's W tests (task 2.5) pin the exact texts. Anything not matched here
// gets the generic copy for its kind, never the raw text.
export interface DocumentedRefusal {
  kind: ApiErrorKind;
  match: string | RegExp;
  field: QueueField | null;
  // text builds the console copy from a pattern's captures.
  text?: (m: RegExpExecArray) => string;
}

export const documentedRefusals: readonly DocumentedRefusal[] = [
  { kind: "invalid", match: "Choose where calls go after the maximum wait", field: "overflow" },
  { kind: "conflict", match: "A queue can't overflow to itself", field: "overflow" },
  { kind: "conflict", match: "These queues overflow into each other", field: "overflow" },
  { kind: "throttled", match: "A tenant can have 200 queues", field: null },
  { kind: "throttled", match: "A queue can have 500 members", field: null },
  { kind: "invalid", match: "Penalty must be 0-9", field: "penalty" },
  { kind: "invalid", match: "Position must be 1-500", field: "position" },
  {
    kind: "invalid",
    match: /^Announcements every (\d{1,5}) s are too frequent \((\d{1,4})-(\d{1,4})\)$/,
    field: "announceEverySeconds",
    text: (m) => `Announcements every ${m[1]} s are too frequent (${m[2]}-${m[3]})`,
  },
  { kind: "exists", match: /^A queue called (.{1,100}) exists$/, field: "name", text: (m) => `A queue called ${m[1]} exists` },
  { kind: "conflict", match: /^(.{1,100}) has no extension$/, field: "person", text: (m) => `${m[1]} has no extension` },
  { kind: "exists", match: /^(.{1,100}) is already in this queue$/, field: "person", text: (m) => `${m[1]} is already in this queue` },
  { kind: "exists", match: /^Position (\d{1,3}) is taken$/, field: "position", text: (m) => `Position ${m[1]} is taken` },
];

function refusal(err: unknown): QueueRefusal {
  const { kind, rawMessage, aborted } = errorDetail(err);
  const api: ApiError = toApiError(err);
  // An Aborted answer means the queue moved on, whatever its text: the
  // standard reload-and-retry copy.
  if (aborted) return new QueueRefusal(api.message, null, true);
  for (const d of documentedRefusals) {
    if (d.kind !== kind) continue;
    if (typeof d.match === "string") {
      if (rawMessage === d.match) return new QueueRefusal(d.match, d.field, false);
      continue;
    }
    const m = d.match.exec(rawMessage);
    if (m && d.text) return new QueueRefusal(d.text(m), d.field, false);
  }
  return new QueueRefusal(api.message, null, false);
}

async function refuse<T>(call: () => Promise<T>): Promise<T> {
  try {
    return await call();
  } catch (err) {
    throw refusal(err);
  }
}

// QueueInUse is a delete refused because something still uses the queue.
// The lists come from the server's QueueInUse detail; the server's message
// is never shown.
export class QueueInUse extends Error {
  readonly flows: readonly string[];
  readonly queues: readonly string[];
  readonly waitingCallers: number;

  constructor(flows: readonly string[], queues: readonly string[], waitingCallers: number) {
    super("queue is in use");
    this.name = "QueueInUse";
    this.flows = flows;
    this.queues = queues;
    this.waitingCallers = waitingCallers;
  }
}

function queueInUse(err: unknown): QueueInUse | null {
  if (errorDetail(err).kind !== "conflict") return null;
  const [d] = findErrorDetails(err, QueueInUseSchema);
  if (!d) return null;
  return new QueueInUse(
    d.flowNames.filter((n) => n !== ""),
    d.queueNames.filter((n) => n !== ""),
    d.waitingCallers,
  );
}

// ---- Reads ----

function useTenantId(): string {
  return useSession().access?.tenantId ?? "";
}

export function useQueues() {
  const { pbx } = useApiClients();
  const tenantId = useTenantId();
  return useQuery<QueueRow[], ApiError>({
    queryKey: ["queues", tenantId],
    queryFn: () => callApi(async () => (await pbx.listQueues({ tenantId })).queues.map(toRow)),
    enabled: tenantId !== "",
  });
}

export interface QueueDetail {
  queue: QueueRow | null;
  members: Member[];
}

// useQueueMembers reads one queue with its members, ordered by position.
export function useQueueMembers(queueId: string | null) {
  const { pbx } = useApiClients();
  const tenantId = useTenantId();
  return useQuery<QueueDetail, ApiError>({
    queryKey: ["queue", tenantId, queueId],
    queryFn: () =>
      callApi(async () => {
        const r = await pbx.getQueue({ tenantId, queueId: queueId ?? "" });
        return { queue: r.queue ? toRow(r.queue) : null, members: r.members.map(toMember) };
      }),
    enabled: tenantId !== "" && queueId !== null,
  });
}

// usePeople lists the tenant's active members, to choose who joins a queue.
export function usePeople(enabled: boolean) {
  const { identity } = useApiClients();
  const tenantId = useTenantId();
  return useQuery<Person[], ApiError>({
    queryKey: ["queue-people", tenantId],
    queryFn: () =>
      callApi(async () => {
        const { principals } = await identity.listPrincipals({ tenantId, limit: 200 });
        return principals
          .flatMap((p) => (p.principal && p.principal.status !== PrincipalStatus.DISABLED ? [p.principal] : []))
          .map((p) => ({ principalId: p.principalId, name: p.displayName || p.email }));
      }),
    enabled: enabled && tenantId !== "",
  });
}

// ---- Queue status (task 5.2, the frozen 5.0c GetQueueLive contract) ----

// QUEUE_LIVE_POLL_MS is how often the status panel re-reads the snapshots
// while the page is visible (design D8: a snapshot, not a stream).
export const QUEUE_LIVE_POLL_MS = 5_000;

export interface AgentCounts {
  ready: number;
  reserved: number;
  busy: number;
  wrapUp: number;
  notReady: number;
  loggedOut: number;
}

export interface LiveCaller {
  id: string;
  position: number;
  waitedMs: number;
  // number is the caller ID as received; "" when withheld.
  number: string;
  priority: number;
  // ringing: an agent is being offered the call (OFFERED).
  ringing: boolean;
}

export interface LiveAgent {
  principalId: string;
  name: string;
  state: AgentState;
  reason: string;
  since: Date | null;
  pending: AgentState;
  enabled: boolean;
}

export interface QueueLive {
  queueId: string;
  name: string;
  // generatedAt is when the server built the snapshot (null if absent).
  generatedAt: Date | null;
  waiting: number;
  longestWaitMs: number;
  counts: AgentCounts;
  callers: LiveCaller[];
  agents: LiveAgent[];
}

const dateOf = (t: Timestamp | undefined): Date | null => (t ? timestampDate(t) : null);

function toLive(s: WireSnapshot): QueueLive {
  const c = s.agentsByState;
  return {
    queueId: s.queueId,
    name: s.name,
    generatedAt: dateOf(s.generatedAt),
    waiting: s.waiting,
    longestWaitMs: Number(s.longestWaitMs),
    counts: { ready: c?.ready ?? 0, reserved: c?.reserved ?? 0, busy: c?.busy ?? 0, wrapUp: c?.wrapUp ?? 0, notReady: c?.notReady ?? 0, loggedOut: c?.loggedOut ?? 0 },
    callers: s.entries.map((e) => ({
      id: e.entryId,
      position: e.position,
      waitedMs: Number(e.waitedMs),
      number: e.callerNumber,
      priority: e.priority,
      ringing: e.status === QueueEntryStatus.OFFERED,
    })),
    agents: s.agents.map((a) => ({
      principalId: a.principalId,
      name: a.displayName,
      state: a.state,
      reason: a.reasonLabel || a.reasonCode,
      since: dateOf(a.stateSince),
      pending: a.pendingState,
      enabled: a.enabled,
    })),
  };
}

// useQueueLive reads every queue's status snapshot and re-reads it every
// QUEUE_LIVE_POLL_MS while the tab is visible; polling stops when the tab
// is hidden (refetchIntervalInBackground false) and when the last screen
// using it unmounts. Only call it for a member with pbx.queue.read.
export function useQueueLive() {
  const { pbx } = useApiClients();
  const tenantId = useTenantId();
  return useQuery<QueueLive[], ApiError>({
    queryKey: ["queue-live", tenantId],
    queryFn: () => callApi(async () => (await pbx.getQueueLive({ tenantId, queueIds: [] })).snapshots.map(toLive)),
    enabled: tenantId !== "",
    refetchInterval: QUEUE_LIVE_POLL_MS,
    refetchIntervalInBackground: false,
  });
}

// ---- Changes ----

export function useQueueChanges() {
  const { pbx } = useApiClients();
  const tenantId = useTenantId();
  const queryClient = useQueryClient();
  const refetch = () => queryClient.invalidateQueries({ queryKey: ["queues", tenantId] });
  const createQueue = useMutation<void, QueueRefusal, Settings>({
    mutationFn: (settings) => refuse(async () => void (await pbx.createQueue({ tenantId, settings: toWireSettings(settings) }))),
    onSuccess: refetch,
  });
  const update = useMutation<void, QueueRefusal, { id: string; etag: string; settings: Settings }>({
    mutationFn: ({ id, etag, settings }) =>
      refuse(async () => void (await pbx.updateQueue({ tenantId, queueId: id, etag, settings: toWireSettings(settings) }))),
    // A stale save re-reads the list so Reload shows what the other change left.
    onSettled: refetch,
  });
  const remove = useMutation<void, QueueRefusal | QueueInUse | ApiError, string>({
    mutationFn: async (id) => {
      try {
        await pbx.deleteQueue({ tenantId, queueId: id });
      } catch (err) {
        throw queueInUse(err) ?? toApiError(err);
      }
    },
    onSuccess: refetch,
  });
  return { create: createQueue.mutateAsync, update: update.mutateAsync, remove: remove.mutateAsync };
}

export function useMemberChanges(queueId: string) {
  const { pbx } = useApiClients();
  const tenantId = useTenantId();
  const queryClient = useQueryClient();
  const refetch = () =>
    Promise.all([
      queryClient.invalidateQueries({ queryKey: ["queue", tenantId, queueId] }),
      queryClient.invalidateQueries({ queryKey: ["queues", tenantId] }),
    ]);
  const add = useMutation<void, QueueRefusal, MemberInput>({
    mutationFn: (m) => refuse(async () => void (await pbx.addQueueMember({ tenantId, queueId, ...m }))),
    onSuccess: refetch,
  });
  const update = useMutation<void, QueueRefusal, MemberInput>({
    mutationFn: (m) => refuse(async () => void (await pbx.updateQueueMember({ tenantId, queueId, ...m }))),
    onSuccess: refetch,
  });
  const remove = useMutation<void, QueueRefusal, string>({
    mutationFn: (principalId) => refuse(async () => void (await pbx.removeQueueMember({ tenantId, queueId, principalId }))),
    onSuccess: refetch,
  });
  return { add: add.mutateAsync, update: update.mutateAsync, remove: remove.mutateAsync };
}

// describeFailure is the console copy for whatever a change threw.
export function describeFailure(err: unknown): string {
  return err instanceof QueueRefusal ? err.message : toApiError(err).message;
}
