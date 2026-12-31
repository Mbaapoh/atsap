// Test-only MSW handlers for the queue and member contract (pbx-queues task
// 2.0c) and the queue status snapshot (task 5.0c), typed by the generated PbxService descriptors in the same way as
// the agent mocks (./agent): requests are decoded with their generated
// schema and responses built with create(), so a contract change breaks
// these mocks at compile time. The console builds the Queues screen and the
// flow picker's Queue destination against them until task 2.5 lands the
// backend (design.md "Integrate per task"). They are stateless: each answer
// is derived from the request and the fixtures below, so no test leaks
// state into another.
import { create, type MessageInitShape } from "@bufbuild/protobuf";
import { timestampFromDate } from "@bufbuild/protobuf/wkt";
import {
  AgentQueueSchema,
  AgentState,
  PbxService,
  QueueEntryStatus,
  QueueAnnounceMode,
  QueueInUseSchema,
  QueueJoinWhen,
  QueueLeaveWhen,
  QueueMemberSchema,
  QueueSchema,
  QueueSettingsSchema,
  QueueSnapshotSchema,
  QueueStrategy,
  type AgentQueue,
  type Queue,
  type QueueMember,
  type QueueSettings,
  type QueueSnapshot,
} from "../gen/atsapbx/v1/pbx_pb";
import { errorDetail } from "../testing";
import { ConnectRefusal, pbxHandler } from "./agent";
import { mailboxFixtures } from "./voicemail";

const m = PbxService.method;

// The documented defaults (QueueSettings comments; LLD-03 §3.3 DDL) with a
// hang-up overflow, so a test can save a valid queue by changing one field.
const defaultSettingsInit: MessageInitShape<typeof QueueSettingsSchema> = {
  name: "Support",
  strategy: QueueStrategy.LONGEST_IDLE,
  ringSeconds: 15,
  retrySeconds: 5,
  autopauseAfterMissed: 2,
  wrapupSeconds: 15,
  maxWaitSeconds: 600,
  maxWaiting: 50,
  joinWhen: QueueJoinWhen.STAFFED,
  leaveWhen: QueueLeaveWhen.UNSTAFFED,
  leaveGraceSeconds: 30,
  overflowDestination: { kind: "hangup" },
  announceMode: QueueAnnounceMode.BOTH,
  announceFirstSeconds: 15,
  announceEverySeconds: 60,
  slThresholdSeconds: 20,
  shortAbandonSeconds: 5,
  enabled: true,
};

export const defaultQueueSettings: QueueSettings = create(QueueSettingsSchema, defaultSettingsInit);

export const queueIds = {
  support: "00000000-0000-4000-8000-000000000b01",
  // Entered by the "Main menu" flow: its delete is refused with a detail.
  sales: "00000000-0000-4000-8000-000000000b02",
  // Three callers are waiting: its delete is refused with the count.
  billing: "00000000-0000-4000-8000-000000000b03",
  // Another queue overflows here: its delete is refused naming that queue.
  overflowTarget: "00000000-0000-4000-8000-000000000b04",
  // What CreateQueue answers.
  created: "00000000-0000-4000-8000-000000000b99",
} as const;

export const principalIds = {
  ana: "00000000-0000-4000-8000-0000000000a1",
  ben: "00000000-0000-4000-8000-0000000000a2",
  // A tenant member who owns no extension.
  chi: "00000000-0000-4000-8000-0000000000a3",
  dora: "00000000-0000-4000-8000-0000000000a4",
} as const;

const names: Record<string, string> = {
  [principalIds.ana]: "Ana Ndip",
  [principalIds.ben]: "Ben Tabi",
  [principalIds.chi]: "Chi Fon",
  [principalIds.dora]: "Dora Ewane",
};

// QueueSettingsPatch is some typed QueueSettings fields to change.
export type QueueSettingsPatch = Partial<Omit<QueueSettings, "$typeName" | "$unknown">>;

