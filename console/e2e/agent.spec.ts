import type { Page } from "@playwright/test";
import { expect, expectAccessible, test } from "./support/test";
import { mockSession } from "./support/session";

// pbx-queues task 1.6, the browser tier on mocked transport (coverage.md,
// "An agent has one state" and "Missed offers pause an agent"). The mock
// is the 1.2c contract's wire form; agent.rig.spec.ts proves the same
// against the real API once task 1.5 lands.

const json = (body: unknown, status = 200) => ({ status, contentType: "application/json", body: JSON.stringify(body) });
const refusal = (code: string, message: string) => json({ code, message }, code === "aborted" ? 409 : 400);

interface AgentWire {
  principalId: string;
  displayName: string;
  state: string;
  reasonCode?: string;
  reasonLabel?: string;
  pendingState?: string;
  extensionNumber?: string;
  wrapupUntil?: string;
  version: string;
}

const base = { principalId: "p", displayName: "Ana Ndip" };
const loggedOut: AgentWire = { ...base, state: "AGENT_STATE_LOGGED_OUT", version: "1" };
const ready: AgentWire = { ...base, state: "AGENT_STATE_READY", extensionNumber: "1001", version: "2" };

const reasons = [
  { code: "BREAK", label: "Break", enabled: true, isDefault: true },
  { code: "LUNCH", label: "Lunch", enabled: true },
];

// mockAgent answers the Agent page from one mutable agent the test moves.
async function mockAgent(page: Page, agent: { value: AgentWire }, roles = ["AGENT"]): Promise<void> {
  await mockSession(page, roles);
  const pbx = (name: string) => `**/atsapbx.v1.PbxService/${name}`;
  await page.route(pbx("GetMyAgent"), (r) => r.fulfill(json({ agent: agent.value })));
  await page.route(pbx("ListReasonCodes"), (r) => r.fulfill(json({ reasonCodes: reasons })));
  await page.route(pbx("GetAgentSettings"), (r) => r.fulfill(json({ settings: { loginState: "AGENT_LOGIN_STATE_READY", offlineGraceSeconds: 60 } })));
  await page.route(pbx("LoginAgent"), (r) => {
    agent.value = ready;
    return r.fulfill(json({ agent: agent.value }));
  });
  await page.route(pbx("SetAgentState"), (r) => {
    const body = r.request().postDataJSON() as { state: string; reasonCode?: string };
    const label = reasons.find((x) => x.code === body.reasonCode)?.label ?? "";
    agent.value =
      body.state === "AGENT_STATE_READY"
        ? ready
        : { ...base, state: "AGENT_STATE_NOT_READY", reasonCode: body.reasonCode, reasonLabel: label, extensionNumber: "1001", version: "3" };
    return r.fulfill(json({ agent: agent.value }));
  });
  await page.route(pbx("FinishWrapUp"), (r) => {
    agent.value = ready;
    return r.fulfill(json({ agent: agent.value }));
  });
}

test("agent: log in, not ready Lunch, ready, finish wrap-up", async ({ page }) => {
  const agent = { value: loggedOut };
  await mockAgent(page, agent);
  await page.goto("/");
  await page.getByRole("navigation", { name: "Main" }).getByRole("link", { name: "Agent" }).click();
  await expect(page.getByRole("heading", { level: 1, name: "Agent" })).toBeVisible();
  const status = page.getByRole("status", { name: "Agent status" });
  await expect(status).toContainText("Logged out");

  await page.getByRole("button", { name: "Log in" }).click();
  await expect(status).toContainText("Ready");
  await expect(page.getByText("Extension 1001")).toBeVisible();

  await page.getByLabel("Reason").selectOption("LUNCH");
  await page.getByRole("button", { name: "Not ready" }).click();
  await expect(status).toContainText("Not ready: Lunch");

  await page.getByRole("button", { name: "Ready", exact: true }).click();
  await expect(status).toContainText("Ready");

  // A queue call ended: the system moves the agent into wrap-up, and the
  // page picks it up on its next read.
  agent.value = { ...base, state: "AGENT_STATE_WRAP_UP", extensionNumber: "1001", wrapupUntil: new Date(Date.now() + 60_000).toISOString(), version: "5" };
  await expect(page.getByText(/Wrap-up ends in 0:[0-5]\d/)).toBeVisible({ timeout: 10_000 });
  await page.getByRole("button", { name: "Finish wrap-up" }).click();
  await expect(status).toContainText("Ready");
  await expect(page.getByText(/Wrap-up ends in/)).toBeHidden();
});

test("agent: login refused for an unregistered extension is shown", async ({ page }) => {
  await mockAgent(page, { value: loggedOut });
  await page.route("**/atsapbx.v1.PbxService/LoginAgent", (r) => r.fulfill(refusal("failed_precondition", "Extension 1001 has no phone connected")));
  await page.goto("/agent");
  await page.getByRole("button", { name: "Log in" }).click();
  await expect(page.getByRole("alert")).toContainText("Extension 1001 has no phone connected");
  await expect(page.getByRole("status", { name: "Agent status" })).toContainText("Logged out");
});

