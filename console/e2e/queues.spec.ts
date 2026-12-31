import type { Locator, Page } from "@playwright/test";
import { QueueInUseSchema } from "../src/api/gen/atsapbx/v1/pbx_pb";
import { errorDetail } from "../src/api/testing";
import { expect, expectAccessible, test } from "./support/test";
import { mockSession } from "./support/session";

// pbx-queues task 2.6, the browser tier on mocked transport (coverage.md,
// "A tenant administrator configures queues through the public API" and
// "Queues and agent state are managed in the console by role"). The mocks
// are the 2.0c contract's wire form; queues.rig.spec.ts proves the same
// against the real API once task 2.5 lands.

const json = (body: unknown, status = 200) => ({ status, contentType: "application/json", body: JSON.stringify(body) });
const refusal = (code: string, message: string, details: unknown[] = []) => json({ code, message, details }, code === "aborted" ? 409 : 400);

const PBX = "**/atsapbx.v1.PbxService/";
const ANA = "00000000-0000-4000-8000-0000000000a1";
const BEN = "00000000-0000-4000-8000-0000000000a2";
const CHI = "00000000-0000-4000-8000-0000000000a3";
const SUPPORT = "00000000-0000-4000-8000-000000000b01";
const MAILBOX_ANA = "00000000-0000-4000-8000-000000000c01";

const settings = (name: string, extra: Record<string, unknown> = {}) => ({
  name,
  strategy: "QUEUE_STRATEGY_LONGEST_IDLE",
  ringSeconds: 15,
  retrySeconds: 5,
  autopauseAfterMissed: 2,
  wrapupSeconds: 15,
  maxWaitSeconds: 600,
  maxWaiting: 50,
  joinWhen: "QUEUE_JOIN_WHEN_STAFFED",
  leaveWhen: "QUEUE_LEAVE_WHEN_UNSTAFFED",
  leaveGraceSeconds: 30,
  overflowDestination: { kind: "hangup" },
  announceMode: "QUEUE_ANNOUNCE_MODE_BOTH",
  announceFirstSeconds: 15,
  announceEverySeconds: 60,
  slThresholdSeconds: 20,
  shortAbandonSeconds: 5,
  enabled: true,
  ...extra,
});

interface QueueWire {
  queueId: string;
  etag: string;
  memberCount: number;
  settings: ReturnType<typeof settings>;
}

interface MemberWire {
  principalId: string;
  displayName: string;
  position: number;
  penalty: number;
  enabled: boolean;
}

const person = (principalId: string, displayName: string) => ({ principal: { principalId, displayName, email: `${displayName.split(" ")[0]!.toLowerCase()}@acme.test`, status: "PRINCIPAL_STATUS_ACTIVE" } });

interface Held {
  queues: QueueWire[];
  members: Record<string, MemberWire[]>;
}

// mockQueues answers the Queues screen from queues and members the test
// holds and changes: create and add-member are recorded in them.
async function mockQueues(page: Page, roles = ["TENANT_ADMIN"]): Promise<Held> {
  await mockSession(page, roles);
  const held: Held = {
    queues: [{ queueId: SUPPORT, etag: "1", memberCount: 1, settings: settings("Support", { number: "600" }) }],
    members: { [SUPPORT]: [{ principalId: ANA, displayName: "Ana Ndip", position: 1, penalty: 0, enabled: true }] },
  };
  await page.route("**/atsapbx.v1.IdentityService/ListPrincipals", (r) =>
    r.fulfill(json({ principals: [person(ANA, "Ana Ndip"), person(BEN, "Ben Tabi"), person(CHI, "Chi Fon")] })),
  );
  await page.route(PBX + "ListQueues", (r) => r.fulfill(json({ queues: held.queues })));
  await page.route(PBX + "ListFlows", (r) => r.fulfill(json({ flows: [] })));
  await page.route(PBX + "ListMailboxes", (r) =>
    r.fulfill(json({ mailboxes: [{ mailboxId: MAILBOX_ANA, extensionId: "x1", extensionNumber: "1001", name: "Ana Ndip", enabled: true, maxMessages: 100, maxMessageSeconds: 180 }] })),
  );
  await page.route(PBX + "ListReasonCodes", (r) => r.fulfill(json({ reasonCodes: [] })));
  await page.route(PBX + "GetAgentSettings", (r) => r.fulfill(json({ settings: { loginState: "AGENT_LOGIN_STATE_READY", offlineGraceSeconds: 60 } })));
  await page.route(PBX + "GetQueueLive", (r) => r.fulfill(json({ snapshots: [supportLive()] })));
  await page.route(PBX + "GetQueue", (r) => {
    const { queueId } = r.request().postDataJSON() as { queueId: string };
    return r.fulfill(json({ queue: held.queues.find((q) => q.queueId === queueId), members: held.members[queueId] ?? [] }));
  });
  await page.route(PBX + "CreateQueue", (r) => {
    const body = r.request().postDataJSON() as { settings: ReturnType<typeof settings> };
    const queue = { queueId: `00000000-0000-4000-8000-0000000000${String(held.queues.length + 10)}`, etag: "1", memberCount: 0, settings: body.settings };
    held.queues.push(queue);
    return r.fulfill(json({ queue }));
  });
  await page.route(PBX + "AddQueueMember", (r) => {
    const body = r.request().postDataJSON() as { queueId: string; principalId: string; position: number; penalty?: number; enabled: boolean };
    const name = body.principalId === ANA ? "Ana Ndip" : "Ben Tabi";
    const member = { principalId: body.principalId, displayName: name, position: body.position, penalty: body.penalty ?? 0, enabled: body.enabled };
    held.members[body.queueId] = [...(held.members[body.queueId] ?? []), member];
    const q = held.queues.find((x) => x.queueId === body.queueId);
    if (q) q.memberCount = held.members[body.queueId]!.length;
    return r.fulfill(json({ member }));
  });
  return held;
}

