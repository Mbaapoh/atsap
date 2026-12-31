import type { Locator, Page } from "@playwright/test";
import { expect, test } from "./support/test";
import { NumberTakenSchema } from "../src/api/gen/atsapbx/v1/pbx_pb";
import { errorDetail } from "../src/api/testing";
import { mockSession } from "./support/session";

// The Call flows tree editor on mocked transport (pbx-ivr-flow-graph task
// 3.4; console-review-fixes slices 1 and 2 rewritten for the graph). The
// console reads and publishes `graph` and never sends `config`; every
// PublishFlow and CreateFlow body is intercepted and asserted.
// flows.rig.spec.ts proves the same against the real API. The UI contract
// (steps are groups named "Step <id>", branches are groups with a "Then"
// picker, options are groups "Option <n>" with a "Key") is stated at the
// top of src/features/flows/flows.test.tsx.

const json = (body: unknown, status = 200) => ({ status, contentType: "application/json", body: JSON.stringify(body) });

type Graph = { entry: string; nodes: Record<string, Record<string, unknown>> };

interface FlowWire {
  flowId: string;
  number: string;
  name: string;
  activeVersion: number;
  graph?: Graph;
}

const QUEUE_ID = "00000000-0000-4000-8000-000000000b01";
const MAILBOX_ANA = "00000000-0000-4000-8000-000000000c01";
const MAILBOX_LOBBY = "00000000-0000-4000-8000-000000000c03";

const goto = (kind: string, ref?: string) => ({ goto: { destination: ref === undefined ? { kind } : { kind, ref } } });

const menuGraph: Graph = {
  entry: "main",
  nodes: {
    main: { menu: { prompt: "sound:demo-congrats", timeoutSeconds: 7, retries: 2, options: { "1": "a", "2": "b" }, noInput: "b", invalid: "a" } },
    a: goto("extension", "x1"),
    b: goto("extension", "x2"),
  },
};

// twoLevel: schedule → menu with *, # and direct dial → second menu with a
// flow and an external destination; a play, a hangup, shared targets.
const twoLevel: Graph = {
  entry: "hours",
  nodes: {
    hours: { schedule: { scheduleId: "s1", open: "main", closed: "closed", holiday: "closed" } },
    main: { menu: { prompt: "sound:demo-congrats", timeoutSeconds: 7, retries: 2, directDial: true, options: { "1": "sales", "*": "sub", "#": "bye" }, noInput: "bye", invalid: "sorry" } },
    sub: { menu: { prompt: "sound:demo-thanks", timeoutSeconds: 5, retries: 1, options: { "1": "other-flow", "2": "out" } } },
    sorry: { play: { prompt: "sound:demo-nogo", next: "bye" } },
    bye: { hangup: { reason: "caller_done" } },
    sales: goto("extension", "x1"),
    "other-flow": goto("flow", "f2"),
    out: goto("external", "+447700900123"),
    closed: goto("hangup"),
  },
};

const mainLine = (graph: Graph = twoLevel): FlowWire => ({ flowId: "f1", number: "4420", name: "Main line", activeVersion: 1, graph });
const nightLine: FlowWire = { flowId: "f2", number: "4430", name: "Night line", activeVersion: 1, graph: { entry: "bye", nodes: { bye: { hangup: { reason: "caller_done" } } } } };

type Sent = { flowId?: string; number?: string; name?: string; graph?: Graph; config?: unknown };

