import type { APIRequestContext, Locator } from "@playwright/test";
import { expect, test } from "./support/test";
import { FIXTURE_PASSWORD, rigAvailable, seedUser, signIn, type RigUser } from "./support/rig";

// console-review-fixes slice 1 (R5) against the real API on the rig,
// moved to the graph at pbx-ivr-flow-graph task 3.4: pbx-core/call-flows
// "Republishing without edits keeps the menu", "Republishing a multi-level
// flow keeps every level" and "A refused publish is visible in the
// dialog". Fixtures are made through the API; the edits, republishes and
// refusals go through the console's tree editor; ListFlowVersions is the
// evidence. The UI contract is stated at the top of
// src/features/flows/flows.test.tsx.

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

type Graph = { entry: string; nodes: Record<string, Record<string, unknown>> };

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
// editor built is compared by shape.
function shapeOf(g: Graph, id = g.entry, depth = 0): unknown {
  if (depth > 12) return `loop:${id}`;
  const n = g.nodes[id];
  if (!n) return `missing:${id}`;
  const r = (to: unknown) => (typeof to === "string" && to !== "" ? shapeOf(g, to, depth + 1) : undefined);
  if (n.menu) {
    const m = n.menu as Record<string, unknown>;
    return { menu: m.prompt, options: Object.fromEntries(Object.entries((m.options ?? {}) as Record<string, string>).map(([k, to]) => [k, r(to)])) };
  }
  if (n.hangup) return "hang up";
  if (n.goto) {
    const d = (n.goto as { destination: { kind: string; ref?: string } }).destination;
    return d.kind === "hangup" ? "hang up" : { [d.kind]: d.ref };
  }
  return Object.keys(n)[0];
}

interface FlowConfigWire {
  openExtensionId?: string;
  closedExtensionId?: string;
  businessStartMinute?: number;
  businessEndMinute?: number;
  prompt?: string;
  menu?: Record<string, string>;
  menuTimeoutSeconds?: number;
  noInputExtensionId?: string;
  invalidExtensionId?: string;
}

// menuFlow seeds a tenant with two extensions and a flow whose v1 has a
// prompt, a two-branch menu, a timeout and both fallbacks, and registers
// the teardown that removes them through the API.
async function menuFlow(request: APIRequestContext, u: RigUser) {
  const tenantId = u.tenants[0]!.id;
  const signedIn = await request.post("/atsapbx.v1.AuthService/SignIn", { data: { email: u.email, password: FIXTURE_PASSWORD } });
  expect(signedIn.status()).toBe(200);
  const token = ((await signedIn.json()) as { access: { token: string } }).access.token;
  const call = (rpc: string, data: Record<string, unknown>) =>
    request.post(`/atsapbx.v1.PbxService/${rpc}`, { data: { tenantId, ...data }, headers: { Authorization: `Bearer ${token}` } });

  const stamp = String(Date.now()).slice(-4);
  const numbers = [`71${stamp}`, `72${stamp}`];
  const extensions: { id: string; number: string }[] = [];
  let flowId = "";
  teardown = async () => {
    if (flowId) await call("DeleteFlow", { flowId });
    for (const e of extensions) await call("DeleteExtension", { extensionId: e.id });
  };
  for (const number of numbers) {
    const res = await call("CreateExtension", { number, displayName: `Flow e2e ${number}`, deviceType: "DEVICE_TYPE_SIP" });
    expect(res.status()).toBe(200);
    extensions.push({ id: ((await res.json()) as { extension: { extensionId: string } }).extension.extensionId, number });
  }
  const [a, b] = extensions as [{ id: string; number: string }, { id: string; number: string }];
  const config: FlowConfigWire = {
    openExtensionId: a.id,
    closedExtensionId: b.id,
    businessStartMinute: 540,
    businessEndMinute: 1020,
    prompt: "sound:demo-congrats",
    menu: { "1": a.id, "2": b.id },
    menuTimeoutSeconds: 7,
    noInputExtensionId: b.id,
    invalidExtensionId: a.id,
  };
  const did = `9${String(Date.now()).slice(-9)}`;
  const name = `Menu line ${stamp}`;
  const created = await call("CreateFlow", { number: did, name, config });
  expect(created.status(), await created.text()).toBe(200);
  flowId = ((await created.json()) as { flow: { flowId: string } }).flow.flowId;

  const versions = async () => {
    const res = await call("ListFlowVersions", { flowId });
    expect(res.status()).toBe(200);
    return (((await res.json()) as { versions?: { version: number; config?: FlowConfigWire; graph?: Graph }[] }).versions ?? []).toSorted((x, y) => x.version - y.version);
  };
  return { did, name, config, extensions: [a, b] as const, versions };
}

