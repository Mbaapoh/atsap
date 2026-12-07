import { expect, test, type APIRequestContext } from "@playwright/test";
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