// mockFlows answers the Call flows page's reads: two extensions, one
// schedule, no holidays, and whatever flows the test holds. Create and
// publish are recorded and, unless refused, change the held flows.
async function mockFlows(page: Page, flows: FlowWire[], refuse: { publish?: unknown; create?: unknown } = {}) {
  await mockSession(page, ["TENANT_ADMIN"]);
  const ext = (extensionId: string, number: string) => ({ extensionId, number, displayName: `Desk ${number}`, authUsername: `e_${extensionId}`, deviceType: "DEVICE_TYPE_SIP" });
  await page.route("**/atsapbx.v1.PbxService/ListExtensions", (r) => r.fulfill(json({ extensions: [ext("x1", "1001"), ext("x2", "1002")] })));
  await page.route("**/atsapbx.v1.PbxService/ListHolidays", (r) => r.fulfill(json({ holidays: [] })));
  await page.route("**/atsapbx.v1.PbxService/ListSchedules", (r) => r.fulfill(json({ schedules: [{
    scheduleId: "s1", name: "Office hours", timeZone: "Africa/Douala",
    ranges: [1, 2, 3, 4, 5].map((weekday) => ({ weekday, startMinute: 480, endMinute: 1020 })), override: "SCHEDULE_OVERRIDE_NONE",
  }] })));
  await page.route("**/atsapbx.v1.PbxService/ListFlows", (r) => r.fulfill(json({ flows })));
  await page.route("**/atsapbx.v1.PbxService/ListQueues", (r) => r.fulfill(json({ queues: [
    { queueId: QUEUE_ID, etag: "1", memberCount: 2, settings: { name: "Support", strategy: "QUEUE_STRATEGY_LONGEST_IDLE", enabled: true } },
  ] })));
  await page.route("**/atsapbx.v1.PbxService/ListMailboxes", (r) => r.fulfill(json({ mailboxes: [
    { mailboxId: MAILBOX_ANA, extensionId: "x1", extensionNumber: "1001", name: "Ana Ndip", enabled: true, maxMessages: 100, maxMessageSeconds: 180 },
    { mailboxId: MAILBOX_LOBBY, extensionId: "x3", extensionNumber: "1003", name: "Lobby", enabled: false, maxMessages: 100, maxMessageSeconds: 180 },
  ] })));
  const published: Sent[] = [];
  const created: Sent[] = [];
  await page.route("**/atsapbx.v1.PbxService/PublishFlow", (r) => {
    const body = r.request().postDataJSON() as Sent;
    published.push(body);
    if (refuse.publish) return r.fulfill(json(refuse.publish, 400));
    const i = flows.findIndex((f) => f.flowId === body.flowId);
    flows[i] = { ...flows[i]!, activeVersion: flows[i]!.activeVersion + 1, graph: body.graph };
    return r.fulfill(json({ flow: flows[i] }));
  });
  await page.route("**/atsapbx.v1.PbxService/CreateFlow", (r) => {
    const body = r.request().postDataJSON() as Sent;
    created.push(body);
    if (refuse.create) return r.fulfill(json(refuse.create, 409));
    const flow = { flowId: `f${flows.length + 9}`, number: body.number!, name: body.name!, activeVersion: 1, graph: body.graph };
    flows.push(flow);
    return r.fulfill(json({ flow }));
  });
  return { published, created };
}

const refusal = (node: string, cause: string) => ({ code: "invalid_argument", message: `invalid input: node "${node}": ${cause}` });

function row(page: Page, number: string): Locator {
  return page.getByRole("table", { name: "Call flows of this tenant" }).getByRole("row", { name: new RegExp(number) });
}

async function openPublish(page: Page, name = "Main line", number = "4420"): Promise<Locator> {
  const button = row(page, number).getByRole("button", { name: "Publish…" });
  await expect(button).toBeEnabled();
  await button.click();
  const dialog = page.getByRole("dialog", { name: `Publish ${name}` });
  await expect(dialog).toBeVisible();
  return dialog;
}

const step = (scope: Locator, id: string) => scope.getByRole("group", { name: new RegExp(`^Step ${id}\\b`) });
const steps = (scope: Locator) => scope.getByRole("group", { name: /^Step / });
const branch = (scope: Locator, name: string) => scope.getByRole("group", { name, exact: true });
const options = (stepLoc: Locator) => stepLoc.getByRole("group", { name: /^Option \d+$/ });

// option finds a menu step's option row by its Key input's value.
async function option(stepLoc: Locator, key: string): Promise<Locator> {
  const rows = options(stepLoc);
  const n = await rows.count();
  for (let i = 0; i < n; i++) {
    if ((await rows.nth(i).getByLabel("Key", { exact: true }).inputValue()) === key) return rows.nth(i);
  }
  throw new Error(`no option with key ${key}`);
}

async function addOption(stepLoc: Locator, key: string, then: string): Promise<Locator> {
  const before = await options(stepLoc).count();
  await stepLoc.getByRole("button", { name: "Add option" }).click();
  const added = options(stepLoc).nth(before);
  await added.getByLabel("Key", { exact: true }).fill(key);
  await added.getByLabel("Then", { exact: true }).selectOption({ label: then });
  return added;
}

