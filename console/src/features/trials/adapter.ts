import { timestampDate, type Timestamp } from "@bufbuild/protobuf/wkt";
import { keepPreviousData, useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { useApiClients } from "../../api/ApiProvider";
import { callApi, errorDetail, type ApiError } from "../../api/errors";
import { TrialState } from "../../api/gen/atsapbx/v1/auth_pb";
import type { Trial } from "../../api/gen/atsapbx/v1/identity_pb";
import { PAGE_SIZE } from "../../components/Pager";
import { refusalText, TRIAL_FAILED, TRIAL_FORBIDDEN, TRIAL_STALE } from "./copy";

// The Trials adapter (self-signup-google design D10): platform
// administrators list trials across companies and approve, extend, end or
// convert one by its etag. Every change refetches the list: nothing is
// applied optimistically.

export type TrialStateView = "active" | "expired" | "purge-due" | "converted";

export interface TrialRow {
  tenantId: string;
  company: string;
  adminEmail: string;
  state: TrialStateView;
  endsAt: Date | null;
  expiredAt: Date | null;
  // maxExtensions is 0 once converted (no trial limit).
  maxExtensions: number;
  extensionsUsed: number;
  outboundApproved: boolean;
  etag: string;
}

const states: Record<TrialStateView, TrialState> = {
  active: TrialState.ACTIVE,
  expired: TrialState.EXPIRED,
  "purge-due": TrialState.PURGE_DUE,
  converted: TrialState.CONVERTED,
};

const views = new Map<TrialState, TrialStateView>([
  [TrialState.ACTIVE, "active"],
  [TrialState.EXPIRED, "expired"],
  [TrialState.PURGE_DUE, "purge-due"],
  [TrialState.CONVERTED, "converted"],
]);

// trialStateOrder is the filter's order, the lifecycle's own.
export const trialStateOrder: TrialStateView[] = ["active", "expired", "purge-due", "converted"];

const dateOrNull = (t: Timestamp | undefined) => (t ? timestampDate(t) : null);

export function toRow(t: Trial): TrialRow {
  return {
    tenantId: t.tenantId,
    company: t.tenantName,
    adminEmail: t.adminEmail,
    state: views.get(t.state) ?? "active",
    endsAt: dateOrNull(t.endsAt),
    expiredAt: dateOrNull(t.expiredAt),
    maxExtensions: t.maxExtensions,
    extensionsUsed: t.extensionsUsed,
    outboundApproved: t.outboundApprovedAt !== undefined,
    etag: t.etag,
  };
}

export interface TrialsPage {
  rows: TrialRow[];
  purgeDueCount: number;
}

const trialsKey = ["trials"] as const;

// useTrials reads one page, filtered by state ("" is every state).
export function useTrials(state: TrialStateView | "", page: number) {
  const { identity } = useApiClients();
  return useQuery<TrialsPage, ApiError>({
    queryKey: [...trialsKey, state, page],
    placeholderData: keepPreviousData,
    queryFn: () =>
      callApi(async () => {
        const res = await identity.listTrials({
          state: state === "" ? TrialState.UNSPECIFIED : states[state],
          limit: PAGE_SIZE,
          offset: page * PAGE_SIZE,
        });
        return { rows: res.trials.map(toRow), purgeDueCount: res.purgeDueCount };
      }),
  });
}

export type TrialAction = { kind: "approve" } | { kind: "extend"; days: number } | { kind: "end" } | { kind: "convert" };

// ActionOutcome is how an action ended: done, or why not in the
// console's words.
export type ActionOutcome = { ok: true; row: TrialRow } | { ok: false; message: string };

export function useTrialAction() {
  const { identity } = useApiClients();
  const queryClient = useQueryClient();
  return useMutation<ActionOutcome, never, { row: TrialRow; action: TrialAction }>({
    mutationFn: async ({ row, action }) => {
      const req = { tenantId: row.tenantId, etag: row.etag };
      try {
        let trial: Trial | undefined;
        switch (action.kind) {
          case "approve":
            trial = (await identity.approveTrialOutbound(req)).trial;
            break;
          case "extend":
            trial = (await identity.extendTrial({ ...req, days: action.days })).trial;
            break;
          case "end":
            trial = (await identity.endTrial(req)).trial;
            break;
          case "convert":
            trial = (await identity.convertTrial(req)).trial;
            break;
        }
        await queryClient.invalidateQueries({ queryKey: trialsKey });
        return trial ? { ok: true, row: toRow(trial) } : { ok: false, message: TRIAL_FAILED };
      } catch (err) {
        const d = errorDetail(err);
        if (d.aborted || d.kind === "not-found") await queryClient.invalidateQueries({ queryKey: trialsKey });
        if (d.aborted) return { ok: false, message: TRIAL_STALE };
        if (d.kind === "forbidden") return { ok: false, message: TRIAL_FORBIDDEN };
        return { ok: false, message: refusalText(d.rawMessage) ?? TRIAL_FAILED };
      }
    },
  });
}
