// Test-only MSW handlers for the agent contract (pbx-queues task 1.2c),
// typed by the generated PbxService descriptors: a request is decoded with
// its generated schema and a response is built with create() and encoded
// with toJson(), so a contract change breaks these mocks at compile time.
// The console builds the Agent page against them until task 1.5 lands the
// backend; its rig spec then runs against the real API (design.md
// "Integrate per task"). They live under src/api because tests outside it
// may not import @bufbuild (adapter boundary rule).
import {
  create,
  fromJson,
  toJson,
  type DescMessage,
  type DescMethodUnary,
  type JsonObject,
  type MessageInitShape,
  type MessageShape,
} from "@bufbuild/protobuf";
import { timestampFromDate } from "@bufbuild/protobuf/wkt";
import { http, HttpResponse } from "msw";
import {
  AgentLoginState,
  AgentSchema,
  AgentState,
  PbxService,
  ReasonCodeSchema,
  type Agent,
  type ReasonCode,
} from "../gen/atsapbx/v1/pbx_pb";

const base = "http://localhost:3000";
const m = PbxService.method;

type PbxMethodName = keyof typeof PbxService.method;

// pbxUrl is a PbxService procedure's URL as the test transport posts it,
// derived from the generated descriptor.
export function pbxUrl(name: PbxMethodName): string {
  return `${base}/${PbxService.typeName}/${PbxService.method[name].name}`;
}

// ConnectRefusal is a Connect error a mock answers instead of a response,
// optionally with Connect error details (built with errorDetail from
// ../testing).
export class ConnectRefusal {
  constructor(
    readonly code:
      | "invalid_argument"
      | "not_found"
      | "failed_precondition"
      | "permission_denied"
      | "already_exists"
      | "aborted"
      | "resource_exhausted",
    readonly message: string,
    readonly details: readonly { type: string; value: string }[] = [],
  ) {}
}

const httpStatus: Record<ConnectRefusal["code"], number> = {
  invalid_argument: 400,
  not_found: 404,
  failed_precondition: 400,
  permission_denied: 403,
  already_exists: 409,
  aborted: 409,
  resource_exhausted: 429,
};

// pbxHandler answers one PbxService method (its generated descriptor,
// e.g. PbxService.method.loginAgent) with a typed response built from the
// decoded, typed request.
export function pbxHandler<I extends DescMessage, O extends DescMessage>(
  method: DescMethodUnary<I, O>,
  answer: (req: MessageShape<I>) => MessageInitShape<O> | ConnectRefusal,
) {
  // A Connect JSON request body is always an object.
  return http.post<never, JsonObject>(`${base}/${PbxService.typeName}/${method.name}`, async ({ request }) => {
    const out = answer(fromJson(method.input, await request.json()));
    if (out instanceof ConnectRefusal) {
      const body = out.details.length > 0 ? { code: out.code, message: out.message, details: out.details } : { code: out.code, message: out.message };
      return HttpResponse.json(body, { status: httpStatus[out.code] });
    }
    return HttpResponse.json(toJson(method.output, create(method.output, out)));
  });
}

const reason = (init: MessageInitShape<typeof ReasonCodeSchema>): ReasonCode => create(ReasonCodeSchema, { enabled: true, ...init });

// The five codes a tenant is seeded with (pbx-queues design D1).
export const seededReasonCodes: readonly ReasonCode[] = [
  reason({ code: "ADMIN", label: "Admin", phoneDigits: "5" }),
  reason({ code: "BREAK", label: "Break", phoneDigits: "1", isDefault: true }),
  reason({ code: "LUNCH", label: "Lunch", phoneDigits: "2" }),
  reason({ code: "MEETING", label: "Meeting", phoneDigits: "3" }),
  reason({ code: "TRAINING", label: "Training", phoneDigits: "4" }),
];