// The Support queue's status snapshot (GetQueueLive, the 5.0c contract's
// wire form), built at LIVE_AT: two callers holding, Ana ringing, Ben on
// lunch.
const LIVE_AT = "2026-12-26T10:00:00Z";
const supportLive = (generatedAt = LIVE_AT) => ({
  queueId: SUPPORT,
  name: "Support",
  generatedAt,
  waiting: 2,
  longestWaitMs: "95000",
  agentsByState: { reserved: 1, notReady: 1 },
  entries: [
    { entryId: "00000000-0000-4000-8000-000000000e01", position: 1, waitedMs: "95000", callerNumber: "+237670000001", status: "QUEUE_ENTRY_STATUS_OFFERED", priority: 5 },
    { entryId: "00000000-0000-4000-8000-000000000e02", position: 2, waitedMs: "40000", status: "QUEUE_ENTRY_STATUS_WAITING" },
  ],
  agents: [
    { principalId: ANA, displayName: "Ana Ndip", state: "AGENT_STATE_RESERVED", stateSince: "2026-12-26T09:59:55Z", enabled: true },
    { principalId: BEN, displayName: "Ben Tabi", state: "AGENT_STATE_NOT_READY", reasonCode: "LUNCH", reasonLabel: "Lunch", stateSince: "2026-12-26T09:30:00Z", enabled: true },
  ],
});

function row(page: Page, name: string): Locator {
  return page.getByRole("table", { name: "Queues of this tenant" }).getByRole("row", { name: new RegExp(name) });
}

async function openRow(page: Page, name: string, action: "Edit" | "Members of" | "Delete"): Promise<Locator> {
  const button = row(page, name).getByRole("button", { name: `${action} ${name}` });
  await expect(button).toBeEnabled();
  await button.click();
  const dialog = page.getByRole("dialog");
  await expect(dialog).toBeVisible();
  return dialog;
}

