// Test-only MSW handlers for the trial administration contract
// (self-signup-google task 3.0c), typed by the generated IdentityService
// descriptors like the sign-up mocks, so a contract change breaks them at
// compile time. The console builds the Trials screen against them until
// task 3.4 lands the backend. Each handler set keeps its own copy of the
// trials and applies design D4's transitions, refusals and etags.
import { create } from "@bufbuild/protobuf";
import { timestampDate, timestampFromDate } from "@bufbuild/protobuf/wkt";
import { TrialState } from "../gen/atsapbx/v1/auth_pb";
import { IdentityService, TrialSchema, type Trial } from "../gen/atsapbx/v1/identity_pb";
import { ConnectRefusal } from "./agent";
import { handler } from "./signup";

// The refusal texts of the 3.0c contract (identity.proto comments).
export const trialRefusalTexts = {
  extendBounds: "Extend by 1 to 30 days",
  converted: "This trial has been converted",
  alreadyEnded: "This trial has already ended",
  purgeDueApprove: "Extend this trial before approving outbound calls",
  notFound: "No trial for this tenant",
  stale: "Someone else changed this trial; reload",
} as const;

const day = 24 * 60 * 60 * 1000;
// The mocks' clock: fixed, so days left are stable in tests.
export const trialNow = new Date("2027-01-10T09:00:00Z");
const at = (offsetDays: number) => timestampFromDate(new Date(trialNow.getTime() + offsetDays * day));

const seed = (): Trial[] => [
  create(TrialSchema, {
    tenantId: "10000000-0000-4000-8000-000000000001", tenantName: "Acme Dental", state: TrialState.ACTIVE,
    startedAt: at(-4), endsAt: at(10), maxExtensions: 5, maxConcurrentCalls: 2, extensionsUsed: 3,
    adminEmail: "owner@acme.example", etag: "1",
  }),
  create(TrialSchema, {
    tenantId: "10000000-0000-4000-8000-000000000002", tenantName: "Bakery Ndole", state: TrialState.EXPIRED,
    startedAt: at(-20), endsAt: at(-6), expiredAt: at(-6), maxExtensions: 5, maxConcurrentCalls: 2, extensionsUsed: 5,
    outboundApprovedAt: at(-15), adminEmail: "chef@bakery.example", etag: "4",
  }),
  create(TrialSchema, {
    tenantId: "10000000-0000-4000-8000-000000000003", tenantName: "Old Garage", state: TrialState.PURGE_DUE,
    startedAt: at(-60), endsAt: at(-46), expiredAt: at(-46), purgeDueAt: at(-16), maxExtensions: 5, maxConcurrentCalls: 2,
    extensionsUsed: 1, adminEmail: "boss@garage.example", etag: "3",
  }),
  create(TrialSchema, {
    tenantId: "10000000-0000-4000-8000-000000000004", tenantName: "Clinic Bonapriso", state: TrialState.CONVERTED,
    startedAt: at(-30), convertedAt: at(-20), outboundApprovedAt: at(-20), extensionsUsed: 9,
    adminEmail: "admin@clinic.example", etag: "2",
  }),
];

const denied = () => new ConnectRefusal("permission_denied", "permission denied");

// trialHandlersAs answers the five trial RPCs for a platform administrator
// or anyone else (who is refused, as the server will).
export function trialHandlersAs(opts: { platformAdmin: boolean; trials?: Trial[] }) {
  const trials = (opts.trials ?? seed()).map((t) => create(TrialSchema, t));

  // mutate finds the trial, checks the shared preconditions, applies the
  // change and bumps the etag.
  function mutate(req: { tenantId: string; etag: string }, change: (t: Trial) => ConnectRefusal | undefined) {
    if (!opts.platformAdmin) return denied();
    if (req.tenantId === "" || req.etag === "") return new ConnectRefusal("invalid_argument", "tenant_id and etag are required");
    const t = trials.find((x) => x.tenantId === req.tenantId);
    if (!t) return new ConnectRefusal("not_found", trialRefusalTexts.notFound);
    if (t.state === TrialState.CONVERTED) return new ConnectRefusal("failed_precondition", trialRefusalTexts.converted);
    if (req.etag !== t.etag) return new ConnectRefusal("aborted", trialRefusalTexts.stale);
    const refused = change(t);
    if (refused) return refused;
    t.etag = String(Number(t.etag) + 1);
    return { trial: t, etag: t.etag };
  }

  return [
    handler(IdentityService, IdentityService.method.listTrials, (req) => {
      if (!opts.platformAdmin) return denied();
      const limit = req.limit === 0 ? 50 : req.limit;
      if (limit < 1 || limit > 200 || req.offset < 0) return new ConnectRefusal("invalid_argument", "limit must be 1-200");
      const matching = trials
        .filter((t) => req.state === TrialState.UNSPECIFIED || t.state === req.state)
        .toSorted((a, b) => (a.endsAt ? timestampDate(a.endsAt).getTime() : Infinity) - (b.endsAt ? timestampDate(b.endsAt).getTime() : Infinity));
      return {
        trials: matching.slice(req.offset, req.offset + limit),
        purgeDueCount: trials.filter((t) => t.state === TrialState.PURGE_DUE).length,
      };
    }),
    handler(IdentityService, IdentityService.method.approveTrialOutbound, (req) =>
      mutate(req, (t) => {
        if (t.state === TrialState.PURGE_DUE) return new ConnectRefusal("failed_precondition", trialRefusalTexts.purgeDueApprove);
        t.outboundApprovedAt ??= timestampFromDate(trialNow);
        return undefined;
      }),
    ),
    handler(IdentityService, IdentityService.method.extendTrial, (req) => {
      if (opts.platformAdmin && (req.days < 1 || req.days > 30)) {
        return new ConnectRefusal("invalid_argument", trialRefusalTexts.extendBounds);
      }
      return mutate(req, (t) => {
        const from = Math.max(trialNow.getTime(), t.endsAt ? timestampDate(t.endsAt).getTime() : 0);
        t.endsAt = timestampFromDate(new Date(from + req.days * day));
        t.state = TrialState.ACTIVE;
        t.purgeDueAt = undefined;
        return undefined;
      });
    }),
    handler(IdentityService, IdentityService.method.endTrial, (req) =>
      mutate(req, (t) => {
        if (t.state !== TrialState.ACTIVE) return new ConnectRefusal("failed_precondition", trialRefusalTexts.alreadyEnded);
        t.state = TrialState.EXPIRED;
        t.expiredAt = timestampFromDate(trialNow);
        t.endsAt = t.expiredAt;
        return undefined;
      }),
    ),
    handler(IdentityService, IdentityService.method.convertTrial, (req) =>
      mutate(req, (t) => {
        t.state = TrialState.CONVERTED;
        t.convertedAt = timestampFromDate(trialNow);
        t.endsAt = undefined;
        t.maxExtensions = 0;
        t.maxConcurrentCalls = 0;
        t.outboundApprovedAt ??= t.convertedAt;
        return undefined;
      }),
    ),
  ];
}

// The default: the caller is not a platform administrator.
export const trialHandlers = trialHandlersAs({ platformAdmin: false });
