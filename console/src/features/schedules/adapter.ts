import { create as createMessage } from "@bufbuild/protobuf";
import { timestampDate } from "@bufbuild/protobuf/wkt";
import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { useApiClients } from "../../api/ApiProvider";
import { callApi, errorDetail, findErrorDetails, toApiError, type ApiError } from "../../api/errors";
import {
  CreateScheduleRequestSchema,
  DeleteScheduleRequestSchema,
  ScheduleInUseSchema,
  ScheduleOverride,
  ScheduleRangeSchema,
  SetScheduleOverrideRequestSchema,
} from "../../api/gen/atsapbx/v1/pbx_pb";
import { useSession } from "../auth/adapter";

export { ScheduleOverride };

// A weekly open window in the schedule's own zone: weekday 0 is Sunday,
// minutes count from local midnight (pbx-ivr-flow-graph design D3).
export interface ScheduleRange {
  weekday: number;
  startMinute: number;
  endMinute: number;
}

export interface Schedule {
  id: string;
  name: string;
  timeZone: string;
  ranges: ScheduleRange[];
  override: ScheduleOverride;
  // overrideUntil is when an "until next" override clears; null otherwise.
  overrideUntil: Date | null;
}

export interface ScheduleInput {
  name: string;
  timeZone: string;
  ranges: ScheduleRange[];
}

function useTenantId(): string {
  return useSession().access?.tenantId ?? "";
}

// useTenantTimeZone reads the tenant's IANA zone, the default for a new
// schedule.
export function useTenantTimeZone() {
  const { identity } = useApiClients();
  const tenantId = useTenantId();
  return useQuery<string, ApiError>({
    queryKey: ["tenant-time-zone", tenantId],
    queryFn: () => callApi(async () => (await identity.getTenantTimeZone({ tenantId })).timeZone),
    enabled: tenantId !== "",
  });
}

// useSetTenantTimeZone saves the zone and keeps the one the server answered.
export function useSetTenantTimeZone() {
  const { identity } = useApiClients();
  const tenantId = useTenantId();
  const queryClient = useQueryClient();
  const save = useMutation<string, ApiError, string>({
    mutationFn: (timeZone) => callApi(async () => (await identity.setTenantTimeZone({ tenantId, timeZone })).timeZone),
    onSuccess: (timeZone) => queryClient.setQueryData(["tenant-time-zone", tenantId], timeZone),
  });
  return save.mutateAsync;
}

export function useSchedules() {
  const { pbx } = useApiClients();
  const tenantId = useTenantId();
  return useQuery<Schedule[], ApiError>({
    queryKey: ["schedules", tenantId],
    queryFn: () =>
      callApi(async () => {
        const { schedules } = await pbx.listSchedules({ tenantId });
        return schedules.map((s) => ({
          id: s.scheduleId,
          name: s.name,
          timeZone: s.timeZone,
          ranges: s.ranges.map((r) => ({ weekday: r.weekday, startMinute: r.startMinute, endMinute: r.endMinute })),
          override: s.override,
          overrideUntil: s.overrideUntil ? timestampDate(s.overrideUntil) : null,
        }));
      }),
    enabled: tenantId !== "",
  });
}

// ScheduleInUse is a delete refused because active call flows still branch
// on the schedule (pbx-ivr-flow-graph design D7). flows holds the names
// from the server's ScheduleInUse error detail, or is empty when it sent
// none. The server's message is never shown.
export class ScheduleInUse extends Error {
  readonly flows: readonly string[];

  constructor(flows: readonly string[]) {
    super("schedule is used by call flows");
    this.name = "ScheduleInUse";
    this.flows = flows;
  }
}

function scheduleInUse(err: unknown): ScheduleInUse | null {
  if (errorDetail(err).kind !== "conflict") return null;
  const [detail] = findErrorDetails(err, ScheduleInUseSchema);
  return new ScheduleInUse(detail ? detail.flowNames.filter((n) => n !== "") : []);
}

export function useScheduleChanges() {
  const { pbx } = useApiClients();
  const tenantId = useTenantId();
  const queryClient = useQueryClient();
  const refetch = () => queryClient.invalidateQueries({ queryKey: ["schedules", tenantId] });
  const create = useMutation<void, ApiError, ScheduleInput>({
    mutationFn: (input) =>
      callApi(async () => {
        await pbx.createSchedule(createMessage(CreateScheduleRequestSchema, {
          tenantId,
          name: input.name,
          timeZone: input.timeZone,
          ranges: input.ranges.map((r) => createMessage(ScheduleRangeSchema, r)),
        }));
      }),
    onSuccess: refetch,
  });
  const setOverride = useMutation<void, ApiError, { id: string; override: ScheduleOverride }>({
    mutationFn: ({ id, override }) =>
      callApi(async () => {
        await pbx.setScheduleOverride(createMessage(SetScheduleOverrideRequestSchema, { tenantId, scheduleId: id, override }));
      }),
    onSuccess: refetch,
  });
  const remove = useMutation<void, ApiError | ScheduleInUse, string>({
    mutationFn: async (id) => {
      try {
        await pbx.deleteSchedule(createMessage(DeleteScheduleRequestSchema, { tenantId, scheduleId: id }));
      } catch (err) {
        throw scheduleInUse(err) ?? toApiError(err);
      }
    },
    onSuccess: refetch,
  });
  return { create: create.mutateAsync, setOverride: setOverride.mutateAsync, remove: remove.mutateAsync };
}
