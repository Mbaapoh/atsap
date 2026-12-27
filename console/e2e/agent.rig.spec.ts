import { expect, test } from "./support/test";
import { forgetContact, rigAvailable, seedAgentProfile, seedContact, seedUser, signIn, FIXTURE_PASSWORD, type RigUser } from "./support/rig";

// pbx-queues task 1.6 against the real API (coverage.md, "An agent has one
// state"): a person logs in at an extension they own that has a registered
// phone, goes not ready with a reason, ready, and logs out. It runs once
// task 1.5 lands the agent RPCs (until then they answer Unimplemented and
// the spec skips with that reason). The state the page shows is checked
// against GetMyAgent, the API's own answer.

let rig = false;
test.beforeAll(async () => {
  rig = await rigAvailable();
});
test.beforeEach(() => {
  test.skip(!rig, "the dev rig is not running (make tilt-up)");
});

let user: RigUser | undefined;
let teardown: (() => Promise<void>) | undefined;
test.afterEach(async () => {
  await teardown?.();
  teardown = undefined;
  user?.cleanup();
  user = undefined;
});

interface AgentWire {
  state: string;
  reasonCode?: string;
  extensionNumber?: string;
}

test("agent: logs in at an owned extension and changes state on the real API", async ({ page, request }) => {
  user = seedUser(["Acme"]);
  const tenantId = user.tenants[0]!.id;
  const signedIn = await request.post("/atsapbx.v1.AuthService/SignIn", { data: { email: user.email, password: FIXTURE_PASSWORD } });
  expect(signedIn.status()).toBe(200);
  const { access } = (await signedIn.json()) as { access: { token: string; principalId: string } };
  const auth = { Authorization: `Bearer ${access.token}` };
  const call = (name: string, data: object) => request.post(`/atsapbx.v1.PbxService/${name}`, { data: { tenantId, ...data }, headers: auth });

  // The agent RPCs exist only from task 1.5, and a member is an agent only
  // with a profile (made by queue membership from task 2.3, so seeded
  // here) and a tenant reason list: skip with the reason rather than fail
  // before then.
  seedAgentProfile(tenantId, access.principalId);
  expect((await call("UpsertReasonCode", { code: "LUNCH", label: "Lunch" })).status()).toBe(200);
  const mine = await call("GetMyAgent", {});
  // Skip only when the server says the RPC does not exist; anything else
  // (500, auth, missing profile) is a real failure.
  const unimplemented = mine.status() === 501 || ((await mine.json().catch(() => ({}))) as { code?: string }).code === "unimplemented";
  test.skip(unimplemented, "GetMyAgent is not implemented yet (task 1.5)");
  expect(mine.status()).toBe(200);

  const number = `74${String(Date.now()).slice(-4)}`;
  const created = await call("CreateExtension", { number, displayName: "Agent e2e", deviceType: "DEVICE_TYPE_SIP" });
  expect(created.status()).toBe(200);
  const extensionId = ((await created.json()) as { extension: { extensionId: string } }).extension.extensionId;
  expect((await call("AssignExtension", { extensionId, principalId: access.principalId })).status()).toBe(200);
  // Login needs a queue membership (pbx-queues 2.3: "not in any queue"
  // otherwise), so the agent joins a real queue through the API.
  const queue = await call("CreateQueue", {
    settings: {
      name: `Agent rig ${number}`, strategy: "QUEUE_STRATEGY_LONGEST_IDLE", ringSeconds: 15, retrySeconds: 5, autopauseAfterMissed: 2, wrapupSeconds: 15,
      maxWaitSeconds: 600, maxWaiting: 50, joinWhen: "QUEUE_JOIN_WHEN_STAFFED", leaveWhen: "QUEUE_LEAVE_WHEN_UNSTAFFED", leaveGraceSeconds: 30,
      overflowDestination: { kind: "hangup" }, announceMode: "QUEUE_ANNOUNCE_MODE_BOTH", announceFirstSeconds: 15, announceEverySeconds: 60,
      slThresholdSeconds: 20, shortAbandonSeconds: 5, enabled: true,
    },
  });
  expect(queue.status()).toBe(200);
  const queueId = ((await queue.json()) as { queue: { queueId: string } }).queue.queueId;
  expect((await call("AddQueueMember", { queueId, principalId: access.principalId, position: 1, enabled: true })).status()).toBe(200);
  seedContact(extensionId);
  teardown = async () => {
    forgetContact(extensionId);
    await call("LogoutAgent", {});
    await call("DeleteExtension", { extensionId });
  };

  await signIn(page, user.email);
  await page.goto("/agent");
  const status = page.getByRole("status", { name: "Agent status" });
  await expect(status).toContainText("Logged out");

  await page.getByRole("button", { name: "Log in" }).click();
  await expect(status).toContainText("Ready");
  await expect(page.getByText(`Extension ${number}`)).toBeVisible();
  const agentNow = async () => ((await (await call("GetMyAgent", {})).json()) as { agent: AgentWire }).agent;
  expect(await agentNow()).toMatchObject({ state: "AGENT_STATE_READY", extensionNumber: number });

  await page.getByLabel("Reason", { exact: true }).selectOption("LUNCH");
  await page.getByRole("button", { name: "Not ready" }).click();
  await expect(status).toContainText("Not ready: Lunch");
  expect(await agentNow()).toMatchObject({ state: "AGENT_STATE_NOT_READY", reasonCode: "LUNCH" });

  await page.getByRole("button", { name: "Ready", exact: true }).click();
  await expect(status).toContainText("Ready");
  expect(await agentNow()).toMatchObject({ state: "AGENT_STATE_READY" });

  await page.getByRole("button", { name: "Log out" }).click();
  await expect(status).toContainText("Logged out");
  expect(await agentNow()).toMatchObject({ state: "AGENT_STATE_LOGGED_OUT" });
});