// shapeOf reads a graph from its entry without node ids, so a graph the
// editor built (with its own new ids) is compared by shape.
function shapeOf(g: Graph, id = g.entry, depth = 0): unknown {
  if (depth > 12) return `↺${id}`;
  const n = g.nodes[id];
  if (!n) return `missing:${id}`;
  const r = (to: unknown) => (typeof to === "string" && to !== "" ? shapeOf(g, to, depth + 1) : undefined);
  if (n.schedule) {
    const s = n.schedule as Record<string, string>;
    return { schedule: s.scheduleId, open: r(s.open), closed: r(s.closed), ...(s.holiday ? { holiday: r(s.holiday) } : {}) };
  }
  if (n.menu) {
    const m = n.menu as Record<string, unknown>;
    const opts = Object.fromEntries(Object.entries((m.options ?? {}) as Record<string, string>).map(([k, to]) => [k, r(to)]));
    return { menu: m.prompt, options: opts, ...(m.noInput ? { noInput: r(m.noInput) } : {}) };
  }
  if (n.play) return { play: (n.play as Record<string, string>).prompt };
  if (n.hangup) return "hang up";
  const d = (n.goto as { destination: { kind: string; ref?: string } }).destination;
  return d.kind === "hangup" ? "hang up" : { [d.kind]: d.ref };
}

// pbx-core/call-flows "A menu option enters a second-level flow" (B):
// schedule → menu → option to a second menu → extension, plus a flow and
// an external destination; the intercepted CreateFlow carries the graph.
test("call flows: build a two-level menu in the tree editor", async ({ page }) => {
  const { created } = await mockFlows(page, [nightLine]);
  await page.goto("/flows");
  await expect(page.getByRole("heading", { level: 1, name: "Call flows" })).toBeVisible();
  await expect(page.getByRole("button", { name: "Add flow" })).toBeEnabled();
  await page.getByRole("button", { name: "Add flow" }).click();
  const add = page.getByRole("dialog", { name: "Add a call flow" });
  await add.getByLabel("DID number").fill("4421");
  await add.getByLabel("Name").fill("Sales line");

  await branch(add, "Start").getByLabel("Then", { exact: true }).selectOption({ label: "Schedule" });
  const hours = steps(add).nth(0);
  await hours.getByLabel("Schedule", { exact: true }).selectOption({ label: "Office hours" });
  await branch(hours, "When open").getByLabel("Then", { exact: true }).selectOption({ label: "Menu" });
  await branch(hours, "When closed").getByLabel("Then", { exact: true }).selectOption({ label: "Hang up" });

  const main = steps(add).nth(1);
  await main.getByLabel("Prompt", { exact: true }).fill("sound:demo-congrats");
  await main.getByLabel("Timeout (seconds)").fill("7");
  await main.getByLabel("Retries").fill("1");
  await (await addOption(main, "1", "Extension")).getByLabel("Extension", { exact: true }).fill("1001");
  await (await addOption(main, "2", "Another call flow")).getByLabel("Call flow", { exact: true }).selectOption({ label: "Night line" });
  await addOption(main, "3", "Menu");

  const sub = steps(add).nth(2);
  await sub.getByLabel("Prompt", { exact: true }).fill("sound:demo-thanks");
  await (await addOption(sub, "1", "Extension")).getByLabel("Extension", { exact: true }).fill("1002");
  await addOption(sub, "#", "Hang up");

  await add.getByRole("button", { name: "Create flow" }).click();
  await expect(add).toBeHidden();
  expect(created).toHaveLength(1);
  expect(created[0]).toMatchObject({ number: "4421", name: "Sales line" });
  expect(created[0]).not.toHaveProperty("config");
  expect(shapeOf(created[0]!.graph!)).toEqual({
    schedule: "s1",
    open: {
      menu: "sound:demo-congrats",
      options: {
        "1": { extension: "x1" },
        "2": { flow: "f2" },
        "3": { menu: "sound:demo-thanks", options: { "1": { extension: "x2" }, "#": "hang up" } },
      },
    },
    closed: "hang up",
  });
  await expect(row(page, "4421")).toContainText("Sales line");
});

