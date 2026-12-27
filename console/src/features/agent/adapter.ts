import { timestampDate } from "@bufbuild/protobuf/wkt";
import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { useApiClients } from "../../api/ApiProvider";
import { callApi, errorDetail, toApiError, type ApiError } from "../../api/errors";
import {
  AgentLoginState,
  AgentState,
  type Agent,
  type AgentQueue,
  type ReasonCode as WireReasonCode,
} from "../../api/gen/atsapbx/v1/pbx_pb";
import { useSession } from "../auth/adapter";

export { AgentLoginState, AgentState };

// AGENT_POLL_MS is how often the open Agent page re-reads the agent, so a
// state the system changed (an autopause, a wrap-up that ended, a phone
// that went offline) shows without a reload.
export const AGENT_POLL_MS = 3000;

// MyAgent is the caller's agent as the Agent page needs it (pbx-queues
// 1.2c contract). It names the login extension by number and carries no
// engine identifier.
export interface MyAgent {
  state: AgentState;
  reasonCode: string;
  reasonLabel: string;
  pendingState: AgentState;
  pendingReasonCode: string;
  extensionNumber: string;
  // wrapUpUntil is when an inbound wrap-up ends by itself; null otherwise.
  wrapUpUntil: Date | null;
  // version is the optimistic version, kept as text so the cached agent stays serialisable.
  version: string;
  // queues are the agent's member queues, by name, with the callers
  // waiting in each (GetMyAgentResponse.queues). The change RPCs return
  // no queues, so a change keeps the last read list until the next poll.
  queues: MyQueue[];
}

// MyQueue is one queue the agent is a member of.
export interface MyQueue {
  id: string;
  name: string;
  waiting: number;
  // enabled is false when the membership is disabled: no calls are offered.
  enabled: boolean;
}

function toMyQueue(q: AgentQueue): MyQueue {
  return { id: q.queueId, name: q.name, waiting: q.waiting, enabled: q.enabled };
}

function toMyAgent(a: Agent | undefined, queues: MyQueue[]): MyAgent {
  return {
    queues,
    state: a?.state ?? AgentState.LOGGED_OUT,
    reasonCode: a?.reasonCode ?? "",
    reasonLabel: a?.reasonLabel ?? "",
    pendingState: a?.pendingState ?? AgentState.UNSPECIFIED,
    pendingReasonCode: a?.pendingReasonCode ?? "",
    extensionNumber: a?.extensionNumber ?? "",
    wrapUpUntil: a?.wrapupUntil ? timestampDate(a.wrapupUntil) : null,
    version: String(a?.version ?? 0n),
  };
}

export interface ReasonCode {
  code: string;
  label: string;
  phoneDigits: string;
  productive: boolean;
  alertAfterMinutes: number;
  isDefault: boolean;
  enabled: boolean;
}

function toReasonCode(r: WireReasonCode): ReasonCode {
  return {
    code: r.code,
    label: r.label,
    phoneDigits: r.phoneDigits,
    productive: r.productive,
    alertAfterMinutes: r.alertAfterMinutes,
    isDefault: r.isDefault,
    enabled: r.enabled,
  };
}

export interface AgentSettings {
  loginState: AgentLoginState;
  offlineGraceSeconds: number;
}

// OwnExtension is an extension the caller owns, offered at login.
export interface OwnExtension {
  id: string;
  number: string;
  name: string;
}

// The server's fixed refusal texts (LLD-03 §3.1.1, the proto's "fixed
// console texts"). A refusal is recognised by comparing against these and
// then shown from this table, never by rendering what the server sent: any
// other message falls back to the console's copy for its kind.
const fixedRefusals = new Set([
  "You are not in any queue",
  "Choose which of your extensions to use",
  "You are logged out",
  "You are on a call",
  "You are not in wrap-up",
  "You are not an agent",
  "Choose a reason from the list",
  "A supervisor can't make an agent ready",
  "System reasons can't be changed",
  "A tenant can have 30 reason codes",
  "Use capital letters, digits and _",
]);
const parameterisedRefusals: { match: RegExp; text: (m: RegExpExecArray) => string }[] = [
  { match: /^Extension (\d{1,16}) has no phone connected$/, text: (m) => `Extension ${m[1]} has no phone connected` },
  { match: /^Extension (\d{1,16}) is in use by (.{1,80})$/, text: (m) => `Extension ${m[1]} is in use by ${m[2]}` },
  { match: /^Digits (\d{1,2}) are used by ([A-Z][A-Z0-9_]{1,23})$/, text: (m) => `Digits ${m[1]} are used by ${m[2]}` },
];

