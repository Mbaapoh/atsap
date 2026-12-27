import { screen, within } from "@testing-library/react";
import { describe, expect, it } from "vitest";
import { PbxService } from "../../api/gen/atsapbx/v1/pbx_pb";
import { pbxHandler } from "../../api/mocks/agent";
import { voicemailHandlersAs } from "../../api/mocks/voicemail";
import { routes } from "../../app/routes";
import { server } from "../../test/msw";
import { renderApp, signedIn, tenantA } from "../../test/session";

// pbx-voicemail task 1.5 (coverage.md, "Voicemail is not offered to a
// member without an extension"): the navigation offers Voicemail to
// administrators and to members with pbx.self.voicemail who own an
// extension (design D10), as pbx-queues 6.2 made navigation follow
// permissions.

const m = PbxService.method;
const as = (role: string) => signedIn({ memberships: [{ ...tenantA, roles: [role] }] });

describe("Voicemail in the navigation", () => {
  it("is not in the navigation without an owned extension", async () => {
    // Later server.use calls win over earlier ones.
    server.use(...voicemailHandlersAs("owner"));
    server.use(pbxHandler(m.listMailboxes, () => ({ mailboxes: [] })));
    renderApp(routes, "/voicemail", as("AGENT"));
    // Opening /voicemail says there is no mailbox for them.
    expect(await screen.findByText(/There is no mailbox for you/)).toBeInTheDocument();
    const nav = screen.getByRole("navigation", { name: "Main" });
    expect(within(nav).queryByRole("link", { name: "Voicemail" })).not.toBeInTheDocument();
    expect(screen.queryByRole("region", { name: "My mailbox" })).not.toBeInTheDocument();
  });

  it.each(["AGENT", "SUPERVISOR"])("is offered to a %s who owns an extension", async (role) => {
    server.use(...voicemailHandlersAs("owner"));
    renderApp(routes, "/", as(role));
    const nav = screen.getByRole("navigation", { name: "Main" });
    expect(await within(nav).findByRole("link", { name: "Voicemail" })).toHaveAttribute("href", "/voicemail");
  });

  it("is offered to an administrator whatever they own", async () => {
    server.use(pbxHandler(m.listMailboxes, () => ({ mailboxes: [] })));
    renderApp(routes, "/");
    const nav = screen.getByRole("navigation", { name: "Main" });
    expect(within(nav).getByRole("link", { name: "Voicemail" })).toHaveAttribute("href", "/voicemail");
  });

  it("asks nothing of the server for a role without voicemail", async () => {
    let asked = false;
    server.use(pbxHandler(m.listMailboxes, () => { asked = true; return { mailboxes: [] }; }));
    renderApp(routes, "/voicemail", as("AUDITOR"));
    expect(await screen.findByText(/There is no mailbox for you/)).toBeInTheDocument();
    expect(asked).toBe(false);
  });
});