// settingsWith is a typed copy of the default settings with patch applied,
// so nested messages stay typed on the wire.
export const settingsWith = (patch: QueueSettingsPatch): QueueSettings => create(QueueSettingsSchema, { ...defaultQueueSettings, ...patch });

const queue = (queueId: string, patch: QueueSettingsPatch, memberCount: number): Queue =>
  create(QueueSchema, { queueId, settings: settingsWith(patch), memberCount, etag: "1" });

const member = (init: MessageInitShape<typeof QueueMemberSchema>): QueueMember => create(QueueMemberSchema, { enabled: true, ...init });

export const queueFixtures = {
  support: queue(queueIds.support, { name: "Support", number: "600" }, 2),
  sales: queue(queueIds.sales, { name: "Sales", strategy: QueueStrategy.RING_ALL }, 0),
  billing: queue(queueIds.billing, { name: "Billing", strategy: QueueStrategy.ROUND_ROBIN }, 0),
  // Support's members, ordered by position.
  supportMembers: [
    member({ principalId: principalIds.ana, displayName: "Ana Ndip", position: 1, penalty: 0 }),
    member({ principalId: principalIds.ben, displayName: "Ben Tabi", position: 2, penalty: 1 }),
  ] as readonly QueueMember[],
};

const byId = new Map<string, Queue>([queueFixtures.support, queueFixtures.sales, queueFixtures.billing].map((q) => [q.queueId, q]));

// The agent's member queues (GetMyAgentResponse field 2), for tests that
// override getMyAgent with them.
export const agentQueueFixtures: readonly AgentQueue[] = [
  create(AgentQueueSchema, { queueId: queueIds.billing, name: "Billing", waiting: 3, enabled: true }),
  create(AgentQueueSchema, { queueId: queueIds.support, name: "Support", waiting: 0, enabled: true }),
];

// The queue status snapshots (GetQueueLive, pbx-queues task 5.0c, design
// D8), all built at queueLiveGeneratedAt: a test that shows "updated N s
// ago" pins its clock N s later. Support has two callers holding (one
// ringing Ana, one on music) and Ben not ready; Sales and Billing are idle.
export const queueLiveGeneratedAt = new Date("2026-12-26T10:00:00Z");
const generatedAt = timestampFromDate(queueLiveGeneratedAt);
const since = (iso: string) => timestampFromDate(new Date(iso));

type SnapshotInit = Omit<Exclude<MessageInitShape<typeof QueueSnapshotSchema>, QueueSnapshot>, "queueId" | "name" | "generatedAt">;

const snapshot = (queueId: string, name: string, init: SnapshotInit = {}): QueueSnapshot =>
  create(QueueSnapshotSchema, { queueId, name, generatedAt, agentsByState: {}, ...init });

export const queueLiveFixtures = {
  support: snapshot(queueIds.support, "Support", {
    waiting: 2,
    longestWaitMs: 95_000n,
    agentsByState: { reserved: 1, notReady: 1 },
    entries: [
      { entryId: "00000000-0000-4000-8000-000000000e01", position: 1, waitedMs: 95_000n, callerNumber: "+237670000001", status: QueueEntryStatus.OFFERED, priority: 5 },
      { entryId: "00000000-0000-4000-8000-000000000e02", position: 2, waitedMs: 40_000n, callerNumber: "", status: QueueEntryStatus.WAITING, priority: 0 },
    ],
    agents: [
      { principalId: principalIds.ana, displayName: "Ana Ndip", state: AgentState.RESERVED, stateSince: since("2026-12-26T09:59:55Z"), enabled: true },
      {
        principalId: principalIds.ben,
        displayName: "Ben Tabi",
        state: AgentState.NOT_READY,
        reasonCode: "LUNCH",
        reasonLabel: "Lunch",
        stateSince: since("2026-12-26T09:30:00Z"),
        enabled: true,
      },
    ],
  }),
  sales: snapshot(queueIds.sales, "Sales"),
  billing: snapshot(queueIds.billing, "Billing"),
};

