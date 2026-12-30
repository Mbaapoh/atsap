import { create as createMessage, type MessageInitShape } from "@bufbuild/protobuf";
import { timestampDate } from "@bufbuild/protobuf/wkt";
import { keepPreviousData, useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { useApiClients } from "../../api/ApiProvider";
import { callApi, errorDetail, findErrorDetails, toApiError, type ApiError } from "../../api/errors";
import {
  CreateFlowRequestSchema,
  DeleteFlowRequestSchema,
  FlowGraphSchema,
  FlowInUseSchema,
  PublishFlowRequestSchema,
  RollbackFlowRequestSchema,
  type FlowGraph,
} from "../../api/gen/atsapbx/v1/pbx_pb";
import { numberTaken, NumberTaken } from "../../api/numberTaken";
import { useSession } from "../auth/adapter";

export { NumberTaken };

// GraphInit is a flow graph as the editor sends it.
export type GraphInit = MessageInitShape<typeof FlowGraphSchema>;

// RefusalReason is the console's reading of why the server refused a node.
export type RefusalReason =
  | "dead-end"
  | "too-deep"
  | "prompt"
  | "policy"
  | "missing"
  | "disabled"
  | "not-available"
  | "timeout"
  | "retries"
  | "other";

// A flow is read as its graph (pbx-ivr-flow-graph task 3.4); a revision
// written before the graph arrives converted by the server (design D5),
// so the deprecated config is neither read nor sent.
export interface Flow {
  id: string;
  number: string;
  name: string;
  activeVersion: number;
  graph: FlowGraph | undefined;
}

export interface FlowVersion {
  version: number;
  publishedAt: Date | null;
  publishedBy: string;
}

export interface Holiday { day: string; name: string }

// useFlows lists the tenant's call flows; enabled false reads nothing (the
// Queues screen needs them for administrators only).
export function useFlows(enabled = true) {
  const { pbx } = useApiClients();
  const tenantId = useSession().access?.tenantId ?? "";
  return useQuery<Flow[], ApiError>({
    queryKey: ["flows", tenantId],
    queryFn: () =>
      callApi(async () => {
        const { flows } = await pbx.listFlows({ tenantId });
        return flows.map((f) => ({
          id: f.flowId, number: f.number, name: f.name, activeVersion: f.activeVersion, graph: f.graph,
        }));
      }),
    enabled: enabled && tenantId !== "",
  });
}

export interface FlowInput { number: string; name: string; graph: GraphInit }

// FlowRefusal is a create or publish the server refused naming a node of
// the graph (design D6). node is the editor's own node id; reason is the
// console's reading of the cause. The server's message is never shown.
export class FlowRefusal extends Error {
  readonly node: string;
  readonly reason: RefusalReason;

  constructor(node: string, reason: RefusalReason) {
    super("the flow graph was refused");
    this.name = "FlowRefusal";
    this.node = node;
    this.reason = reason;
  }
}

const NODE = /node "([^"]+)"/;

// The documented node-refusal format is `invalid input: node "<id>": <cause>`
// (pbx-ivr-flow-graph 3.4). Queue and mailbox destination causes are matched
// whole (case-insensitively) from this table, never by a word in the message.
const NODE_REFUSAL = /^invalid input: node "[^"]+": (.+)$/;
const causes: Readonly<Record<string, RefusalReason>> = {
  "queue is disabled": "disabled",
  "queue not found": "missing",
  "mailbox is disabled": "disabled",
  "mailbox not found": "missing",
};

function reasonOf(raw: string): RefusalReason {
  const cause = NODE_REFUSAL.exec(raw)?.[1];
  const lowerCause = cause?.toLowerCase();
  const known = lowerCause === undefined ? undefined : causes[lowerCause];
  if (known) return known;
  if (lowerCause?.startsWith("destination kind is not yet available")) return "not-available";
  const m = raw.toLowerCase();
  if (m.includes("not yet available") || m.includes("not available")) return "not-available";
  if (m.includes("dead end")) return "dead-end";
  if (m.includes("too deep")) return "too-deep";
  if (m.includes("prompt")) return "prompt";
  if (m.includes("menu timeout")) return "timeout";
  if (m.includes("menu retries")) return "retries";
  if (m.includes("outbound policy")) return "policy";
  if (m.includes("not found") || m.includes("missing") || m.includes("no active")) return "missing";
  return "other";
}

// flowRefusal reads the node a refused graph names; rawMessage is only
// compared, never rendered.
function flowRefusal(err: unknown): FlowRefusal | null {
  const { kind, rawMessage } = errorDetail(err);
  const node = kind === "invalid" ? NODE.exec(rawMessage)?.[1] : undefined;
  return node ? new FlowRefusal(node, reasonOf(rawMessage)) : null;
}

