import { create as createMessage } from "@bufbuild/protobuf";
import { timestampDate } from "@bufbuild/protobuf/wkt";
import { keepPreviousData, useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { useApiClients } from "../../api/ApiProvider";
import { callApi, errorDetail, findErrorDetails, toApiError, type ApiError } from "../../api/errors";
import {
  CreateFlowRequestSchema,
  DeleteFlowRequestSchema,
  FlowConfigSchema,
  FlowInUseSchema,
  PublishFlowRequestSchema,
  RollbackFlowRequestSchema,
  type FlowConfig as WireFlowConfig,
} from "../../api/gen/atsapbx/v1/pbx_pb";
import { useSession } from "../auth/adapter";

export interface FlowConfig {
  openExtensionId: string;
  closedExtensionId: string;
  businessStartMinute: number;
  businessEndMinute: number;
  prompt: string;
  menu: Record<string, string>;
  menuTimeoutSeconds: number;
  noInputExtensionId: string;
  invalidExtensionId: string;
}

export interface Flow {
  id: string;
  number: string;
  name: string;
  activeVersion: number;
  config: FlowConfig;
}

export interface FlowVersion {
  version: number;
  config: FlowConfig;
  publishedAt: Date | null;
  publishedBy: string;
}

export interface Holiday { day: string; name: string }

function configOf(c: Partial<FlowConfig> | undefined): FlowConfig {
  return {
    openExtensionId: c?.openExtensionId ?? "",
    closedExtensionId: c?.closedExtensionId ?? "",
    businessStartMinute: c?.businessStartMinute ?? 480,
    businessEndMinute: c?.businessEndMinute ?? 1080,
    prompt: c?.prompt ?? "",
    menu: { ...c?.menu },
    menuTimeoutSeconds: c?.menuTimeoutSeconds ?? 5,
    noInputExtensionId: c?.noInputExtensionId ?? "",
    invalidExtensionId: c?.invalidExtensionId ?? "",
  };
}

function configFromWire(c: WireFlowConfig | undefined): FlowConfig {
  return configOf(c ? {
    openExtensionId: c.openExtensionId,
    closedExtensionId: c.closedExtensionId,
    businessStartMinute: c.businessStartMinute,
    businessEndMinute: c.businessEndMinute,
    prompt: c.prompt,
    menu: c.menu,
    menuTimeoutSeconds: c.menuTimeoutSeconds,
    noInputExtensionId: c.noInputExtensionId,
    invalidExtensionId: c.invalidExtensionId,
  } : undefined);
}

export function useFlows() {
  const { pbx } = useApiClients();
  const tenantId = useSession().access?.tenantId ?? "";
  return useQuery<Flow[], ApiError>({
    queryKey: ["flows", tenantId],
    queryFn: () =>
      callApi(async () => {
        const { flows } = await pbx.listFlows({ tenantId });
        return flows.map((f) => ({
          id: f.flowId, number: f.number, name: f.name, activeVersion: f.activeVersion, config: configFromWire(f.config),
        }));
      }),
    enabled: tenantId !== "",
  });
}

export interface FlowInput { number: string; name: string; config: FlowConfig }

// FlowInUse is a delete refused because other call flows' active versions
// still enter the flow (pbx-ivr-flow-graph design D7). flows holds the
// names from the server's FlowInUse error detail, or is empty when it sent
// none. The server's message is never shown.
export class FlowInUse extends Error {
  readonly flows: readonly string[];

  constructor(flows: readonly string[]) {
    super("flow is entered by other call flows");
    this.name = "FlowInUse";
    this.flows = flows;
  }
}

function flowInUse(err: unknown): FlowInUse | null {
  if (errorDetail(err).kind !== "conflict") return null;
  const [detail] = findErrorDetails(err, FlowInUseSchema);
  return new FlowInUse(detail ? detail.flowNames.filter((n) => n !== "") : []);
}

export function useFlowChanges() {
  const { pbx } = useApiClients();
  const tenantId = useSession().access?.tenantId ?? "";
  const queryClient = useQueryClient();
  const refetch = () => queryClient.invalidateQueries({ queryKey: ["flows", tenantId] });
  const create = useMutation<void, ApiError, FlowInput>({
    mutationFn: (input) =>
      callApi(async () => {
        await pbx.createFlow(createMessage(CreateFlowRequestSchema, {
          tenantId, number: input.number, name: input.name,
          config: createMessage(FlowConfigSchema, configWire(input.config)),
        }));
      }),
    onSuccess: refetch,
  });
  const publish = useMutation<void, ApiError, { id: string; config: FlowConfig }>({
    mutationFn: ({ id, config }) =>
      callApi(async () => {
        await pbx.publishFlow(createMessage(PublishFlowRequestSchema, {
          tenantId, flowId: id, config: createMessage(FlowConfigSchema, configWire(config)),
        }));
      }),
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

function configWire(c: FlowConfig) {
  return {
    openExtensionId: c.openExtensionId,
    closedExtensionId: c.closedExtensionId,
    businessStartMinute: c.businessStartMinute,
    businessEndMinute: c.businessEndMinute,
    prompt: c.prompt,
    menu: c.menu,
    menuTimeoutSeconds: c.menuTimeoutSeconds,
    noInputExtensionId: c.noInputExtensionId,
    invalidExtensionId: c.invalidExtensionId,
  };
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
          config: configFromWire(v.config),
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