test("call flows: a flow with a menu republished unchanged has the same menu in v2", async ({ page, request }) => {
  user = seedUser(["Acme"]);
  const flow = await menuFlow(request, user);
  const [a, b] = flow.extensions;

  await signIn(page, user.email);
  await page.goto("/flows");
  const row = page.getByRole("table", { name: "Call flows of this tenant" }).getByRole("row", { name: new RegExp(flow.did) });
  await expect(row).toContainText("v1");
  await expect(row.getByRole("button", { name: "Publish…" })).toBeEnabled();
  await row.getByRole("button", { name: "Publish…" }).click();
  const dialog = page.getByRole("dialog", { name: `Publish ${flow.name}` });
  // The v1-written revision opens as the tree it converts to (design D5).
  const menu = step(dialog, "menu");
  await expect(menu.getByLabel("Prompt", { exact: true })).toHaveValue("sound:demo-congrats");
  await expect((await option(menu, "1")).getByLabel("Extension", { exact: true })).toHaveValue(a.number);
  await expect((await option(menu, "2")).getByLabel("Extension", { exact: true })).toHaveValue(b.number);
  const sent = page.waitForRequest("**/atsapbx.v1.PbxService/PublishFlow");
  await dialog.getByRole("button", { name: "Publish version" }).click();
  await expect(dialog).toBeHidden();
  await expect(row).toContainText("v2");
  // The console sends the graph and never the deprecated config.
  expect((await sent).postDataJSON()).not.toHaveProperty("config");

  const versions = await flow.versions();
  expect(versions.map((v) => v.version)).toEqual([1, 2]);
  expect(versions[0]!.config).toEqual(flow.config);
  expect(versions[0]!.graph).toBeDefined();
  // A v1-written revision republished unchanged equals its converted graph.
  expect(versions[1]!.graph).toEqual(versions[0]!.graph);
  expect(versions[1]!.config).toBeUndefined();
});

test("call flows: the server's refusal of a menu without a prompt shows in the dialog", async ({ page, request }) => {
  user = seedUser(["Acme"]);
  const flow = await menuFlow(request, user);
  const [, b] = flow.extensions;

  await signIn(page, user.email);
  await page.goto("/flows");
  const row = page.getByRole("table", { name: "Call flows of this tenant" }).getByRole("row", { name: new RegExp(flow.did) });
  await expect(row.getByRole("button", { name: "Publish…" })).toBeEnabled();
  await row.getByRole("button", { name: "Publish…" }).click();
  const dialog = page.getByRole("dialog", { name: `Publish ${flow.name}` });
  const menu = step(dialog, "menu");
  const prompt = menu.getByLabel("Prompt", { exact: true });
  await expect(prompt).toHaveValue("sound:demo-congrats");
  // The console does not check the prompt, so the request reaches the API
  // and the refusal is the server's, naming the node.
  await prompt.fill("");
  const refused = page.waitForResponse("**/atsapbx.v1.PbxService/PublishFlow");
  await dialog.getByRole("button", { name: "Publish version" }).click();
  expect((await refused).status()).toBe(400);

  const alert = dialog.getByRole("alert");
  await expect(alert).toContainText("Step menu");
  await expect(alert).not.toContainText("invalid input");
  await expect(prompt).toBeFocused();
  await expect(prompt).toHaveAttribute("aria-invalid", "true");
  await expect(dialog).toBeVisible();
  await expect(prompt).toHaveValue("");
  await expect((await option(menu, "2")).getByLabel("Extension", { exact: true })).toHaveValue(b.number);

  // Nothing was published.
  expect((await flow.versions()).map((v) => v.version)).toEqual([1]);
});