async function sendGraph(call: () => Promise<unknown>): Promise<void> {
  try {
    await call();
  } catch (err) {
    throw flowRefusal(err) ?? numberTaken(err) ?? toApiError(err);
  }
}

// FlowInUse is a delete refused because other call flows' active versions
// still enter the flow (pbx-ivr-flow-graph design D7) or queues send
// callers to it (pbx-queues design D3). flows and queues hold the names
// from the server's FlowInUse error detail, or are empty when it sent
// none. The server's message is never shown.
export class FlowInUse extends Error {
  readonly flows: readonly string[];
  readonly queues: readonly string[];

  constructor(flows: readonly string[], queues: readonly string[] = []) {
    super("flow is in use");
    this.name = "FlowInUse";
    this.flows = flows;
    this.queues = queues;
  }
}

function flowInUse(err: unknown): FlowInUse | null {
  if (errorDetail(err).kind !== "conflict") return null;
  const [detail] = findErrorDetails(err, FlowInUseSchema);
  if (!detail) return new FlowInUse([]);
  return new FlowInUse(detail.flowNames.filter((n) => n !== ""), detail.queueNames.filter((n) => n !== ""));
}

export function useFlowChanges() {
  const { pbx } = useApiClients();
  const tenantId = useSession().access?.tenantId ?? "";
  const queryClient = useQueryClient();
  const refetch = () => queryClient.invalidateQueries({ queryKey: ["flows", tenantId] });
  const create = useMutation<void, ApiError | FlowRefusal | NumberTaken, FlowInput>({
    mutationFn: (input) =>
      sendGraph(() => pbx.createFlow(createMessage(CreateFlowRequestSchema, {
        tenantId, number: input.number, name: input.name, graph: createMessage(FlowGraphSchema, input.graph),
      }))),
    onSuccess: refetch,
  });
  const publish = useMutation<void, ApiError | FlowRefusal, { id: string; graph: GraphInit }>({
    mutationFn: ({ id, graph }) =>
      sendGraph(() => pbx.publishFlow(createMessage(PublishFlowRequestSchema, {
        tenantId, flowId: id, graph: createMessage(FlowGraphSchema, graph),
      }))),
    onSuccess: refetch,
  });
  const rollback = useMutation<void, ApiError, { id: string; version: number }>({
    mutationFn: ({ id, version }) => callApi(async () => {
      await pbx.rollbackFlow(createMessage(RollbackFlowRequestSchema, { tenantId, flowId: id, version }));
    }),
    onSuccess: refetch,
  });
  const remove = useMutation<void, ApiError | FlowInUse, string>({
    mutationFn: async (id) => {
      try {
        await pbx.deleteFlow(createMessage(DeleteFlowRequestSchema, { tenantId, flowId: id }));
      } catch (err) {
        throw flowInUse(err) ?? toApiError(err);
      }
    },
    onSuccess: refetch,
  });
  return { create: create.mutateAsync, publish: publish.mutateAsync, rollback: rollback.mutateAsync, remove: remove.mutateAsync };
}

export function useFlowVersions(id: string | null) {
  const { pbx } = useApiClients();
  const tenantId = useSession().access?.tenantId ?? "";
  return useQuery<FlowVersion[], ApiError>({
    queryKey: ["flow-versions", tenantId, id],
    queryFn: () =>
      callApi(async () => {
        const { versions } = await pbx.listFlowVersions({ tenantId, flowId: id ?? "" });
        return versions.map((v) => ({
          version: v.version,
          publishedAt: v.publishedAt ? timestampDate(v.publishedAt) : null,
          publishedBy: v.publishedBy,
        }));
      }),
    enabled: tenantId !== "" && id !== null,
    placeholderData: keepPreviousData,
  });
}

export function useHolidays() {
  const { pbx } = useApiClients();
  const tenantId = useSession().access?.tenantId ?? "";
  return useQuery<Holiday[], ApiError>({
    queryKey: ["holidays", tenantId],
    queryFn: () => callApi(async () => (await pbx.listHolidays({ tenantId })).holidays.map((h) => ({ day: h.day, name: h.name }))),
    enabled: tenantId !== "",
  });
}

export function useHolidayChanges() {
  const { pbx } = useApiClients();
  const tenantId = useSession().access?.tenantId ?? "";
  const queryClient = useQueryClient();
  const refetch = () => queryClient.invalidateQueries({ queryKey: ["holidays", tenantId] });
  const add = useMutation<void, ApiError, Holiday>({
    mutationFn: (h) => callApi(async () => { await pbx.addHoliday({ tenantId, day: h.day, name: h.name }); }),
    onSuccess: refetch,
  });
  const remove = useMutation<void, ApiError, string>({
    mutationFn: (day) => callApi(async () => { await pbx.deleteHoliday({ tenantId, day }); }),
    onSuccess: refetch,
  });
  return { add: add.mutateAsync, remove: remove.mutateAsync };
}