const liveById = new Map<string, QueueSnapshot>(Object.values(queueLiveFixtures).map((x) => [x.queueId, x]));

const noSuchQueue = new ConnectRefusal("not_found", "No such queue");
const noSuchMember = new ConnectRefusal("not_found", "No such member");

// overflowsTo reports whether s overflows to the queue queueId (a queue
// destination's ref is the JSON {"queue_id", "priority"}).
function overflowsTo(s: QueueSettings, queueId: string): boolean {
  const d = s.overflowDestination;
  if (d?.kind !== "queue") return false;
  try {
    const ref: unknown = JSON.parse(d.ref);
    return typeof ref === "object" && ref !== null && "queue_id" in ref && ref.queue_id === queueId;
  } catch {
    return false;
  }
}

const mailboxById = new Map(Object.values(mailboxFixtures).map((x) => [x.mailboxId, x]));

// refuseVoicemailDestination checks a voicemail destination's JSON ref
// ({"mailbox_id": "<uuid>"}) and rejects missing or disabled mailboxes
// (pbx-voicemail task 3.0c).
function refuseVoicemailDestination(kind: string, ref: string, field: string): ConnectRefusal | null {
  if (kind !== "voicemail") return null;
  let parsed: unknown;
  try {
    parsed = JSON.parse(ref);
  } catch {
    return new ConnectRefusal("invalid_argument", `invalid input: ${field}: voicemail destination ref must be {"mailbox_id": "<uuid>"}`);
  }
  const mbId =
    typeof parsed === "object" && parsed !== null && "mailbox_id" in parsed && typeof parsed.mailbox_id === "string"
      ? parsed.mailbox_id
      : "";
  if (mbId === "") {
    return new ConnectRefusal("invalid_argument", `invalid input: ${field}: mailbox_id is required`);
  }
  const mb = mailboxById.get(mbId);
  if (!mb) {
    return new ConnectRefusal("failed_precondition", `${field}: Mailbox not found`);
  }
  if (!mb.enabled) {
    return new ConnectRefusal("failed_precondition", `${field}: Mailbox is disabled`);
  }
  return null;
}

// refuseSettings answers the CreateQueue/UpdateQueue refusals the contract
// documents, or null for settings the mock accepts.
function refuseSettings(s: QueueSettings | undefined, selfId: string): ConnectRefusal | null {
  if (!s) return new ConnectRefusal("invalid_argument", "invalid input: settings");
  if (s.strategy === QueueStrategy.UNSPECIFIED) return new ConnectRefusal("invalid_argument", "invalid input: strategy");
  if (!s.overflowDestination || s.overflowDestination.kind === "") {
    return new ConnectRefusal("invalid_argument", "Choose where calls go after the maximum wait");
  }
  for (const [field, dest] of [
    ["overflow_destination", s.overflowDestination],
    ["no_agents_destination", s.noAgentsDestination],
    ["full_destination", s.fullDestination],
  ] as const) {
    if (!dest || dest.kind === "") continue;
    const vmRefusal = refuseVoicemailDestination(dest.kind, dest.ref, field);
    if (vmRefusal) return vmRefusal;
  }
  if (s.announceEverySeconds !== 0 && (s.announceEverySeconds < 30 || s.announceEverySeconds > 600)) {
    return new ConnectRefusal("invalid_argument", `Announcements every ${String(s.announceEverySeconds)} s are too frequent (30-600)`);
  }
  if (overflowsTo(s, selfId)) return new ConnectRefusal("failed_precondition", "A queue can't overflow to itself");
  const clash = [...byId.values()].find((q) => q.settings?.name === s.name && q.queueId !== selfId);
  if (clash) return new ConnectRefusal("already_exists", `A queue called ${s.name} exists`);
  return null;
}

function findMember(queueId: string, principalId: string): QueueMember | undefined {
  return queueId === queueIds.support ? queueFixtures.supportMembers.find((x) => x.principalId === principalId) : undefined;
}