// The fixed system reasons, listed only with include_system.
export const systemReasonCodes: readonly ReasonCode[] = [
  reason({ code: "login", label: "Just logged in", system: true }),
  reason({ code: "missed", label: "Missed calls", system: true }),
  reason({ code: "offline", label: "Phone offline", system: true }),
];

const stateSince = timestampFromDate(new Date("2026-12-26T09:00:00Z"));

const agent = (init: MessageInitShape<typeof AgentSchema>): Agent =>
  create(AgentSchema, { principalId: "00000000-0000-4000-8000-0000000000a1", displayName: "Ana Ndip", stateSince, version: 1n, ...init });

export const agentFixtures = {
  loggedOut: agent({ state: AgentState.LOGGED_OUT }),
  ready: agent({ state: AgentState.READY, extensionNumber: "1001", version: 2n }),
  notReady: (code: string, label: string) =>
    agent({ state: AgentState.NOT_READY, reasonCode: code, reasonLabel: label, extensionNumber: "1001", version: 3n }),
  busyPendingNotReady: agent({
    state: AgentState.BUSY,
    extensionNumber: "1001",
    pendingState: AgentState.NOT_READY,
    pendingReasonCode: "LUNCH",
    callsSinceLogin: 1,
    version: 4n,
  }),
  wrapUp: agent({
    state: AgentState.WRAP_UP,
    extensionNumber: "1001",
    wrapupUntil: timestampFromDate(new Date("2026-12-26T09:05:15Z")),
    callsSinceLogin: 1,
    version: 5n,
  }),
};

const chooseReason = new ConnectRefusal("invalid_argument", "Choose a reason from the list");

// agentHandlers are the defaults: a logged-out agent that logs in READY at
// 1001, changes state as asked (NOT_READY needs an enabled tenant code),
// and the seeded reason codes and default settings. Tests needing another
// answer override one with server.use(pbxHandler(...)).
export const agentHandlers = [
  pbxHandler(m.getMyAgent, () => ({ agent: agentFixtures.loggedOut })),
  pbxHandler(m.loginAgent, () => ({ agent: agentFixtures.ready })),
  pbxHandler(m.logoutAgent, () => ({ agent: agentFixtures.loggedOut })),
  pbxHandler(m.finishWrapUp, () => ({ agent: agentFixtures.ready })),
  pbxHandler(m.setAgentState, (req) => {
    if (req.state === AgentState.READY) return { agent: agentFixtures.ready };
    if (req.state !== AgentState.NOT_READY) return new ConnectRefusal("invalid_argument", "invalid input: state");
    const code = seededReasonCodes.find((c) => c.code === req.reasonCode && c.enabled);
    return code ? { agent: agentFixtures.notReady(code.code, code.label) } : chooseReason;
  }),
  pbxHandler(m.listReasonCodes, (req) => ({
    reasonCodes: req.includeSystem ? [...seededReasonCodes, ...systemReasonCodes] : [...seededReasonCodes],
  })),
  pbxHandler(m.upsertReasonCode, (req) => ({
    reasonCode: {
      code: req.code,
      label: req.label,
      phoneDigits: req.phoneDigits,
      productive: req.productive,
      alertAfterMinutes: req.alertAfterMinutes,
      isDefault: req.isDefault,
      enabled: true,
    },
  })),
  pbxHandler(m.disableReasonCode, (req) => {
    const code = seededReasonCodes.find((c) => c.code === req.code);
    return code ? { reasonCode: { ...code, enabled: false } } : new ConnectRefusal("not_found", "not found");
  }),
  pbxHandler(m.getAgentSettings, () => ({ settings: { loginState: AgentLoginState.READY, offlineGraceSeconds: 60 } })),
  pbxHandler(m.updateAgentSettings, (req) =>
    req.loginState === AgentLoginState.UNSPECIFIED
      ? new ConnectRefusal("invalid_argument", "invalid input: login_state")
      : { settings: { loginState: req.loginState, offlineGraceSeconds: req.offlineGraceSeconds } },
  ),
];
