import type { APIRequestContext } from "@playwright/test";
import { expect, test } from "./support/test";
import { FIXTURE_PASSWORD, rigAvailable, seedUser, signIn, type RigUser } from "./support/rig";

// console-review-fixes slice 1 (R5) against the real API on the rig:
// pbx-core/call-flows "Republishing without edits keeps the menu" and
// "A refused publish is visible in the dialog". The flow and its two
// extensions are made through the API; the republish and the refusal go
// through the console; ListFlowVersions is the evidence.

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
    return (((await res.json()) as { versions?: { version: number; config?: FlowConfigWire }[] }).versions ?? []).toSorted((x, y) => x.version - y.version);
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
  // The extension directory has loaded, so the menu shows as numbers.
  await expect(row).toContainText(a.number);
  await row.getByRole("button", { name: "Publish…" }).click();
  const dialog = page.getByRole("dialog", { name: `Publish ${flow.name}` });
  await expect(dialog.getByLabel("Menu (digit=extension, comma-separated)")).toHaveValue(`1=${a.number}, 2=${b.number}`);
  await dialog.getByRole("button", { name: "Publish version" }).click();
  await expect(dialog).toBeHidden();
  await expect(row).toContainText("v2");

  const versions = await flow.versions();
  expect(versions.map((v) => v.version)).toEqual([1, 2]);
  expect(versions[0]!.config).toEqual(flow.config);
  expect(versions[1]!.config).toEqual(versions[0]!.config);
});

test("call flows: the server's refusal of a menu without a prompt shows in the dialog", async ({ page, request }) => {
  user = seedUser(["Acme"]);
  const flow = await menuFlow(request, user);
  const [a, b] = flow.extensions;

  await signIn(page, user.email);
  await page.goto("/flows");
  const row = page.getByRole("table", { name: "Call flows of this tenant" }).getByRole("row", { name: new RegExp(flow.did) });
  await expect(row).toContainText(a.number);
  await row.getByRole("button", { name: "Publish…" }).click();
  const dialog = page.getByRole("dialog", { name: `Publish ${flow.name}` });
  const menu = dialog.getByLabel("Menu (digit=extension, comma-separated)");
  await expect(menu).toHaveValue(`1=${a.number}, 2=${b.number}`);
  // The console does not check the prompt, so the request reaches the API
  // and the refusal is the server's.
  await dialog.getByLabel("Prompt").fill("");
  const refused = page.waitForResponse("**/atsapbx.v1.PbxService/PublishFlow");
  await dialog.getByRole("button", { name: "Publish version" }).click();
  expect((await refused).status()).toBe(400);

  const alert = dialog.getByRole("alert");
  await expect(alert).toContainText("Some details are not valid. Check them and try again.");
  await expect(alert).toBeFocused();
  await expect(dialog).toBeVisible();
  await expect(dialog.getByLabel("Prompt")).toHaveValue("");
  await expect(menu).toHaveValue(`1=${a.number}, 2=${b.number}`);

  // Nothing was published.
  expect((await flow.versions()).map((v) => v.version)).toEqual([1]);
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