// queueHandlers are the defaults: a tenant with the Support, Sales and
// Billing queues, Support with two members. Tests needing another answer
// override one with server.use(pbxHandler(...)).
export const queueHandlers = [
  pbxHandler(m.listQueues, () => ({ queues: [queueFixtures.billing, queueFixtures.sales, queueFixtures.support] })),
  pbxHandler(m.getQueue, (req) => {
    const q = byId.get(req.queueId);
    if (!q) return noSuchQueue;
    return { queue: q, members: q.queueId === queueIds.support ? [...queueFixtures.supportMembers] : [] };
  }),
  pbxHandler(m.createQueue, (req) => {
    const refusal = refuseSettings(req.settings, queueIds.created);
    return refusal ?? { queue: { queueId: queueIds.created, settings: req.settings, memberCount: 0, etag: "1" } };
  }),
  pbxHandler(m.updateQueue, (req) => {
    const q = byId.get(req.queueId);
    if (!q) return noSuchQueue;
    if (req.etag === "") return new ConnectRefusal("invalid_argument", "invalid input: etag");
    if (req.etag !== q.etag) return new ConnectRefusal("aborted", "Someone else changed this queue; reload");
    const refusal = refuseSettings(req.settings, q.queueId);
    return refusal ?? { queue: { queueId: q.queueId, settings: req.settings, memberCount: q.memberCount, etag: String(Number(q.etag) + 1) } };
  }),
  pbxHandler(m.deleteQueue, (req) => {
    if (req.queueId === queueIds.sales) {
      return new ConnectRefusal("failed_precondition", "queue is entered by an active IVR flow", [errorDetail(QueueInUseSchema, { flowNames: ["Main menu"] })]);
    }
    if (req.queueId === queueIds.billing) {
      return new ConnectRefusal("failed_precondition", "3 callers are waiting", [errorDetail(QueueInUseSchema, { waitingCallers: 3 })]);
    }
    if (req.queueId === queueIds.overflowTarget) {
      return new ConnectRefusal("failed_precondition", "Other queues send callers here", [errorDetail(QueueInUseSchema, { queueNames: ["Sales overflow"] })]);
    }
    return byId.has(req.queueId) ? {} : noSuchQueue;
  }),
  pbxHandler(m.addQueueMember, (req) => {
    if (!byId.has(req.queueId)) return noSuchQueue;
    const name = names[req.principalId];
    if (!name) return new ConnectRefusal("not_found", "No such user");
    if (req.principalId === principalIds.chi) return new ConnectRefusal("failed_precondition", `${name} has no extension`);
    if (findMember(req.queueId, req.principalId)) return new ConnectRefusal("already_exists", `${name} is already in this queue`);
    if (req.penalty < 0 || req.penalty > 9) return new ConnectRefusal("invalid_argument", "Penalty must be 0-9");
    if (req.position < 1 || req.position > 500) return new ConnectRefusal("invalid_argument", "Position must be 1-500");
    return { member: { principalId: req.principalId, displayName: name, position: req.position, penalty: req.penalty, enabled: req.enabled } };
  }),
  pbxHandler(m.updateQueueMember, (req) => {
    const cur = findMember(req.queueId, req.principalId);
    if (!cur) return noSuchMember;
    return { member: { principalId: cur.principalId, displayName: cur.displayName, position: req.position, penalty: req.penalty, enabled: req.enabled } };
  }),
  pbxHandler(m.removeQueueMember, (req) => (findMember(req.queueId, req.principalId) ? {} : noSuchMember)),
  pbxHandler(m.getQueueLive, (req) => {
    if (req.queueIds.length > 200) return new ConnectRefusal("invalid_argument", "invalid input: queue_ids");
    const ids = req.queueIds.length === 0 ? [...liveById.keys()] : [...new Set(req.queueIds)];
    const found = ids.map((id) => liveById.get(id));
    if (found.some((x) => x === undefined)) return noSuchQueue;
    const snapshots = found.filter((x): x is QueueSnapshot => x !== undefined).toSorted((a, b) => a.name.localeCompare(b.name));
    return { snapshots };
  }),
];