// pbx-ivr-flow-graph 3.4, "Republishing a multi-level flow keeps every
// level" (R): a two-level flow built in the tree editor (a menu whose *
// option enters a second menu with a flow destination and a # hang-up)
// reads back as that graph, and republished unchanged its v2 equals v1.
test("call flows: a two-level flow published in the tree editor reads back the same graph", async ({ page, request }) => {
  user = seedUser(["Acme"]);
  const seeded = await menuFlow(request, user);
  const [a] = seeded.extensions;
  const tenantId = user.tenants[0]!.id;
  const signedIn = await request.post("/atsapbx.v1.AuthService/SignIn", { data: { email: user.email, password: FIXTURE_PASSWORD } });
  const token = ((await signedIn.json()) as { access: { token: string } }).access.token;
  const call = (rpc: string, data: Record<string, unknown>) =>
    request.post(`/atsapbx.v1.PbxService/${rpc}`, { data: { tenantId, ...data }, headers: { Authorization: `Bearer ${token}` } });
  const seededTeardown = teardown;
  let builtId = "";
  teardown = async () => {
    if (builtId) await call("DeleteFlow", { flowId: builtId });
    await seededTeardown?.();
  };
  const seededId = ((await (await call("ListFlows", {})).json()) as { flows: { flowId: string; number: string }[] }).flows.find((f) => f.number === seeded.did)!.flowId;

  await signIn(page, user.email);
  await page.goto("/flows");
  await expect(page.getByRole("button", { name: "Add flow" })).toBeEnabled();
  await page.getByRole("button", { name: "Add flow" }).click();
  const add = page.getByRole("dialog", { name: "Add a call flow" });
  const did = `8${String(Date.now()).slice(-9)}`;
  const name = `Two level ${did.slice(-4)}`;
  await add.getByLabel("DID number").fill(did);
  await add.getByLabel("Name").fill(name);
  await branch(add, "Start").getByLabel("Then", { exact: true }).selectOption({ label: "Menu" });
  const main = steps(add).nth(0);
  await main.getByLabel("Prompt", { exact: true }).fill("sound:demo-congrats");
  await (await addOption(main, "1", "Extension")).getByLabel("Extension", { exact: true }).fill(a.number);
  await addOption(main, "*", "Menu");
  const sub = steps(add).nth(1);
  await sub.getByLabel("Prompt", { exact: true }).fill("sound:demo-thanks");
  await (await addOption(sub, "1", "Another call flow")).getByLabel("Call flow", { exact: true }).selectOption({ label: seeded.name });
  await addOption(sub, "#", "Hang up");
  const created = page.waitForResponse("**/atsapbx.v1.PbxService/CreateFlow");
  await add.getByRole("button", { name: "Create flow" }).click();
  const createdRes = await created;
  expect(createdRes.status(), await createdRes.text()).toBe(200);
  builtId = ((await createdRes.json()) as { flow: { flowId: string } }).flow.flowId;
  await expect(add).toBeHidden();

  const versions = async () => {
    const res = await call("ListFlowVersions", { flowId: builtId });
    expect(res.status()).toBe(200);
    return (((await res.json()) as { versions?: { version: number; graph?: Graph; config?: unknown }[] }).versions ?? []).toSorted((x, y) => x.version - y.version);
  };
  const [v1] = await versions();
  expect(v1!.config).toBeUndefined();
  expect(shapeOf(v1!.graph!)).toEqual({
    menu: "sound:demo-congrats",
    options: {
      "1": { extension: a.id },
      "*": { menu: "sound:demo-thanks", options: { "1": { flow: seededId }, "#": "hang up" } },
    },
  });

  // Republished unchanged from the tree editor, v2 equals v1.
  const row = page.getByRole("table", { name: "Call flows of this tenant" }).getByRole("row", { name: new RegExp(did) });
  await row.getByRole("button", { name: "Publish…" }).click();
  const publish = page.getByRole("dialog", { name: `Publish ${name}` });
  await publish.getByRole("button", { name: "Publish version" }).click();
  await expect(publish).toBeHidden();
  await expect(row).toContainText("v2");
  const all = await versions();
  expect(all.map((v) => v.version)).toEqual([1, 2]);
  expect(all[1]!.graph).toEqual(all[0]!.graph);
});

