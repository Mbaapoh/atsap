import { screen, waitFor, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { http, HttpResponse } from "msw";
import { describe, expect, it } from "vitest";
import { AgentLoginState, AgentState, PbxService } from "../../api/gen/atsapbx/v1/pbx_pb";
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

  it("keeps the admin sections away from non-administrators", async () => {
    renderApp(routes, "/agent", signedIn({ memberships: [{ ...tenantA, roles: ["AGENT"] }] }));
    await screen.findByRole("button", { name: "Log in" });
    expect(screen.queryByRole("heading", { name: "Reason codes" })).not.toBeInTheDocument();
    expect(screen.queryByRole("heading", { name: "Agent settings" })).not.toBeInTheDocument();
  });
});

describe("agent administration", () => {
  it("lists reason codes, saves a new one and disables one", async () => {
    let saved: { code?: string; label?: string; phoneDigits?: string; productive?: boolean; alertAfterMinutes?: number } | undefined;
    let disabled: string | undefined;
    server.use(
      pbxHandler(m.upsertReasonCode, (req) => { saved = req; return { reasonCode: { code: req.code, label: req.label, enabled: true } }; }),
      pbxHandler(m.disableReasonCode, (req) => { disabled = req.code; return { reasonCode: { code: req.code, label: "Lunch", enabled: false } }; }),
    );
    const user = userEvent.setup();
    await openAgentPage();
    const section = await screen.findByRole("region", { name: "Reason codes" });
    expect(await within(section).findByText("Lunch")).toBeInTheDocument();

    await user.type(within(section).getByLabelText("Code"), "COACHING");
    await user.type(within(section).getByLabelText("Label"), "Coaching");
    await user.type(within(section).getByLabelText("Phone digits"), "6");
    await user.click(within(section).getByLabelText("Counts as productive"));
    await user.type(within(section).getByLabelText("Alert after (minutes)"), "30");
    await user.click(within(section).getByRole("button", { name: "Save reason code" }));
    await waitFor(() => expect(saved).toMatchObject({ code: "COACHING", label: "Coaching", phoneDigits: "6", productive: true, alertAfterMinutes: 30 }));

    await user.click(within(section).getByRole("button", { name: "Disable Lunch" }));
    await waitFor(() => expect(disabled).toBe("LUNCH"));
  });

  it("shows the field refusal for a bad code without the server's text", async () => {
    server.use(pbxHandler(m.upsertReasonCode, () => new ConnectRefusal("already_exists", "Digits 2 are used by LUNCH")));
    const user = userEvent.setup();
    await openAgentPage();
    const section = await screen.findByRole("region", { name: "Reason codes" });
    await user.type(within(section).getByLabelText("Code"), "X2");
    await user.type(within(section).getByLabelText("Label"), "Two");
    await user.click(within(section).getByRole("button", { name: "Save reason code" }));
    expect(await within(section).findByRole("alert")).toHaveTextContent("Digits 2 are used by LUNCH");
  });

  it("reads and saves the agent settings", async () => {
    let saved: { loginState?: AgentLoginState; offlineGraceSeconds?: number } | undefined;
    server.use(pbxHandler(m.updateAgentSettings, (req) => { saved = req; return { settings: { loginState: req.loginState, offlineGraceSeconds: req.offlineGraceSeconds } }; }));
    const user = userEvent.setup();
    await openAgentPage();
    const section = await screen.findByRole("region", { name: "Agent settings" });
    const login = await within(section).findByLabelText("State after login");
    await waitFor(() => expect(login).toHaveValue(String(AgentLoginState.READY)));
    expect(within(section).getByLabelText("Offline grace (seconds)")).toHaveValue(60);
    await user.selectOptions(login, String(AgentLoginState.NOT_READY));
    await user.clear(within(section).getByLabelText("Offline grace (seconds)"));
    await user.type(within(section).getByLabelText("Offline grace (seconds)"), "90");
    await user.click(within(section).getByRole("button", { name: "Save settings" }));
    await waitFor(() => expect(saved).toMatchObject({ tenantId: tenantA.tenantId, loginState: AgentLoginState.NOT_READY, offlineGraceSeconds: 90 }));
    expect(await screen.findByText("Agent settings saved.")).toBeInTheDocument();
  });
});