// "Republishing without edits keeps the menu" (B).
test("call flows: create a flow, then publish it unchanged and keep its menu", async ({ page }) => {
  const flows: FlowWire[] = [];
  const { created, published } = await mockFlows(page, flows);
  await page.goto("/flows");
  await expect(page.getByText("No call flows yet.")).toBeVisible();

  await page.getByRole("button", { name: "Add flow" }).click();
  const add = page.getByRole("dialog", { name: "Add a call flow" });
  await add.getByLabel("DID number").fill("4420");
  await add.getByLabel("Name").fill("Main line");
  await branch(add, "Start").getByLabel("Then", { exact: true }).selectOption({ label: "Menu" });
  const main = steps(add).nth(0);
  await main.getByLabel("Prompt", { exact: true }).fill("sound:demo-congrats");
  await main.getByLabel("Timeout (seconds)").fill("7");
  await main.getByLabel("Retries").fill("2");
  await (await addOption(main, "1", "Extension")).getByLabel("Extension", { exact: true }).fill("1001");
  await (await addOption(main, "2", "Extension")).getByLabel("Extension", { exact: true }).fill("1002");
  await branch(main, "When no key is pressed").getByLabel("Then", { exact: true }).selectOption({ label: "Extension" });
  await branch(main, "When no key is pressed").getByLabel("Extension", { exact: true }).fill("1002");
  await add.getByRole("button", { name: "Create flow" }).click();
  await expect(add).toBeHidden();
  expect(created).toHaveLength(1);
  expect(created[0]).not.toHaveProperty("config");

  // Publish it again without touching anything.
  await expect(row(page, "4420")).toContainText("v1");
  const publish = await openPublish(page);
  await expect((await option(step(publish, created[0]!.graph!.entry), "2")).getByLabel("Extension", { exact: true })).toHaveValue("1002");
  await publish.getByRole("button", { name: "Publish version" }).click();
  await expect(publish).toBeHidden();
  await expect(row(page, "4420")).toContainText("v2");

  // The intercepted PublishFlow carries the created graph unchanged.
  expect(published).toHaveLength(1);
  expect(published[0]!.flowId).toBe(flows[0]!.flowId);
  expect(published[0]).not.toHaveProperty("config");
  expect(published[0]!.graph).toEqual(created[0]!.graph);
});

// "Republishing a multi-level flow keeps every level" (B).
test("call flows: a two-level flow republished unchanged sends the same graph", async ({ page }) => {
  const { published } = await mockFlows(page, [mainLine(), nightLine]);
  await page.goto("/flows");
  const dialog = await openPublish(page);
  await expect(await option(step(dialog, "main"), "*")).toBeVisible();
  await expect((await option(step(dialog, "sub"), "1")).getByLabel("Call flow", { exact: true })).toHaveValue("f2");
  await dialog.getByRole("button", { name: "Publish version" }).click();
  await expect(dialog).toBeHidden();
  expect(published).toHaveLength(1);
  expect(published[0]!.graph).toEqual(twoLevel);
  expect(published[0]).not.toHaveProperty("config");
});

// "Direct dial reaches an extension" and "Star and hash are accepted
// keys" (B, task 4.2): the intercepted PublishFlow carries direct_dial and
// the star and hash options.
test("call flows: direct dial and star and hash options are sent in the publish", async ({ page }) => {
  const { published } = await mockFlows(page, [mainLine(menuGraph), nightLine]);
  await page.goto("/flows");
  const dialog = await openPublish(page);
  const main = step(dialog, "main");
  await expect(main.getByLabel("Retries")).toHaveValue("2");
  await expect(main.getByLabel("Allow direct dial")).not.toBeChecked();
  await main.getByLabel("Allow direct dial").check();
  await addOption(main, "*", "Hang up");
  await (await addOption(main, "#", "Extension")).getByLabel("Extension", { exact: true }).fill("1002");
  await dialog.getByRole("button", { name: "Publish version" }).click();
  await expect(dialog).toBeHidden();
  expect(published).toHaveLength(1);
  const sent = published[0]!.graph!;
  const menu = sent.nodes.main!.menu as Record<string, unknown>;
  expect(menu).toMatchObject({ timeoutSeconds: 7, retries: 2, directDial: true });
  expect(shapeOf(sent)).toMatchObject({ options: { "1": { extension: "x1" }, "2": { extension: "x2" }, "*": "hang up", "#": { extension: "x2" } } });
  expect(published[0]).not.toHaveProperty("config");
});

// "A refused publish is visible in the dialog" (B).
test("call flows: a refused publish is announced inside the dialog", async ({ page }) => {
  const { published } = await mockFlows(page, [mainLine(menuGraph)], { publish: refusal("main", "menu needs a prompt") });
  await page.goto("/flows");
  const dialog = await openPublish(page);
  const main = step(dialog, "main");
  // A menu without a prompt: the server refuses it.
  await main.getByLabel("Prompt", { exact: true }).fill("");
  await dialog.getByRole("button", { name: "Publish version" }).click();
  await expect.poll(() => published.length).toBe(1);

  // The refusal is inside the open dialog (not behind its backdrop) and
  // names the step; the administrator's input is kept.
  const alert = dialog.getByRole("alert");
  await expect(alert).toContainText("Step main");
  await expect(alert).not.toContainText("invalid input");
  await expect(dialog).toBeVisible();
  await expect(main.getByLabel("Prompt", { exact: true })).toHaveValue("");
  await expect((await option(main, "2")).getByLabel("Extension", { exact: true })).toHaveValue("1002");

  // Nothing was published: the flow is still on v1 once the dialog closes.
  await dialog.getByRole("button", { name: "Cancel" }).click();
  await expect(dialog).toBeHidden();
  await expect(row(page, "4420")).toContainText("v1");
});

