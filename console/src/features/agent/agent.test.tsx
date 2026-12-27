import { screen, waitFor, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { http, HttpResponse } from "msw";
import { describe, expect, it } from "vitest";
import { AgentState, PbxService } from "../../api/gen/atsapbx/v1/pbx_pb";
import { agentFixtures, ConnectRefusal, pbxHandler, seededReasonCodes } from "../../api/mocks/agent";
import { routes } from "../../app/routes";
import { server } from "../../test/msw";
import { renderApp, signedIn, tenantA } from "../../test/session";

// pbx-queues task 1.6 (coverage.md, Requirement "An agent has one state"
// and "Missed offers pause an agent"): the Agent page against the frozen
// 1.2c contract, answered by the typed MSW handlers in api/mocks/agent.ts.

const m = PbxService.method;
const nowSeconds = () => BigInt(Math.floor(Date.now() / 1000));
const wrapUpEndingIn = (seconds: number) => ({
  principalId: agentFixtures.wrapUp.principalId,
  state: AgentState.WRAP_UP,
  extensionNumber: "1001",
  wrapupUntil: { seconds: nowSeconds() + BigInt(seconds) },
  version: 5n,
});

// expectStatus waits for the one live status region to say text.
async function expectStatus(text: string) {
  await waitFor(() => expect(screen.getByRole("status", { name: "Agent status" })).toHaveTextContent(text));
}

async function openAgentPage() {
  renderApp(routes, "/agent");
  expect(await screen.findByRole("heading", { level: 1, name: "Agent" })).toBeInTheDocument();
}

describe("agent page", () => {
  it("logs in with the extension and shows the agent ready", async () => {
    let login: unknown;
    server.use(pbxHandler(m.loginAgent, (req) => { login = req; return { agent: agentFixtures.ready }; }));
    const user = userEvent.setup();
    await openAgentPage();
    await expectStatus("Logged out");
    await user.click(screen.getByRole("button", { name: "Log in" }));
    await expectStatus("Ready");
    expect(login).toMatchObject({ tenantId: tenantA.tenantId, extensionId: "" });
    expect(screen.getByText(/Extension 1001/)).toBeInTheDocument();
  });

  it("asks which extension when the agent owns several", async () => {
    const mine = (id: string, number: string) => ({ extensionId: id, number, displayName: number, assignedPrincipalId: tenantA.principalId });
    server.use(
      http.post("http://localhost:3000/atsapbx.v1.PbxService/ListExtensions", () =>
        HttpResponse.json({ extensions: [mine("e1", "1001"), mine("e2", "1002"), { extensionId: "e3", number: "1003", assignedPrincipalId: "someone-else" }] }),
      ),
    );
    let login: { extensionId?: string } | undefined;
    server.use(pbxHandler(m.loginAgent, (req) => { login = req; return { agent: agentFixtures.ready }; }));
    const user = userEvent.setup();
    await openAgentPage();
    const picker = await screen.findByLabelText("Extension");
    expect(within(picker).queryByRole("option", { name: /1003/ })).not.toBeInTheDocument();
    await user.selectOptions(picker, "e2");
    await user.click(screen.getByRole("button", { name: "Log in" }));
    await waitFor(() => expect(login?.extensionId).toBe("e2"));
  });

  it("shows 'Extension 1001 has no phone connected' and stays logged out", async () => {
    server.use(pbxHandler(m.loginAgent, () => new ConnectRefusal("failed_precondition", "Extension 1001 has no phone connected")));
    const user = userEvent.setup();
    await openAgentPage();
    await user.click(await screen.findByRole("button", { name: "Log in" }));
    expect(await screen.findByRole("alert")).toHaveTextContent("Extension 1001 has no phone connected");
    await expectStatus("Logged out");
  });

  it("never shows server text it does not recognise", async () => {
    server.use(pbxHandler(m.loginAgent, () => new ConnectRefusal("failed_precondition", "pq: relation agents leaked")));
    const user = userEvent.setup();
    await openAgentPage();
    await user.click(await screen.findByRole("button", { name: "Log in" }));
    expect(await screen.findByRole("alert")).toHaveTextContent("This cannot be done in the current state");
    expect(screen.queryByText(/pq:/)).not.toBeInTheDocument();
  });

  it("offers only enabled tenant reasons", async () => {
    server.use(
      pbxHandler(m.getMyAgent, () => ({ agent: agentFixtures.ready })),
      pbxHandler(m.listReasonCodes, () => ({ reasonCodes: [...seededReasonCodes, { code: "OLD", label: "Old reason", enabled: false }] })),
    );
    await openAgentPage();
    const reason = await screen.findByLabelText("Reason");
    await waitFor(() => expect(within(reason).getByRole("option", { name: "Lunch" })).toBeInTheDocument());
    expect(within(reason).queryByRole("option", { name: "Old reason" })).not.toBeInTheDocument();
  });

  it("sets not ready with the chosen reason, then ready again", async () => {
    let set: { state?: AgentState; reasonCode?: string; expectedVersion?: bigint } | undefined;
    server.use(
      pbxHandler(m.getMyAgent, () => ({ agent: agentFixtures.ready })),
      pbxHandler(m.setAgentState, (req) => {
        set = req;
        return { agent: req.state === AgentState.READY ? agentFixtures.ready : agentFixtures.notReady("LUNCH", "Lunch") };
      }),
    );
    const user = userEvent.setup();
    await openAgentPage();
    const reason = await screen.findByLabelText("Reason");
    await waitFor(() => expect(within(reason).getByRole("option", { name: "Lunch" })).toBeInTheDocument());
    await user.selectOptions(reason, "LUNCH");
    await user.click(screen.getByRole("button", { name: "Not ready" }));
    await expectStatus("Not ready: Lunch");
    expect(set).toMatchObject({ state: AgentState.NOT_READY, reasonCode: "LUNCH", expectedVersion: 2n });
    await user.click(screen.getByRole("button", { name: "Ready" }));
    await expectStatus("Ready");
    expect(set).toMatchObject({ state: AgentState.READY, expectedVersion: 3n });
  });

  it("shows a refusal in place when ready is refused during a call", async () => {
    server.use(
      pbxHandler(m.getMyAgent, () => ({ agent: { ...agentFixtures.notReady("LUNCH", "Lunch") } })),
      pbxHandler(m.setAgentState, () => new ConnectRefusal("failed_precondition", "You are on a call")),
    );
    const user = userEvent.setup();
    await openAgentPage();
    await user.click(await screen.findByRole("button", { name: "Ready" }));
    expect(await screen.findByRole("alert")).toHaveTextContent("You are on a call");
    await expectStatus("Not ready: Lunch");
  });

  it("asks to refresh when the state moved on (aborted) and reloads it", async () => {
    let reads = 0;
    server.use(
      pbxHandler(m.getMyAgent, () => { reads++; return { agent: agentFixtures.ready }; }),
      pbxHandler(m.setAgentState, () => new ConnectRefusal("aborted", "some other server wording")),
    );
    const user = userEvent.setup();
    await openAgentPage();
    await waitFor(() => expect(within(screen.getByLabelText("Reason")).getByRole("option", { name: "Lunch" })).toBeInTheDocument());
    await user.selectOptions(screen.getByLabelText("Reason"), "LUNCH");
    await user.click(screen.getByRole("button", { name: "Not ready" }));
    expect(await screen.findByRole("alert")).toHaveTextContent("This cannot be done in the current state. Reload and try again.");
    await waitFor(() => expect(reads).toBeGreaterThan(1));
  });

  it("shows the pending badge 'Not ready after this call'", async () => {
    server.use(pbxHandler(m.getMyAgent, () => ({ agent: agentFixtures.busyPendingNotReady })));
    await openAgentPage();
    expect(await screen.findByText("Not ready after this call")).toBeInTheDocument();
    await expectStatus("On a call");
  });

  it("shows the pending badge 'Logged out after this call'", async () => {
    server.use(
      pbxHandler(m.getMyAgent, () => ({ agent: { ...agentFixtures.ready, state: AgentState.BUSY } })),
      pbxHandler(m.logoutAgent, () => ({ agent: { ...agentFixtures.ready, state: AgentState.BUSY, pendingState: AgentState.LOGGED_OUT } })),
    );
    const user = userEvent.setup();
    await openAgentPage();
    await user.click(await screen.findByRole("button", { name: "Log out" }));
    expect(await screen.findByText("Logged out after this call")).toBeInTheDocument();
  });

  it("counts wrap-up down and Finish makes the agent ready", async () => {
    let wrap = true;
    server.use(
      pbxHandler(m.getMyAgent, () => ({ agent: wrap ? wrapUpEndingIn(20) : agentFixtures.ready })),
      pbxHandler(m.finishWrapUp, () => { wrap = false; return { agent: agentFixtures.ready }; }),
    );
    const user = userEvent.setup();
    await openAgentPage();
    const countdown = await screen.findByText(/Wrap-up ends in 0:(1\d|20)/);
    // The ticking clock is not a live region: it is never announced every second.
    expect(countdown.closest("[aria-live]")).toBeNull();
    const first = countdown.textContent;
    await waitFor(() => expect(screen.getByText(/Wrap-up ends in/).textContent).not.toBe(first), { timeout: 3000 });
    await user.click(screen.getByRole("button", { name: "Finish wrap-up" }));
    await expectStatus("Ready");
    expect(screen.queryByText(/Wrap-up ends in/)).not.toBeInTheDocument();
  });

  it("shows 'You missed 2 calls and were set to Not ready'", async () => {
    let paused = false;
    server.use(pbxHandler(m.getMyAgent, () => ({ agent: paused ? agentFixtures.notReady("missed", "Missed calls") : agentFixtures.ready })));
    await openAgentPage();
    await expectStatus("Ready");
    expect(screen.queryByText(/You missed 2 calls/)).not.toBeInTheDocument();
    paused = true;
    // The page polls the agent; the toast is the one announcement.
    expect(await screen.findByText("You missed 2 calls and were set to Not ready", {}, { timeout: 6000 })).toBeInTheDocument();
    await expectStatus("Not ready: Missed calls");
  }, 10000);

  it("does not toast when the page opens on an agent already paused", async () => {
    server.use(pbxHandler(m.getMyAgent, () => ({ agent: agentFixtures.notReady("missed", "Missed calls") })));
    await openAgentPage();
    await expectStatus("Not ready: Missed calls");
    expect(screen.queryByText(/You missed 2 calls/)).not.toBeInTheDocument();
  });

  it("says a member who is not an agent is not one, and offers no agent controls or nav entry", async () => {
    server.use(pbxHandler(m.getMyAgent, () => new ConnectRefusal("not_found", "You are not an agent")));
    renderApp(routes, "/agent", signedIn({ memberships: [{ ...tenantA, roles: ["AGENT"] }] }));
    expect(await screen.findByText("You are not an agent")).toBeInTheDocument();
    expect(screen.queryByRole("button", { name: "Log in" })).not.toBeInTheDocument();
    expect(within(screen.getByRole("navigation", { name: "Main" })).queryByRole("link", { name: "Agent" })).not.toBeInTheDocument();
  });

  it("offers the nav entry to an agent", async () => {
    renderApp(routes, "/");
    const nav = await screen.findByRole("navigation", { name: "Main" });
    expect(await within(nav).findByRole("link", { name: "Agent" })).toHaveAttribute("href", "/agent");
  });

  it("keeps the admin sections off the Agent page for everyone (they moved to Queues)", async () => {
    renderApp(routes, "/agent");
    await screen.findByRole("button", { name: "Log in" });
    expect(screen.queryByRole("heading", { name: "Reason codes" })).not.toBeInTheDocument();
    expect(screen.queryByRole("heading", { name: "Agent settings" })).not.toBeInTheDocument();
  });
});

// pbx-queues task 6.2 (product-owner verdict S6a, S17c): the agent's own
// page lists their queues and never shows a supervisor's refusal.
describe("agent page after the product-owner walk", () => {
  it("lists the agent's queues with the callers waiting in each", async () => {
    server.use(
      pbxHandler(m.getMyAgent, () => ({
        agent: agentFixtures.ready,
        queues: [
          { queueId: "q1", name: "Sales", waiting: 0, enabled: true },
          { queueId: "q2", name: "Support", waiting: 3, enabled: true },
          { queueId: "q3", name: "VIP", waiting: 1, enabled: false },
        ],
      })),
    );
    await openAgentPage();
    const list = await screen.findByRole("list", { name: "Your queues" });
    const items = within(list).getAllByRole("listitem").map((li) => li.textContent);
    expect(items).toEqual(["Sales: no callers waiting", "Support: 3 callers waiting", "VIP: 1 caller waiting (no calls offered to you)"]);
  });

  it("says when the agent is in no queue", async () => {
    server.use(pbxHandler(m.getMyAgent, () => ({ agent: agentFixtures.ready, queues: [] })));
    await openAgentPage();
    expect(await screen.findByText("You are not in any queue. Ask an administrator to add you to one.")).toBeInTheDocument();
    expect(screen.queryByRole("list", { name: "Your queues" })).not.toBeInTheDocument();
  });

  it("never shows a supervisor's refusal on the agent's own page", async () => {
    server.use(
      pbxHandler(m.getMyAgent, () => ({ agent: agentFixtures.ready })),
      pbxHandler(m.logoutAgent, () => new ConnectRefusal("permission_denied", "You don't supervise this agent")),
    );
    const user = userEvent.setup();
    await openAgentPage();
    await user.click(await screen.findByRole("button", { name: "Log out" }));
    expect(await screen.findByRole("alert")).toHaveTextContent("You do not have permission to do this.");
    expect(screen.queryByText(/supervise/)).not.toBeInTheDocument();
  });

  it("acts on the caller only: no request names another agent", async () => {
    const bodies: unknown[] = [];
    server.use(
      pbxHandler(m.getMyAgent, () => ({ agent: agentFixtures.ready })),
      pbxHandler(m.setAgentState, (req) => { bodies.push(req); return { agent: agentFixtures.notReady("LUNCH", "Lunch") }; }),
      pbxHandler(m.logoutAgent, (req) => { bodies.push(req); return { agent: agentFixtures.loggedOut }; }),
    );
    const user = userEvent.setup();
    await openAgentPage();
    await waitFor(() => expect(within(screen.getByLabelText("Reason")).getByRole("option", { name: "Lunch" })).toBeInTheDocument());
    await user.selectOptions(screen.getByLabelText("Reason"), "LUNCH");
    await user.click(screen.getByRole("button", { name: "Not ready" }));
    await expectStatus("Not ready: Lunch");
    await user.click(screen.getByRole("button", { name: "Log out" }));
    await expectStatus("Logged out");
    expect(bodies).toHaveLength(2);
    for (const b of bodies) expect((b as { principalId?: string }).principalId ?? "").toBe("");
  });
});