// console-review-fixes slice 2 gate (R6): pbx-core/call-flows "Call flows
// are offered to administrators only" — the administrator keeps the
// holiday controls, against the real API. ListHolidays is the evidence.
test("call flows: an administrator adds and removes a holiday", async ({ page, request }) => {
  user = seedUser(["Acme"]);
  const tenantId = user.tenants[0]!.id;
  const signedIn = await request.post("/atsapbx.v1.AuthService/SignIn", { data: { email: user.email, password: FIXTURE_PASSWORD } });
  expect(signedIn.status()).toBe(200);
  const token = ((await signedIn.json()) as { access: { token: string } }).access.token;
  const call = (rpc: string, data: Record<string, unknown>) =>
    request.post(`/atsapbx.v1.PbxService/${rpc}`, { data: { tenantId, ...data }, headers: { Authorization: `Bearer ${token}` } });
  const holidays = async () => {
    const res = await call("ListHolidays", {});
    expect(res.status()).toBe(200);
    return ((await res.json()) as { holidays?: { day: string; name: string }[] }).holidays ?? [];
  };
  const day = "2031-12-25";
  const name = `Rig holiday ${String(Date.now()).slice(-6)}`;
  teardown = async () => {
    if ((await holidays()).some((h) => h.day === day)) await call("DeleteHoliday", { day });
  };

  await signIn(page, user.email);
  await page.goto("/flows");
  const section = page.getByRole("region", { name: "Holidays" });
  await expect(section.getByText("No holidays.").or(section.getByRole("button", { name: "Add holiday" }))).toBeVisible();
  await section.getByLabel("Day").fill(day);
  await section.getByLabel("Name").fill(name);
  const added = page.waitForResponse("**/atsapbx.v1.PbxService/AddHoliday");
  await section.getByRole("button", { name: "Add holiday" }).click();
  expect((await added).status()).toBe(200);
  const row = section.getByRole("table", { name: "Holidays" }).getByRole("row", { name: new RegExp(day) });
  await expect(row).toContainText(name);
  expect(await holidays()).toEqual([{ day, name }]);

  const removed = page.waitForResponse("**/atsapbx.v1.PbxService/DeleteHoliday");
  await row.getByRole("button", { name: "Remove" }).click();
  expect((await removed).status()).toBe(200);
  await expect(row).toHaveCount(0);
  expect(await holidays()).toEqual([]);
});

// pbx-ivr-flow-graph 5.2 (design D7), scenario "Deleting a flow another
// flow enters": a flow another flow's active version hops to cannot be
// deleted; the console names the referring flow and the flow stays.
test("call flows: deleting a flow another flow enters is refused naming it", async ({ page, request }) => {
  user = seedUser(["Acme"]);
  const tenantId = user.tenants[0]!.id;
  const signedIn = await request.post("/atsapbx.v1.AuthService/SignIn", { data: { email: user.email, password: FIXTURE_PASSWORD } });
  expect(signedIn.status()).toBe(200);
  const token = ((await signedIn.json()) as { access: { token: string } }).access.token;
  const call = (rpc: string, data: Record<string, unknown>) =>
    request.post(`/atsapbx.v1.PbxService/${rpc}`, { data: { tenantId, ...data }, headers: { Authorization: `Bearer ${token}` } });

  const stamp = String(Date.now()).slice(-4);
  const ext = await call("CreateExtension", { number: `74${stamp}`, displayName: "Hop e2e", deviceType: "DEVICE_TYPE_SIP" });
  expect(ext.status()).toBe(200);
  const extensionId = ((await ext.json()) as { extension: { extensionId: string } }).extension.extensionId;
  const flowIds: string[] = [];
  teardown = async () => {
    // The referring flow first: the target cannot go while it is entered.
    for (const flowId of flowIds.toReversed()) await call("DeleteFlow", { flowId });
    await call("DeleteExtension", { extensionId });
  };
  const createFlow = async (name: string, did: string) => {
    const res = await call("CreateFlow", { number: did, name, config: { openExtensionId: extensionId } });
    expect(res.status(), await res.text()).toBe(200);
    const flowId = ((await res.json()) as { flow: { flowId: string } }).flow.flowId;
    flowIds.push(flowId);
    return flowId;
  };
  const targetName = `Hop target ${stamp}`;
  const referrerName = `Hop source ${stamp}`;
  const targetDid = `9${String(Date.now()).slice(-9)}`;
  const target = await createFlow(targetName, targetDid);
  const referrer = await createFlow(referrerName, `8${String(Date.now()).slice(-9)}`);
  const published = await call("PublishFlow", {
    flowId: referrer,
    graph: { entry: "hop", nodes: { hop: { goto: { destination: { kind: "flow", ref: target } } } } },
  });
  expect(published.status(), await published.text()).toBe(200);

  await signIn(page, user.email);
  await page.goto("/flows");
  const row = page.getByRole("table", { name: "Call flows of this tenant" }).getByRole("row", { name: new RegExp(targetDid) });
  await expect(row).toContainText(targetName);
  page.once("dialog", (d) => void d.accept());
  const refused = page.waitForResponse("**/atsapbx.v1.PbxService/DeleteFlow");
  await row.getByRole("button", { name: "Delete" }).click();
  expect((await refused).status()).toBe(400);
  await expect(page.getByText(`Call flow ${targetName} is still entered by the call flow ${referrerName}. Change that flow first, then delete it.`)).toBeVisible();
  await expect(row).toContainText(targetName);
  expect((await call("GetFlow", { flowId: target })).status()).toBe(200);
});