test("queues: create a queue, add members, route a menu option to it", async ({ page }) => {
  const held = await mockQueues(page);
  // A flow whose menu has an option to change.
  const menu = { entry: "main", nodes: { main: { menu: { prompt: "sound:welcome", timeoutSeconds: 7, retries: 2, options: { "1": "a" }, noInput: "a", invalid: "a" } }, a: { goto: { destination: { kind: "extension", ref: "x1" } } } } };
  const flow = { flowId: "f1", number: "4420", name: "Main line", activeVersion: 1, graph: menu };
  await page.route(PBX + "ListFlows", (r) => r.fulfill(json({ flows: [flow] })));
  await page.route(PBX + "ListExtensions", (r) => r.fulfill(json({ extensions: [{ extensionId: "x1", number: "1001", displayName: "Desk", authUsername: "e_x1", deviceType: "DEVICE_TYPE_SIP" }] })));
  await page.route(PBX + "ListHolidays", (r) => r.fulfill(json({ holidays: [] })));
  const published: { graph?: { nodes: Record<string, { goto?: { destination: { kind: string; ref: string } } }> } }[] = [];
  await page.route(PBX + "PublishFlow", (r) => {
    published.push(r.request().postDataJSON() as (typeof published)[number]);
    return r.fulfill(json({ flow }));
  });

  await page.goto("/queues");
  await expect(page.getByRole("heading", { level: 1, name: "Queues" })).toBeVisible();
  await expect(row(page, "Support")).toContainText("Longest idle");
  const add = page.getByRole("button", { name: "Add queue" });
  await expect(add).toBeEnabled();
  await add.click();
  const dialog = page.getByRole("dialog", { name: "Add a queue" });
  await dialog.getByLabel("Name", { exact: true }).fill("Help desk");
  await dialog.getByLabel("Strategy").selectOption({ label: "Round robin" });
  await expect(dialog.getByLabel("Strategy")).toHaveAccessibleDescription(/turns/);
  await dialog.getByRole("group", { name: "Overflow destination" }).getByLabel("Type").selectOption("hangup");
  await dialog.getByRole("button", { name: "Create queue" }).click();
  await expect(dialog).toBeHidden();
  await expect(page.getByText("Queue Help desk created.")).toBeVisible();
  await expect(row(page, "Help desk")).toContainText("Round robin");

  const members = await openRow(page, "Help desk", "Members of");
  const form = members.getByRole("form", { name: "Add or change a member" });
  await expect(form.getByRole("option", { name: "Ben Tabi" })).toBeAttached();
  await form.getByLabel("Person").selectOption(ANA);
  await form.getByRole("button", { name: "Add member" }).click();
  await expect(members.getByRole("row", { name: /Ana Ndip/ })).toBeVisible();
  await form.getByLabel("Person").selectOption(BEN);
  await form.getByLabel("Penalty").fill("1");
  await form.getByRole("button", { name: "Add member" }).click();
  await expect(members.getByRole("row", { name: /Ben Tabi/ })).toBeVisible();
  expect(held.members[held.queues.at(-1)!.queueId]).toHaveLength(2);
  await members.getByRole("button", { name: "Close" }).click();
  await expect(row(page, "Help desk")).toContainText("2");

  // The flow's option 1 now enters the queue.
  await page.getByRole("navigation", { name: "Main" }).getByRole("link", { name: "Call flows" }).click();
  const publish = page.getByRole("table", { name: "Call flows of this tenant" }).getByRole("row", { name: /4420/ }).getByRole("button", { name: "Publish…" });
  await expect(publish).toBeEnabled();
  await publish.click();
  const flowDialog = page.getByRole("dialog", { name: "Publish Main line" });
  const option = flowDialog.getByRole("group", { name: "Option 1", exact: true });
  await option.getByLabel("Then").selectOption("queue");
  await option.getByLabel("Queue").selectOption({ label: "Help desk" });
  await option.getByLabel("Priority").fill("2");
  await flowDialog.getByRole("button", { name: "Publish version" }).click();
  await expect.poll(() => published.length).toBe(1);
  const to = Object.values(published[0]!.graph!.nodes).find((n) => n.goto?.destination.kind === "queue");
  expect(JSON.parse(to!.goto!.destination.ref)).toEqual({ queue_id: held.queues.at(-1)!.queueId, priority: 2 });
});

test("queues: a range error is shown on the announcement field", async ({ page }) => {
  await mockQueues(page);
  await page.route(PBX + "UpdateQueue", (r) => r.fulfill(refusal("invalid_argument", "Announcements every 20 s are too frequent (30-600)")));
  await page.goto("/queues");
  const dialog = await openRow(page, "Support", "Edit");
  const every = dialog.getByLabel("Repeat announcement every (seconds)");
  await every.fill("20");
  await dialog.getByRole("button", { name: "Save queue" }).click();
  await expect(every).toBeFocused();
  await expect(every).toHaveAttribute("aria-invalid", "true");
  await expect(every).toHaveAccessibleDescription(/Announcements every 20 s are too frequent \(30-600\)/);
  await expect(dialog).toBeVisible();
});

