import { timestampDate } from "@bufbuild/protobuf/wkt";
import { Code, ConnectError } from "@connectrpc/connect";
import { describe, expect, it } from "vitest";
import { server } from "../../test/msw";
import { createApiClients } from "../clients";
import { TrialState } from "../gen/atsapbx/v1/auth_pb";
import { createApiTransport } from "../transport";
import { trialHandlersAs, trialNow, trialRefusalTexts } from "./trial";

// The trial mocks answer the generated clients as the 3.0c contract says,
// so the Trials screen can be built on them before task 3.4.
const clients = () => createApiClients(createApiTransport({ baseUrl: "http://localhost:3000" }));

const fail = (p: Promise<unknown>) =>
  p.then(
    () => undefined,
    (e: unknown) => e,
  );

// refusal is the code and text of a ConnectError, or undefined.
function refusal(err: unknown) {
  return err instanceof ConnectError ? { code: err.code, text: err.rawMessage } : undefined;
}

const ACME = "10000000-0000-4000-8000-000000000001";
const BAKERY = "10000000-0000-4000-8000-000000000002";
const GARAGE = "10000000-0000-4000-8000-000000000003";
const CLINIC = "10000000-0000-4000-8000-000000000004";
const day = 24 * 60 * 60 * 1000;

describe("trial contract mocks", () => {
  it("refuse everyone but a platform administrator", async () => {
    // The default handlers: not a platform administrator.
    expect(refusal(await fail(clients().identity.listTrials({})))?.code).toBe(Code.PermissionDenied);
    expect(refusal(await fail(clients().identity.extendTrial({ tenantId: ACME, etag: "1", days: 7 })))?.code).toBe(Code.PermissionDenied);
  });

  it("list every trial soonest end first, filter by state, and count purge-due", async () => {
    server.use(...trialHandlersAs({ platformAdmin: true }));
    const all = await clients().identity.listTrials({});
    expect(all.trials.map((t) => t.tenantName)).toEqual(["Old Garage", "Bakery Ndole", "Acme Dental", "Clinic Bonapriso"]);
    expect(all.purgeDueCount).toBe(1);
    const expired = await clients().identity.listTrials({ state: TrialState.EXPIRED });
    expect(expired.trials.map((t) => t.tenantId)).toEqual([BAKERY]);
    expect(expired.purgeDueCount).toBe(1);
    const page = await clients().identity.listTrials({ limit: 1, offset: 1 });
    expect(page.trials.map((t) => t.tenantId)).toEqual([BAKERY]);
    expect(refusal(await fail(clients().identity.listTrials({ limit: 201 })))?.code).toBe(Code.InvalidArgument);
  });

  it("extend by 1 to 30 days from now, reactivating an ended trial", async () => {
    server.use(...trialHandlersAs({ platformAdmin: true }));
    for (const days of [0, 31]) {
      expect(refusal(await fail(clients().identity.extendTrial({ tenantId: BAKERY, etag: "4", days })))).toEqual({ code: Code.InvalidArgument, text: trialRefusalTexts.extendBounds });
    }
    const out = await clients().identity.extendTrial({ tenantId: GARAGE, etag: "3", days: 7 });
    expect(out.trial?.state).toBe(TrialState.ACTIVE);
    expect(out.trial?.purgeDueAt).toBeUndefined();
    expect(timestampDate(out.trial!.endsAt!).getTime()).toBe(trialNow.getTime() + 7 * day);
    expect(out.etag).toBe("4");
    expect(out.trial?.etag).toBe(out.etag);
  });

  it("refuse a stale etag, an unknown tenant and a converted trial", async () => {
    server.use(...trialHandlersAs({ platformAdmin: true }));
    expect(refusal(await fail(clients().identity.endTrial({ tenantId: ACME, etag: "0" })))).toEqual({ code: Code.Aborted, text: trialRefusalTexts.stale });
    expect(refusal(await fail(clients().identity.endTrial({ tenantId: "10000000-0000-4000-8000-0000000000ff", etag: "1" })))).toEqual({ code: Code.NotFound, text: trialRefusalTexts.notFound });
    expect(refusal(await fail(clients().identity.extendTrial({ tenantId: CLINIC, etag: "2", days: 7 })))).toEqual({ code: Code.FailedPrecondition, text: trialRefusalTexts.converted });
    expect(refusal(await fail(clients().identity.endTrial({ tenantId: ACME, etag: "" })))?.code).toBe(Code.InvalidArgument);
  });

  it("end an active trial once, approve outbound, and convert", async () => {
    server.use(...trialHandlersAs({ platformAdmin: true }));
    const id = clients().identity;
    const approved = await id.approveTrialOutbound({ tenantId: ACME, etag: "1" });
    expect(approved.trial?.outboundApprovedAt).toBeDefined();
    const ended = await id.endTrial({ tenantId: ACME, etag: approved.etag });
    expect(ended.trial?.state).toBe(TrialState.EXPIRED);
    expect(refusal(await fail(id.endTrial({ tenantId: ACME, etag: ended.etag })))).toEqual({ code: Code.FailedPrecondition, text: trialRefusalTexts.alreadyEnded });
    expect(refusal(await fail(id.approveTrialOutbound({ tenantId: GARAGE, etag: "3" })))).toEqual({ code: Code.FailedPrecondition, text: trialRefusalTexts.purgeDueApprove });
    const converted = await id.convertTrial({ tenantId: ACME, etag: ended.etag });
    expect(converted.trial?.state).toBe(TrialState.CONVERTED);
    expect(converted.trial?.endsAt).toBeUndefined();
    expect(converted.trial?.maxExtensions).toBe(0);
    expect(refusal(await fail(id.approveTrialOutbound({ tenantId: ACME, etag: converted.etag })))).toEqual({ code: Code.FailedPrecondition, text: trialRefusalTexts.converted });
  });
});