// pbx-voicemail 3.7 (coverage.md, "A menu option goes to a mailbox", R):
// an administrator publishes a menu option pointing to an extension's mailbox.
test("flows: publish an option to a mailbox", async ({ page, request }) => {
  user = seedUser(["Acme"]);
  const flow = await menuFlow(request, user);
  const [a] = flow.extensions;
  const tenantId = user.tenants[0]!.id;
  const signedIn = await request.post("/atsapbx.v1.AuthService/SignIn", { data: { email: user.email, password: FIXTURE_PASSWORD } });
  const token = ((await signedIn.json()) as { access: { token: string } }).access.token;
  const call = (rpc: string, data: Record<string, unknown>) =>
    request.post(`/atsapbx.v1.PbxService/${rpc}`, { data: { tenantId, ...data }, headers: { Authorization: `Bearer ${token}` } });
  const mbRes = await call("ListMailboxes", { limit: 200 });
  expect(mbRes.status()).toBe(200);
  const mailboxes = ((await mbRes.json()) as { mailboxes?: { mailboxId: string; extensionId: string; extensionNumber: string }[] }).mailboxes ?? [];
  const targetMailbox = mailboxes.find((m) => m.extensionId === a.id);
  expect(targetMailbox).toBeDefined();

  await signIn(page, user.email);
  await page.goto("/flows");
  const row = page.getByRole("table", { name: "Call flows of this tenant" }).getByRole("row", { name: new RegExp(flow.did) });
  await expect(row.getByRole("button", { name: "Publish…" })).toBeEnabled();
  await row.getByRole("button", { name: "Publish…" }).click();
  const dialog = page.getByRole("dialog", { name: `Publish ${flow.name}` });
  const menu = step(dialog, "menu");
  const opt = await addOption(menu, "9", "Voicemail");
  await opt.getByLabel("Mailbox", { exact: true }).selectOption(targetMailbox!.mailboxId);
  const published = page.waitForResponse("**/atsapbx.v1.PbxService/PublishFlow");
  await dialog.getByRole("button", { name: "Publish version" }).click();
  const res = await published;
  expect(res.status(), await res.text()).toBe(200);
  await expect(dialog).toBeHidden();

  const versions = await flow.versions();
  const v2 = versions.find((v) => v.version === 2);
  expect(v2?.graph).toBeDefined();
  const gotoNode = Object.values(v2!.graph!.nodes).find(
    (n) => (n.goto as { destination?: { kind?: string } } | undefined)?.destination?.kind === "voicemail",
  );
  expect(gotoNode).toBeDefined();
  const ref = (gotoNode!.goto as { destination: { ref: string } }).destination.ref;
  expect(JSON.parse(ref)).toEqual({ mailbox_id: targetMailbox!.mailboxId });
});