// "A refused publish is visible in the dialog", "A bad destination is
// refused" (B): the named node's field is marked and focused.
test("call flows: a refused publish marks the named node", async ({ page }) => {
  await mockFlows(page, [mainLine(), nightLine], { publish: refusal("sub", "menu needs a prompt") });
  await page.goto("/flows");
  const dialog = await openPublish(page);
  const prompt = step(dialog, "sub").getByLabel("Prompt", { exact: true });
  await prompt.fill("");
  await dialog.getByRole("button", { name: "Publish version" }).click();
  await expect(dialog.getByRole("alert")).toContainText("Step sub");
  await expect(prompt).toBeFocused();
  await expect(prompt).toHaveAttribute("aria-invalid", "true");
  await expect(step(dialog, "main").getByLabel("Prompt", { exact: true })).not.toHaveAttribute("aria-invalid", "true");
});

// ivr-caller-feedback 3.1 (B): prompt, play and timeout refusals reach their field.
for (const [name, node, cause, label] of [
  ["a menu without a prompt", "main", "menu needs a prompt", "Prompt"],
  ["a play step without a prompt", "sorry", "menu needs a prompt", "Prompt"],
  ["a menu timeout out of range", "main", "menu timeout must be 1-60 seconds", "Timeout (seconds)"],
] as const) {
  test(`call flows: a refused publish of ${name} marks, focuses and describes the field`, async ({ page }) => {
    await mockFlows(page, [mainLine(), nightLine], { publish: refusal(node, cause) });
    await page.goto("/flows");
    const dialog = await openPublish(page);
    const field = step(dialog, node).getByLabel(label, { exact: true });
    await dialog.getByRole("button", { name: "Publish version" }).click();
    const alert = dialog.getByRole("alert");
    await expect(alert).toContainText(`Step ${node}`);
    await expect(alert).not.toContainText("invalid input");
    await expect(field).toBeFocused();
    await expect(field).toHaveAttribute("aria-invalid", "true");
    await expect(field).toHaveAttribute("aria-describedby", /.+/);
    await expect(field).toHaveAccessibleDescription(new RegExp(`Step ${node}`));
    await field.press("End");
    await field.pressSequentially("1");
    await expect(field).not.toHaveAttribute("aria-invalid", "true");
  });
}

// "An external destination obeys the outbound policy" (B).
test("call flows: an external number the policy refuses is marked on its node", async ({ page }) => {
  await mockFlows(page, [mainLine(), nightLine], { publish: refusal("out", "external number is refused by the outbound policy") });
  await page.goto("/flows");
  const dialog = await openPublish(page);
  await dialog.getByRole("button", { name: "Publish version" }).click();
  const alert = dialog.getByRole("alert");
  await expect(alert).toContainText("Step sub");
  await expect(alert).toContainText(/key 2/i);
  const external = (await option(step(dialog, "sub"), "2")).getByLabel("External number", { exact: true });
  await expect(external).toBeFocused();
  await expect(external).toHaveAttribute("aria-invalid", "true");
  await expect(external).toHaveValue("+447700900123");
});

// "A refused create is visible in the dialog" (B).
test("call flows: a refused create is announced inside the Add dialog", async ({ page }) => {
  const { created } = await mockFlows(page, [mainLine()], { create: { code: "already_exists", message: "number taken" } });
  await page.goto("/flows");
  await expect(row(page, "4420")).toBeVisible();
  await page.getByRole("button", { name: "Add flow" }).click();
  const add = page.getByRole("dialog", { name: "Add a call flow" });
  await add.getByLabel("DID number").fill("4420");
  await add.getByLabel("Name").fill("Second line");
  await branch(add, "Start").getByLabel("Then", { exact: true }).selectOption({ label: "Hang up" });
  await add.getByRole("button", { name: "Create flow" }).click();
  await expect.poll(() => created.length).toBe(1);
  const alert = add.getByRole("alert");
  await expect(alert).toContainText("That already exists.");
  await expect(alert).toBeFocused();
  await expect(add.getByLabel("DID number")).toHaveValue("4420");
  await expect(add.getByLabel("Name")).toHaveValue("Second line");
});