test("queues: a refused save stays in the dialog", async ({ page }) => {
  await mockQueues(page);
  await page.route(PBX + "UpdateQueue", (r) => r.fulfill(refusal("failed_precondition", "A queue can't overflow to itself")));
  await page.goto("/queues");
  const dialog = await openRow(page, "Support", "Edit");
  const overflow = dialog.getByRole("group", { name: "Overflow destination" });
  await overflow.getByLabel("Type").selectOption("queue");
  await overflow.getByLabel("Queue").selectOption({ label: "Support" });
  await dialog.getByLabel("Name", { exact: true }).fill("Support 2");
  await dialog.getByRole("button", { name: "Save queue" }).click();
  await expect(overflow.getByLabel("Type")).toHaveAccessibleDescription(/A queue can't overflow to itself/);
  await expect(overflow.getByLabel("Type")).toBeFocused();
  await expect(dialog).toBeVisible();
  await expect(dialog.getByLabel("Name", { exact: true })).toHaveValue("Support 2");
});

test("queues: a stale save shows the reload copy and reloads", async ({ page }) => {
  await mockQueues(page);
  await page.route(PBX + "UpdateQueue", (r) => r.fulfill(refusal("aborted", "Someone else changed this queue; reload")));
  await page.goto("/queues");
  const dialog = await openRow(page, "Support", "Edit");
  await dialog.getByLabel("Name", { exact: true }).fill("Support 2");
  await dialog.getByRole("button", { name: "Save queue" }).click();
  await expect(dialog.getByRole("alert")).toContainText("Reload and try again");
  await dialog.getByRole("button", { name: "Reload queue" }).click();
  await expect(page.getByRole("dialog").getByLabel("Name", { exact: true })).toHaveValue("Support");
});

test("queues: a member without an extension is refused in the dialog", async ({ page }) => {
  await mockQueues(page);
  await page.route(PBX + "AddQueueMember", (r) => r.fulfill(refusal("failed_precondition", "Chi Fon has no extension")));
  await page.goto("/queues");
  const dialog = await openRow(page, "Support", "Members of");
  const form = dialog.getByRole("form", { name: "Add or change a member" });
  await expect(form.getByRole("option", { name: "Chi Fon" })).toBeAttached();
  await form.getByLabel("Person").selectOption(CHI);
  await form.getByLabel("Position").fill("2");
  await form.getByRole("button", { name: "Add member" }).click();
  await expect(form.getByLabel("Person")).toHaveAccessibleDescription(/Chi Fon has no extension/);
  await expect(form.getByLabel("Person")).toHaveAttribute("aria-invalid", "true");
  await expect(dialog).toBeVisible();
});

test("queues: deleting a queue a flow uses is refused naming the flow", async ({ page }) => {
  await mockQueues(page);
  await page.route(PBX + "DeleteQueue", (r) =>
    r.fulfill(refusal("failed_precondition", "queue is entered by an active IVR flow", [errorDetail(QueueInUseSchema, { flowNames: ["Main menu"] })])),
  );
  await page.goto("/queues");
  const dialog = await openRow(page, "Support", "Delete");
  await dialog.getByRole("button", { name: "Delete queue" }).click();
  await expect(dialog.getByRole("alert")).toContainText("Used by: Main menu");
  await expect(dialog).toBeVisible();
});

test("queues: an agent sees the Agent page and no Queues entry", async ({ page }) => {
  await mockSession(page, ["AGENT"]);
  await page.route(PBX + "GetMyAgent", (r) => r.fulfill(json({ agent: { principalId: "p", displayName: "Ana Ndip", state: "AGENT_STATE_LOGGED_OUT", version: "1" } })));
  await page.route(PBX + "ListReasonCodes", (r) => r.fulfill(json({ reasonCodes: [] })));
  await page.goto("/");
  const nav = page.getByRole("navigation", { name: "Main" });
  await expect(nav.getByRole("link", { name: "Agent" })).toBeVisible();
  await expect(nav.getByRole("link", { name: "Queues" })).toHaveCount(0);
  await page.goto("/queues");
  await expect(page.getByText(/needs administrator or supervisor rights/)).toBeVisible();
});

test("queues: an administrator manages reason codes and agent settings here", async ({ page }) => {
  await mockQueues(page);
  await page.goto("/queues");
  await expect(page.getByRole("region", { name: "Reason codes" })).toBeVisible();
  await expect(page.getByRole("region", { name: "Agent settings" }).getByLabel("Offline grace (seconds)")).toHaveValue("60");
});

// pbx-queues task 5.2 (coverage.md, "Queue status is readable by permitted
// roles"): the status panel on mocked transport, on a pinned clock.
test("queues: the status panel shows waiting callers and agent states and re-reads every 5 s", async ({ page }) => {
  await mockQueues(page, ["SUPERVISOR"]);
  let reads = 0;
  await page.route(PBX + "GetQueueLive", (r) => {
    reads++;
    return r.fulfill(json({ snapshots: [supportLive()] }));
  });
  await page.clock.install({ time: new Date(Date.parse(LIVE_AT) + 7_000) });
  await page.goto("/queues");
  const panel = page.getByRole("region", { name: "Queue status" });
  await expect(panel.getByText(/^Updated \d+ s ago$/)).toBeVisible();
  await expect(panel.getByRole("table", { name: "Status by queue" }).getByRole("row", { name: /Support/ })).toContainText("1 min 35 s");
  const callers = panel.getByRole("table", { name: "Waiting callers in Support" });
  await expect(callers.getByRole("row", { name: /\+237670000001/ })).toContainText("Ringing an agent");
  await expect(callers.getByRole("row", { name: /Withheld/ })).toContainText("40 s");
  await expect(panel.getByRole("table", { name: "Agents in Support" }).getByRole("row", { name: /Ben Tabi/ })).toContainText("Not ready: Lunch");
  const live = panel.getByRole("status");
  await expect(live).toHaveAttribute("aria-live", "polite");
  await expect(live).toContainText("Support: 2 waiting, longest 1 min 35 s. Agents: 0 ready, 1 ringing");
  // The console's standard select, not stretched to the panel (verdict S16b).
  const picker = panel.getByLabel("Show details for");
  await expect(picker).toHaveClass(/\binput\b/);
  const pickerWidth = (await picker.boundingBox())?.width ?? 0;
  const panelWidth = (await panel.boundingBox())?.width ?? 0;
  expect(pickerWidth).toBeLessThan(panelWidth / 2);
  await expectAccessible(page, "the Queues screen with the status panel");

  // Paused 40 s after the snapshot was built, timers run only when the test
  // runs them: the age moves and the panel re-reads after 5 s.
  await page.clock.pauseAt(new Date(Date.parse(LIVE_AT) + 40_000));
  await expect(panel.getByText("Updated 40 s ago")).toBeVisible();
  const before = reads;
  await page.clock.runFor(5_000);
  await expect.poll(() => reads).toBeGreaterThan(before);
  await expect(panel.getByText("Updated 45 s ago")).toBeVisible();
  // The end-of-test scan needs timers running.
  await page.clock.resume();
});

test("queues: a failed status read is reported in plain words, never the server's text", async ({ page }) => {
  await mockQueues(page, ["SUPERVISOR"]);
  await page.route(PBX + "GetQueueLive", (r) => r.fulfill(json({ code: "internal", message: "pq: leaked" }, 500)));
  await page.goto("/queues");
  const panel = page.getByRole("region", { name: "Queue status" });
  await expect(panel.getByRole("alert")).toContainText("Queue status could not be loaded");
  await expect(page.getByText(/pq:/)).toHaveCount(0);
});

test("queues: an agent is not offered the status panel and it is never read", async ({ page }) => {
  await mockSession(page, ["AGENT"]);
  await page.route(PBX + "GetMyAgent", (r) => r.fulfill(json({ agent: { principalId: "p", displayName: "Ana Ndip", state: "AGENT_STATE_LOGGED_OUT", version: "1" } })));
  let reads = 0;
  await page.route(PBX + "GetQueueLive", (r) => {
    reads++;
    return r.fulfill(json({ snapshots: [] }));
  });
  await page.goto("/queues");
  await expect(page.getByText(/needs administrator or supervisor rights/)).toBeVisible();
  await expect(page.getByRole("region", { name: "Queue status" })).toHaveCount(0);
  await expect(page.getByRole("alert")).toHaveCount(0);
  expect(reads).toBe(0);
});

// pbx-voicemail 3.7 (coverage.md, "The maximum wait ends in a mailbox", B):
// overflow to a mailbox is saved with {"mailbox_id": "<uuid>"}.
test("queues: overflow to a mailbox is saved", async ({ page }) => {
  const held = await mockQueues(page);
  await page.goto("/queues");
  const add = page.getByRole("button", { name: "Add queue" });
  await expect(add).toBeEnabled();
  await add.click();
  const dialog = page.getByRole("dialog", { name: "Add a queue" });
  await dialog.getByLabel("Name", { exact: true }).fill("After hours");
  const overflow = dialog.getByRole("group", { name: "Overflow destination" });
  await overflow.getByLabel("Type").selectOption("voicemail");
  await overflow.getByLabel("Mailbox").selectOption(MAILBOX_ANA);
  await dialog.getByRole("button", { name: "Create queue" }).click();
  await expect(dialog).toBeHidden();
  await expect(page.getByText("Queue After hours created.")).toBeVisible();
  const saved = held.queues.find((q) => q.settings.name === "After hours");
  expect(saved?.settings.overflowDestination?.kind).toBe("voicemail");
  expect(JSON.parse((saved?.settings.overflowDestination as { ref?: string } | undefined)?.ref ?? "")).toEqual({ mailbox_id: MAILBOX_ANA });
});
