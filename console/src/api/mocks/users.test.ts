import { describe, expect, it } from "vitest";
import { server } from "../../test/msw";
import { createApiClients } from "../clients";
import { InvitationDelivery } from "../gen/atsapbx/v1/identity_pb";
import { createApiTransport } from "../transport";
import { provisionPrincipalHandler } from "./users";

// The Add user mock answers the generated client with the invitation
// outcome the contract describes.
const clients = () => createApiClients(createApiTransport({ baseUrl: "http://localhost:3000" }));
const add = (password = "") => clients().identity.provisionPrincipal({ tenantId: "t1", email: "cara@example.com", role: "AGENT", password });

describe("ProvisionPrincipal mock", () => {
  it("reports an emailed invitation by default, and none needed with a password", async () => {
    expect((await add()).invitation).toBe(InvitationDelivery.EMAILED);
    expect((await add("first password 1")).invitation).toBe(InvitationDelivery.NOT_NEEDED);
  });

  it("reports mail not configured when the server has no mail", async () => {
    server.use(provisionPrincipalHandler({ mail: false }));
    const res = await add();
    expect(res.invitation).toBe(InvitationDelivery.MAIL_NOT_CONFIGURED);
    expect(res.principal?.email).toBe("cara@example.com");
  });
});