// flow-number-refusal 1.2 (B): a taken number is named on its field.
test("call flows: a taken number is named on the field", async ({ page }) => {
  const { created } = await mockFlows(page, [mainLine()], {
    create: { code: "already_exists", message: "number is already in use", details: [errorDetail(NumberTakenSchema, { number: "4420", usedByKind: "inbound_number" })] },
  });
  await page.goto("/flows");
  await expect(row(page, "4420")).toBeVisible();
  await page.getByRole("button", { name: "Add flow" }).click();
  const add = page.getByRole("dialog", { name: "Add a call flow" });
  await add.getByLabel("DID number").fill("4420");
  await add.getByLabel("Name").fill("Second line");
  await branch(add, "Start").getByLabel("Then", { exact: true }).selectOption({ label: "Hang up" });
  await add.getByRole("button", { name: "Create flow" }).click();
  await expect.poll(() => created.length).toBe(1);
  const field = add.getByLabel("DID number");
  await expect(field).toBeFocused();
  await expect(field).toHaveAttribute("aria-invalid", "true");
  await expect(field).toHaveAccessibleDescription("That number is already used by an inbound number.");
  await expect(add.getByRole("alert")).toHaveCount(0);
  await expect(field).toHaveValue("4420");
});

// console-review-fixes slice 2 (R7): pbx-core/call-flows "Call flows are
// offered to administrators only", "Malformed menu entries are refused,
// never dropped" and "Rolling back a flow is confirmed".

test("call flows: an agent is not offered Call flows", async ({ page }) => {
  await mockSession(page, ["AGENT"]);
  await page.goto("/");
  const nav = page.getByRole("navigation", { name: "Main" });
  await expect(nav.getByRole("link", { name: "Call history" })).toBeVisible();
  await expect(nav.getByRole("link", { name: "Call flows" })).toHaveCount(0);
});

test("call flows: an agent at /flows is told administrator rights are needed", async ({ page }) => {
  await mockSession(page, ["AGENT"]);
  const sent: string[] = [];
  page.on("request", (req) => {
    const rpc = /PbxService\/(ListFlows|ListHolidays|ListFlowVersions)$/.exec(req.url());
    if (rpc) sent.push(rpc[1]!);
  });
  await page.route("**/atsapbx.v1.PbxService/ListFlows", (r) => r.fulfill(json({ flows: [mainLine()] })));
  await page.route("**/atsapbx.v1.PbxService/ListHolidays", (r) => r.fulfill(json({ holidays: [] })));

  await page.goto("/flows");
  await expect(page.getByRole("heading", { level: 1, name: "Call flows" })).toBeVisible();
  await expect(page.getByText("Managing call flows needs administrator rights.")).toBeVisible();
  await expect(page.getByRole("button", { name: "Add flow" })).toHaveCount(0);
  await expect(page.getByRole("heading", { name: "Holidays" })).toHaveCount(0);
  await page.waitForLoadState("networkidle");
  expect(sent).toEqual([]);
});

// "An unknown extension is named" and "A duplicate digit is refused" (B).
test("call flows: a malformed menu entry is named and nothing is sent", async ({ page }) => {
  const { published } = await mockFlows(page, [mainLine(menuGraph)]);
  await page.goto("/flows");
  const dialog = await openPublish(page);
  const main = step(dialog, "main");
  const second = options(main).nth(1);

  // An unknown extension is named.
  const extension = second.getByLabel("Extension", { exact: true });
  await extension.fill("9999");
  await dialog.getByRole("button", { name: "Publish version" }).click();
  await expect(extension).toHaveAccessibleDescription(/Step main, key 2: 9999 is not an extension of this tenant\./);
  await expect(extension).toHaveAttribute("aria-invalid", "true");
  await expect(extension).toBeFocused();
  await expect(extension).toHaveValue("9999");

  // A repeated key is named.
  await extension.fill("1002");
  const key = second.getByLabel("Key", { exact: true });
  await key.fill("1");
  await dialog.getByRole("button", { name: "Publish version" }).click();
  await expect(key).toHaveAccessibleDescription(/Step main: key 1 is used more than once\./);
  await expect(key).toBeFocused();

  await expect(dialog).toBeVisible();
  await dialog.getByRole("button", { name: "Cancel" }).click();
  await expect(row(page, "4420")).toContainText("v1");
  expect(published).toHaveLength(0);
});

