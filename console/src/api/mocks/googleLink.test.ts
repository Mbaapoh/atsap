import { timestampDate } from "@bufbuild/protobuf/wkt";
import { Code, ConnectError } from "@connectrpc/connect";
import { describe, expect, it } from "vitest";
import { server } from "../../test/msw";
import { createApiClients } from "../clients";
import { createApiTransport } from "../transport";
import { googleLinkHandlersAs, googleLinkRefusalTexts, mockCurrentPassword, mockLinkedAt } from "./googleLink";

// The Google link mocks answer the generated client as the contract says,
// so the Account page can be built on them.
const clients = () => createApiClients(createApiTransport({ baseUrl: "http://localhost:3000" }));

const fail = (p: Promise<unknown>) =>
  p.then(
    () => undefined,
    (e: unknown) => e,
  );

function refusal(err: unknown) {
  return err instanceof ConnectError ? { code: err.code, text: err.rawMessage } : undefined;
}

describe("Google link contract mocks", () => {
  it("report no link by default", async () => {
    const res = await clients().auth.getGoogleLink({});
    expect(res.linked).toBe(false);
    expect(res.email).toBe("");
    expect(res.linkedAt).toBeUndefined();
    expect(res.passwordSet).toBe(true);
  });

  it("report a link with its email and date, then unlink it with the password", async () => {
    server.use(...googleLinkHandlersAs({ linked: true }));
    const before = await clients().auth.getGoogleLink({});
    expect(before.linked).toBe(true);
    expect(before.email).toBe("ana@gmail.com");
    expect(before.linkedAt && timestampDate(before.linkedAt)).toEqual(mockLinkedAt);

    expect(refusal(await fail(clients().auth.unlinkGoogle({ currentPassword: "wrong" })))).toEqual({
      code: Code.InvalidArgument, text: googleLinkRefusalTexts.wrongPassword,
    });
    await clients().auth.unlinkGoogle({ currentPassword: mockCurrentPassword });
    expect((await clients().auth.getGoogleLink({})).linked).toBe(false);
    expect(refusal(await fail(clients().auth.unlinkGoogle({ currentPassword: mockCurrentPassword })))?.code).toBe(Code.NotFound);
  });

  it("refuse to unlink a person with no password before checking one", async () => {
    server.use(...googleLinkHandlersAs({ linked: true, passwordSet: false }));
    expect(refusal(await fail(clients().auth.unlinkGoogle({ currentPassword: "" })))).toEqual({
      code: Code.FailedPrecondition, text: googleLinkRefusalTexts.noPassword,
    });
    expect((await clients().auth.getGoogleLink({})).linked).toBe(true);
  });
});