test("agent: logout during a call shows the pending badge", async ({ page }) => {
  const agent = { value: { ...ready, state: "AGENT_STATE_BUSY" } };
  await mockAgent(page, agent);
  await page.route("**/atsapbx.v1.PbxService/LogoutAgent", (r) => {
    agent.value = { ...agent.value, pendingState: "AGENT_STATE_LOGGED_OUT" };
    return r.fulfill(json({ agent: agent.value }));
  });
  await page.goto("/agent");
  await expect(page.getByRole("status", { name: "Agent status" })).toContainText("On a call");
  await page.getByRole("button", { name: "Log out" }).click();
  await expect(page.getByText("Logged out after this call")).toBeVisible();
});

test("agent: the autopause toast appears after two missed calls", async ({ page }) => {
  const agent = { value: ready };
  await mockAgent(page, agent);
  await page.goto("/agent");
  await expect(page.getByRole("status", { name: "Agent status" })).toContainText("Ready");
  agent.value = { ...base, state: "AGENT_STATE_NOT_READY", reasonCode: "missed", reasonLabel: "Missed calls", extensionNumber: "1001", version: "6" };
  await expect(page.getByText("You missed 2 calls and were set to Not ready")).toBeVisible({ timeout: 10_000 });
  await expect(page.getByRole("status", { name: "Agent status" })).toContainText("Not ready: Missed calls");
});

test("agent: the administrator's reason codes and settings are on Queues, not here", async ({ page }) => {
  await mockAgent(page, { value: ready }, ["TENANT_ADMIN"]);
  await page.goto("/agent");
  await expect(page.getByRole("heading", { level: 1, name: "Agent" })).toBeVisible();
  await expect(page.getByRole("region", { name: "Reason codes" })).toHaveCount(0);
  await expect(page.getByRole("region", { name: "Agent settings" })).toHaveCount(0);
});

test("agent: a member who is not an agent is told so and gets no nav entry", async ({ page }) => {
  await mockSession(page, ["AGENT"]);
  await page.route("**/atsapbx.v1.PbxService/GetMyAgent", (r) => r.fulfill(refusal("not_found", "You are not an agent")));
  await page.goto("/agent");
  await expect(page.getByText("You are not an agent")).toBeVisible();
  await expect(page.getByRole("navigation", { name: "Main" }).getByRole("link", { name: "Agent" })).toHaveCount(0);
});

// pbx-queues task 6.2 (product-owner verdict S6a, S17b, S17c): the agent
// sees their queues, only the sections their permissions read, and no
// supervisor wording.
test("agent: the Agent page lists the agent's queues and the nav follows permissions", async ({ page }) => {
  await mockSession(page, ["AGENT"]);
  const pbx = (name: string) => `**/atsapbx.v1.PbxService/${name}`;
  await page.route(pbx("GetMyAgent"), (r) =>
    r.fulfill(json({ agent: ready, queues: [{ queueId: "q1", name: "Sales", enabled: true }, { queueId: "q2", name: "Support", waiting: 2, enabled: true }] })),
  );
  await page.route(pbx("ListReasonCodes"), (r) => r.fulfill(json({ reasonCodes: reasons })));
  await page.route(pbx("LogoutAgent"), (r) => r.fulfill(refusal("permission_denied", "You don't supervise this agent")));
  await page.goto("/agent");
  const nav = page.getByRole("navigation", { name: "Main" });
  await expect(nav.getByRole("link", { name: "Agent" })).toBeVisible();
  await expect(nav.getByRole("link")).toHaveText(["Overview", "Agent", "Call history", "Reports", "Account"]);
  const queues = page.getByRole("list", { name: "Your queues" });
  await expect(queues.getByRole("listitem")).toHaveText(["Sales: no callers waiting", "Support: 2 callers waiting"]);
  await page.getByRole("button", { name: "Log out" }).click();
  await expect(page.getByRole("alert")).toContainText("You do not have permission to do this.");
  await expect(page.getByText(/supervise/)).toHaveCount(0);
  await expectAccessible(page, "the Agent page with the agent's queues");
});

test("agent: an agent in no queue is told so", async ({ page }) => {
  await mockSession(page, ["AGENT"]);
  await page.route("**/atsapbx.v1.PbxService/GetMyAgent", (r) => r.fulfill(json({ agent: ready })));
  await page.route("**/atsapbx.v1.PbxService/ListReasonCodes", (r) => r.fulfill(json({ reasonCodes: reasons })));
  await page.goto("/agent");
  await expect(page.getByText("You are not in any queue. Ask an administrator to add you to one.")).toBeVisible();
});