// mockVersions answers ListFlowVersions with v1 and v2 of the flow, and
// counts RollbackFlow calls, moving the held flow to the rolled-back version.
async function mockVersions(page: Page, flows: FlowWire[]) {
  const rollbacks: { flowId: string; version: number }[] = [];
  await page.route("**/atsapbx.v1.PbxService/ListFlowVersions", (r) =>
    r.fulfill(json({ versions: [
      { version: 1, graph: menuGraph, publishedAt: "2026-12-01T10:00:00Z" },
      { version: 2, graph: twoLevel, publishedAt: "2026-12-02T10:00:00Z" },
    ] })),
  );
  await page.route("**/atsapbx.v1.PbxService/RollbackFlow", (r) => {
    const body = r.request().postDataJSON() as { flowId: string; version: number };
    rollbacks.push(body);
    flows[0] = { ...flows[0]!, activeVersion: body.version };
    return r.fulfill(json({ flow: flows[0] }));
  });
  return rollbacks;
}

test("call flows: rollback asks first, and declining sends nothing", async ({ page }) => {
  const flows: FlowWire[] = [{ ...mainLine(), activeVersion: 2 }];
  await mockFlows(page, flows);
  const rollbacks = await mockVersions(page, flows);

  await page.goto("/flows");
  await expect(row(page, "4420")).toContainText("v2");
  await row(page, "4420").getByRole("button", { name: "Versions" }).click();
  const dialog = page.getByRole("dialog", { name: "Versions of Main line" });
  const v1 = dialog.getByRole("row", { name: /v1/ });

  let asked = "";
  page.once("dialog", (d) => { asked = d.message(); void d.dismiss(); });
  await v1.getByRole("button", { name: "Roll back" }).click();
  await expect.poll(() => asked).toContain("Roll back Main line to v1?");

  await expect(dialog).toBeVisible();
  await expect(dialog.getByRole("alert")).toHaveCount(0);
  await dialog.getByRole("button", { name: "Close" }).click();
  await expect(row(page, "4420")).toContainText("v2");
  expect(rollbacks).toEqual([]);
});

test("call flows: an accepted rollback names the flow and version", async ({ page }) => {
  const flows: FlowWire[] = [{ ...mainLine(), activeVersion: 2 }];
  await mockFlows(page, flows);
  const rollbacks = await mockVersions(page, flows);

  await page.goto("/flows");
  await expect(row(page, "4420")).toContainText("v2");
  await row(page, "4420").getByRole("button", { name: "Versions" }).click();
  const dialog = page.getByRole("dialog", { name: "Versions of Main line" });

  let asked = "";
  page.once("dialog", (d) => { asked = d.message(); void d.accept(); });
  await dialog.getByRole("row", { name: /v1/ }).getByRole("button", { name: "Roll back" }).click();
  await expect(dialog).toBeHidden();
  expect(asked).toBe("Roll back Main line to v1? Calls to its DID use v1 straight away.");
  expect(rollbacks).toEqual([{ tenantId: "11111111-1111-4111-8111-111111111111", flowId: "f1", version: 1 }]);
  await expect(page.getByRole("status", { name: "Notifications" })).toContainText("Call flow Main line rolled back to v1.");
  await expect(row(page, "4420")).toContainText("v1");
});

// "A missing or disabled queue is refused" (pbx-queues 2.6, B): the queue
// kind is offered with a priority, and the refusal names the node's queue
// field, which is marked, described and focused.
test("flows: a disabled queue refusal is shown on the node", async ({ page }) => {
  const queueGraph: Graph = { entry: "to", nodes: { to: goto("queue", JSON.stringify({ queue_id: QUEUE_ID, priority: 2 })) } };
  const { published } = await mockFlows(page, [mainLine(queueGraph), nightLine], { publish: refusal("to", "queue is disabled") });
  await page.goto("/flows");
  const dialog = await openPublish(page);
  const start = branch(dialog, "Start");
  await expect(start.getByLabel("Then")).toHaveValue("queue");
  await expect(start.getByLabel("Queue")).toHaveValue(QUEUE_ID);
  await expect(start.getByLabel("Priority")).toHaveValue("2");
  await dialog.getByRole("button", { name: "Publish version" }).click();
  await expect.poll(() => published.length).toBe(1);
  await expect(dialog.getByRole("alert")).toContainText("disabled");
  await expect(dialog.getByRole("alert")).not.toContainText("invalid input");
  await expect(start.getByLabel("Queue")).toBeFocused();
  await expect(start.getByLabel("Queue")).toHaveAttribute("aria-invalid", "true");
});