// AgentRefusal is a refused agent or reason-code call: its message is
// console copy (a known fixed text, or the generic text for the error's
// kind), safe to show where the user acted.
export class AgentRefusal extends Error {
  // stale: the agent moved on (ABORTED); the page re-reads it.
  readonly stale: boolean;

  constructor(message: string, stale: boolean) {
    super(message);
    this.name = "AgentRefusal";
    this.stale = stale;
  }
}

function refusal(err: unknown): AgentRefusal {
  const { rawMessage, aborted } = errorDetail(err);
  const api: ApiError = toApiError(err);
  // An Aborted answer means the agent moved on, whatever its text: show the
  // standard reload-and-retry copy and let the page re-read.
  if (aborted) return new AgentRefusal(api.message, true);
  if (fixedRefusals.has(rawMessage)) return new AgentRefusal(rawMessage, false);
  for (const p of parameterisedRefusals) {
    const m = p.match.exec(rawMessage);
    if (m) return new AgentRefusal(p.text(m), false);
  }
  return new AgentRefusal(api.message, false);
}

// describeFailure is the console copy for whatever a change threw: an
// AgentRefusal's own message, else the generic text for the error's kind.
export function describeFailure(err: unknown): string {
  return err instanceof AgentRefusal ? err.message : toApiError(err).message;
}

async function refuse<T>(call: () => Promise<T>): Promise<T> {
  try {
    return await call();
  } catch (err) {
    throw refusal(err);
  }
}

function useTenantId(): string {
  return useSession().access?.tenantId ?? "";
}

function useMyAgentKey(): readonly ["my-agent", string] {
  return ["my-agent", useTenantId()];
}

// useMyAgent reads the caller's own agent; null when the caller has no
// agent profile (NOT_FOUND "You are not an agent"). It polls while a page
// shows it (poll true).
export function useMyAgent(poll = false) {
  const { pbx } = useApiClients();
  const tenantId = useTenantId();
  const key = useMyAgentKey();
  return useQuery<MyAgent | null, ApiError>({
    queryKey: key,
    queryFn: async () => {
      try {
        const res = await pbx.getMyAgent({ tenantId });
        return toMyAgent(res.agent, res.queues.map(toMyQueue));
      } catch (err) {
        if (errorDetail(err).kind === "not-found") return null;
        throw toApiError(err);
      }
    },
    enabled: tenantId !== "",
    refetchInterval: poll ? AGENT_POLL_MS : false,
  });
}

// useIsAgent says whether to offer the Agent page: only a member with an
// agent profile (GetMyAgent succeeds) is offered it.
export function useIsAgent(): boolean {
  return useMyAgent().data != null;
}

export function useAgentChanges() {
  const { pbx } = useApiClients();
  const tenantId = useTenantId();
  const queryClient = useQueryClient();
  const key = useMyAgentKey();
  const keep = (a: Agent | undefined) =>
    queryClient.setQueryData<MyAgent | null>(key, (before) => toMyAgent(a, before?.queues ?? []));
  const reread = () => queryClient.invalidateQueries({ queryKey: key });
  const login = useMutation<void, AgentRefusal, string>({
    mutationFn: (extensionId) => refuse(async () => { keep((await pbx.loginAgent({ tenantId, extensionId })).agent); }),
  });
  const logout = useMutation<void, AgentRefusal>({
    mutationFn: () => refuse(async () => { keep((await pbx.logoutAgent({ tenantId })).agent); }),
  });
  const setState = useMutation<void, AgentRefusal, { ready: true; version: string } | { ready: false; reasonCode: string; version: string }>({
    mutationFn: (req) =>
      refuse(async () => {
        const { agent } = await pbx.setAgentState({
          tenantId,
          state: req.ready ? AgentState.READY : AgentState.NOT_READY,
          reasonCode: req.ready ? "" : req.reasonCode,
          expectedVersion: BigInt(req.version),
        });
        keep(agent);
      }),
    onError: (err) => (err.stale ? reread() : undefined),
  });
  const finishWrapUp = useMutation<void, AgentRefusal>({
    mutationFn: () => refuse(async () => { keep((await pbx.finishWrapUp({ tenantId })).agent); }),
  });
  return { login: login.mutateAsync, logout: logout.mutateAsync, setState: setState.mutateAsync, finishWrapUp: finishWrapUp.mutateAsync };
}

