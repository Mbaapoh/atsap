import { screen, waitFor, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { describe, expect, it } from "vitest";
import { AgentState, PbxService } from "../../api/gen/atsapbx/v1/pbx_pb";
import { agentFixtures, ConnectRefusal, pbxHandler } from "../../api/mocks/agent";
import { routes } from "../../app/routes";
import { server } from "../../test/msw";
import { renderApp } from "../../test/session";
import { describeFailure } from "./adapter";

// The Agent page's edges (pbx-queues 1.6): failed reads, fixed refusals
// with a name in them, the extension choice, and the administrator forms'
// less-travelled paths. agent.test.tsx holds the scenarios.

const m = PbxService.method;
const mine = (id: string, number: string, displayName = "") => ({ extensionId: id, number, displayName, assignedPrincipalId: "p-a" });

async function openAgentPage() {
  renderApp(routes, "/agent");
  expect(await screen.findByRole("heading", { level: 1, name: "Agent" })).toBeInTheDocument();
}

describe("agent page edges", () => {
  it("says so, in console words, when the agent cannot be read", async () => {
    server.use(pbxHandler(m.getMyAgent, () => new ConnectRefusal("permission_denied", "pq: secret")));
    await openAgentPage();
    expect(await screen.findByText("Your agent status could not be loaded")).toBeInTheDocument();
    expect(screen.queryByText(/pq:/)).not.toBeInTheDocument();
  });

  it("names the agent who holds the extension", async () => {
    server.use(pbxHandler(m.loginAgent, () => new ConnectRefusal("already_exists", "Extension 1001 is in use by Ana Ndip")));
    const user = userEvent.setup();
    await openAgentPage();
    await user.click(await screen.findByRole("button", { name: "Log in" }));
    expect(await screen.findByRole("alert")).toHaveTextContent("Extension 1001 is in use by Ana Ndip");
  });

  it("logs in at the only extension the agent owns, without asking", async () => {
    let login: { extensionId?: string } | undefined;
    server.use(
      pbxHandler(m.listExtensions, () => ({ extensions: [mine("e1", "1001", "Desk")] })),
      pbxHandler(m.loginAgent, (req) => { login = req; return { agent: agentFixtures.ready }; }),
    );
    const user = userEvent.setup();
    await openAgentPage();
    await waitFor(() => expect(screen.queryByLabelText("Extension")).not.toBeInTheDocument());
    await user.click(screen.getByRole("button", { name: "Log in" }));
    await waitFor(() => expect(login?.extensionId).toBe("e1"));
  });

  it("lists several owned extensions by number and name", async () => {
    server.use(pbxHandler(m.listExtensions, () => ({ extensions: [mine("e1", "1001", "Desk"), mine("e2", "1002")] })));
    await openAgentPage();
    const picker = await screen.findByLabelText("Extension");
    expect(within(picker).getByRole("option", { name: "1001 Desk" })).toBeInTheDocument();
    expect(within(picker).getByRole("option", { name: "1002" })).toBeInTheDocument();
  });

  it("falls back to the code when a reason has no label", async () => {
    server.use(pbxHandler(m.getMyAgent, () => ({ agent: { principalId: "p", state: AgentState.NOT_READY, reasonCode: "offline", extensionNumber: "1001", version: 3n } })));
    await openAgentPage();
    await waitFor(() => expect(screen.getByRole("status", { name: "Agent status" })).toHaveTextContent("Not ready: offline"));
  });
});

describe("describeFailure", () => {
  it("never passes on an unexpected error's own text", () => {
    expect(describeFailure(new Error("pq: secret"))).toBe("Something went wrong. Try again, and contact your administrator if it continues.");
  });
});