// pbx-voicemail 3.7 (coverage.md, "A menu option opens the voicemail menu", B):
// Voicemail menu is offered with no extra field and published with empty ref.
test("flows: Voicemail menu is offered", async ({ page }) => {
  const { created } = await mockFlows(page, [nightLine]);
  await page.goto("/flows");
  await expect(page.getByRole("button", { name: "Add flow" })).toBeEnabled();
  await page.getByRole("button", { name: "Add flow" }).click();
  const add = page.getByRole("dialog", { name: "Add a call flow" });
  await add.getByLabel("DID number").fill("4461");
  await add.getByLabel("Name").fill("Voicemail access");
  await branch(add, "Start").getByLabel("Then", { exact: true }).selectOption({ label: "Menu" });
  const main = steps(add).nth(0);
  await main.getByLabel("Prompt", { exact: true }).fill("sound:demo-congrats");
  const opt = await addOption(main, "9", "Voicemail menu");
  await expect(opt.getByLabel("Mailbox", { exact: true })).toHaveCount(0);
  await add.getByRole("button", { name: "Create flow" }).click();
  await expect(add).toBeHidden();
  expect(created).toHaveLength(1);
  expect(shapeOf(created[0]!.graph!)).toEqual({
    menu: "sound:demo-congrats",
    options: { "9": { voicemail_main: undefined } },
  });
});

// pbx-voicemail 3.7 (coverage.md, "A missing or disabled mailbox is refused", B):
// a disabled mailbox refusal stays in the open dialog and focuses the Mailbox field.
test("flows: a disabled mailbox refusal stays in the dialog", async ({ page }) => {
  const vmGraph: Graph = { entry: "to", nodes: { to: goto("voicemail", JSON.stringify({ mailbox_id: MAILBOX_LOBBY })) } };
  const { published } = await mockFlows(page, [mainLine(vmGraph), nightLine], { publish: refusal("to", "mailbox is disabled") });
  await page.goto("/flows");
  const dialog = await openPublish(page);
  const start = branch(dialog, "Start");
  await expect(start.getByLabel("Then")).toHaveValue("voicemail");
  await expect(start.getByLabel("Mailbox")).toHaveValue(MAILBOX_LOBBY);
  await dialog.getByRole("button", { name: "Publish version" }).click();
  await expect.poll(() => published.length).toBe(1);
  await expect(dialog).toBeVisible();
  await expect(dialog.getByRole("alert")).toContainText("disabled");
  await expect(dialog.getByRole("alert")).not.toContainText("invalid input");
  await expect(start.getByLabel("Mailbox")).toBeFocused();
  await expect(start.getByLabel("Mailbox")).toHaveAttribute("aria-invalid", "true");
});

// ivr-menu-shortcuts 3.4 (B): Repeat/Back shortcuts compile to option edges and
// direct_dial_allow round-trips through the flow editor.
test("flows: menu shortcuts and direct-dial allow list", async ({ page }) => {
  const flows: FlowWire[] = [];
  const { created } = await mockFlows(page, flows);
  await page.goto("/flows");

  await page.getByRole("button", { name: "Add flow" }).click();
  const add = page.getByRole("dialog", { name: "Add a call flow" });
  await add.getByLabel("DID number").fill("4490");
  await add.getByLabel("Name").fill("Shortcuts");

  await branch(add, "Start").getByLabel("Then", { exact: true }).selectOption({ label: "Menu" });
  const main = steps(add).nth(0);
  await main.getByLabel("Prompt", { exact: true }).fill("sound:main");
  await main.getByLabel("Allow direct dial").check();
  await main.getByLabel("Allowed extensions (optional)").fill("100, 200-299");
  await addOption(main, "1", "Menu");

  const sub = steps(add).nth(1);
  await sub.getByLabel("Prompt", { exact: true }).fill("sound:sub");
  await sub.getByRole("button", { name: "Add option" }).click();
  const subOpt1 = sub.getByRole("group", { name: "Option 1" });
  await subOpt1.getByLabel("Key", { exact: true }).fill("*");
  await subOpt1.getByRole("button", { name: "Repeat this menu" }).click();

  await sub.getByRole("button", { name: "Add option" }).click();
  const subOpt2 = sub.getByRole("group", { name: "Option 2" });
  await subOpt2.getByLabel("Key", { exact: true }).fill("0");
  await subOpt2.getByRole("button", { name: "Back to previous menu" }).click();

  await add.getByRole("button", { name: "Create flow" }).click();
  await expect(add).toBeHidden();
  expect(created).toHaveLength(1);
  expect(created[0]!.graph!.nodes["menu-1"]).toMatchObject({
    menu: { directDial: true, directDialAllow: ["100", "200-299"] },
  });
  expect(created[0]!.graph!.nodes["menu-2"]).toMatchObject({
    menu: { options: { "*": "menu-2", "0": "menu-1" } },
  });
});