// useOwnExtensions lists the extensions the caller owns, for choosing one
// at login when there are several.
export function useOwnExtensions(enabled: boolean) {
  const { pbx } = useApiClients();
  const session = useSession();
  const tenantId = session.access?.tenantId ?? "";
  const principalId = session.access?.principalId ?? "";
  return useQuery<OwnExtension[], ApiError>({
    queryKey: ["own-extensions", tenantId, principalId],
    queryFn: () =>
      callApi(async () => {
        const { extensions } = await pbx.listExtensions({ tenantId, limit: 200 });
        return extensions
          .filter((e) => e.assignedPrincipalId === principalId)
          .map((e) => ({ id: e.extensionId, number: e.number, name: e.displayName }));
      }),
    enabled: enabled && tenantId !== "",
  });
}

// useReasonCodes lists the tenant's reason codes (disabled ones marked),
// never the system reasons: those are never selectable.
export function useReasonCodes() {
  const { pbx } = useApiClients();
  const tenantId = useTenantId();
  return useQuery<ReasonCode[], ApiError>({
    queryKey: ["reason-codes", tenantId],
    queryFn: () => callApi(async () => (await pbx.listReasonCodes({ tenantId })).reasonCodes.filter((r) => !r.system).map(toReasonCode)),
    enabled: tenantId !== "",
  });
}

export function useReasonCodeChanges() {
  const { pbx } = useApiClients();
  const tenantId = useTenantId();
  const queryClient = useQueryClient();
  const refetch = () => queryClient.invalidateQueries({ queryKey: ["reason-codes", tenantId] });
  const save = useMutation<void, AgentRefusal, Omit<ReasonCode, "enabled">>({
    mutationFn: (input) => refuse(async () => void (await pbx.upsertReasonCode({ tenantId, ...input }))),
    onSuccess: refetch,
  });
  const disable = useMutation<void, AgentRefusal, string>({
    mutationFn: (code) => refuse(async () => void (await pbx.disableReasonCode({ tenantId, code }))),
    onSuccess: refetch,
  });
  return { save: save.mutateAsync, disable: disable.mutateAsync };
}

export function useAgentSettings() {
  const { pbx } = useApiClients();
  const tenantId = useTenantId();
  return useQuery<AgentSettings, ApiError>({
    queryKey: ["agent-settings", tenantId],
    queryFn: () =>
      callApi(async () => {
        const s = (await pbx.getAgentSettings({ tenantId })).settings;
        return { loginState: s?.loginState ?? AgentLoginState.READY, offlineGraceSeconds: s?.offlineGraceSeconds ?? 60 };
      }),
    enabled: tenantId !== "",
  });
}

export function useSaveAgentSettings() {
  const { pbx } = useApiClients();
  const tenantId = useTenantId();
  const queryClient = useQueryClient();
  const save = useMutation<AgentSettings, AgentRefusal, AgentSettings>({
    mutationFn: (input) =>
      refuse(async () => {
        const s = (await pbx.updateAgentSettings({ tenantId, loginState: input.loginState, offlineGraceSeconds: input.offlineGraceSeconds })).settings;
        return { loginState: s?.loginState ?? input.loginState, offlineGraceSeconds: s?.offlineGraceSeconds ?? input.offlineGraceSeconds };
      }),
    onSuccess: (s) => queryClient.setQueryData(["agent-settings", tenantId], s),
  });
  return save.mutateAsync;
}
