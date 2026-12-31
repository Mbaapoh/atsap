import type { APIRequestContext } from "@playwright/test";
import { expect, test } from "./support/test";
import { engineAuthFingerprint, FIXTURE_PASSWORD, rigAvailable, seedUser, signIn, trunkEndpointId, type RigUser } from "./support/rig";

// console-admin-screens: HLD-18 A4 (trunks, routes, inbound, emergency)
// against the real API on the dev rig.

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

export async function api(request: APIRequestContext, token: string, procedure: string, data: unknown) {
  const res = await request.post(`/atsapbx.v1.PbxService/${procedure}`, { data, headers: { Authorization: `Bearer ${token}` } });
  return { status: res.status(), body: (await res.json().catch(() => ({}))) as Record<string, any> };
}

export async function cleanTelephony(request: APIRequestContext, token: string, tenantId: string) {
  const routes = await api(request, token, "ListRoutes", { tenantId });
  for (const r of routes.body.routes ?? []) await api(request, token, "DeleteRoute", { tenantId, routeId: r.routeId });
  const trunks = await api(request, token, "ListTrunks", { tenantId });
  for (const t of trunks.body.trunks ?? []) await api(request, token, "DeleteTrunk", { tenantId, trunkId: t.trunkId });
}

test("A4: add, edit (secret kept) and delete a trunk, with its routes", async ({ page, request }) => {
  user = seedUser(["Acme"]);
  const tenantId = user.tenants[0]!.id;
  const token = ((await (await request.post("/atsapbx.v1.AuthService/SignIn", { data: { email: user.email, password: FIXTURE_PASSWORD } })).json()) as { access: { token: string } }).access.token;
  teardown = () => cleanTelephony(request, token, tenantId);
  const secret = `trunk-secret-${Date.now()}`;

  await signIn(page, user.email);
  await page.goto("/trunks");
  await page.getByRole("button", { name: "Add trunk" }).click();
  const dialog = page.getByRole("dialog", { name: "Add a trunk" });
  await dialog.getByLabel("Name", { exact: true }).fill("Carrier e2e");
  await dialog.getByLabel("Host").fill("198.51.100.20");
  await dialog.getByLabel("Channel limit").fill("4");
  await dialog.getByLabel("Username (optional)").fill("acct-e2e");
  await dialog.getByLabel("Secret (optional)").fill(secret);
  await dialog.getByRole("button", { name: "Add trunk" }).click();
  const row = page.getByRole("table", { name: "Trunks of this tenant" }).getByRole("row", { name: /Carrier e2e/ });
  await expect(row).toContainText("Username and secret");
  expect(await page.content()).not.toContain(secret);

  const trunkId = (await api(request, token, "ListTrunks", { tenantId })).body.trunks[0].trunkId as string;
  const endpoint = trunkEndpointId(trunkId);
  const stored = engineAuthFingerprint(endpoint);
  expect(stored).not.toBe("");

  // Edit with the secret left empty: the engine's credential is unchanged.
  await page.getByRole("button", { name: "Actions for trunk Carrier e2e" }).click();
  await page.getByRole("menuitem", { name: "Edit…" }).click();
  await page.getByRole("dialog").getByLabel("Channel limit").fill("6");
  await page.getByRole("dialog").getByRole("button", { name: "Save changes" }).click();
  await expect(row).toContainText("6");
  expect(engineAuthFingerprint(endpoint)).toBe(stored);

  // A route on it, then delete the trunk: route and engine state go.
  expect((await api(request, token, "CreateRoute", { tenantId, prefixPattern: "+237", trunkId, priority: 1 })).status).toBe(200);
  await page.getByRole("button", { name: "Actions for trunk Carrier e2e" }).click();
  await page.getByRole("menuitem", { name: "Delete trunk…" }).click();
  await page.getByRole("dialog").getByRole("button", { name: "Delete trunk" }).click();
  await expect(page.getByText("Trunk Carrier e2e deleted.")).toBeVisible();
  expect((await api(request, token, "ListRoutes", { tenantId })).body.routes ?? []).toEqual([]);
  expect(engineAuthFingerprint(endpoint)).toBe("");
});

// pbx-trunk-health-probing task 3.1: a trunk added in the console shows,
// within seconds and without a reload, what the platform's check of its
// carrier found — against real peers: the engine itself (it answers SIP
// on its compose name) and a name that cannot exist (RFC 6761 .invalid).
test("A4: a trunk's health is what its carrier says, with why and when", async ({ page, request }) => {
  user = seedUser(["Acme"]);
  const tenantId = user.tenants[0]!.id;
  const token = ((await (await request.post("/atsapbx.v1.AuthService/SignIn", { data: { email: user.email, password: FIXTURE_PASSWORD } })).json()) as { access: { token: string } }).access.token;
  teardown = () => cleanTelephony(request, token, tenantId);

  await signIn(page, user.email);
  await page.goto("/trunks");
  const add = async (name: string, host: string) => {
    await page.getByRole("button", { name: "Add trunk" }).click();
    const dialog = page.getByRole("dialog", { name: "Add a trunk" });
    await dialog.getByLabel("Name", { exact: true }).fill(name);
    await dialog.getByLabel("Host").fill(host);
    await dialog.getByLabel("Channel limit").fill("2");
    await dialog.getByRole("button", { name: "Add trunk" }).click();
    await expect(page.getByText(`Trunk ${name} added.`)).toBeVisible();
  };
  const table = page.getByRole("table", { name: "Trunks of this tenant" });

  await add("The engine", "asterisk");
  await add("A typo", "no-such-carrier.invalid");
  await expect(table.getByRole("row", { name: /The engine/ })).toContainText(/Healthy\s*Answering · checked /, { timeout: 15_000 });
  await expect(table.getByRole("row", { name: /A typo/ })).toContainText(/Unhealthy\s*Host not found · checked /, { timeout: 15_000 });
});

// pbx-carrier-addresses (D-76), against the real API: a carrier's
// published ranges are stored and shown; localhost is refused at its field
// before anything is sent, and by the server if sent anyway.
test("A4: a carrier's inbound signalling ranges; a host that cannot be a carrier", async ({ page, request }) => {
  user = seedUser(["Acme"]);
  const tenantId = user.tenants[0]!.id;
  const token = ((await (await request.post("/atsapbx.v1.AuthService/SignIn", { data: { email: user.email, password: FIXTURE_PASSWORD } })).json()) as { access: { token: string } }).access.token;
  teardown = () => cleanTelephony(request, token, tenantId);

  await signIn(page, user.email);
  await page.goto("/trunks");
  await page.getByRole("button", { name: "Add trunk" }).click();
  const dialog = page.getByRole("dialog", { name: "Add a trunk" });
  await dialog.getByLabel("Name", { exact: true }).fill("Published ranges");
  await dialog.getByLabel("Host").fill("localhost");
  await dialog.getByLabel("Channel limit").fill("2");
  await dialog.getByLabel("Inbound signalling addresses (optional)").fill("203.0.113.0/28\n198.51.100.9");
  await dialog.getByRole("button", { name: "Add trunk" }).click();
  await expect(dialog.getByLabel("Host")).toHaveAccessibleDescription(/cannot be a carrier/);

  await dialog.getByLabel("Host").fill("sip.ranges.example");
  await dialog.getByRole("button", { name: "Add trunk" }).click();
  await expect(page.getByText("Trunk Published ranges added.")).toBeVisible();
  const row = page.getByRole("table", { name: "Trunks of this tenant" }).getByRole("row", { name: /Published ranges/ });
  await expect(row).toContainText("Also from 198.51.100.9, 203.0.113.0/28");

  const listed = await api(request, token, "ListTrunks", { tenantId });
  expect(listed.body.trunks[0].inboundAddresses).toEqual(["198.51.100.9", "203.0.113.0/28"]);
  const refused = await api(request, token, "CreateTrunk", { tenantId, name: "Loop", host: "127.0.0.1", channelLimit: 1 });
  expect(refused.status).toBe(400);
  expect(JSON.stringify(refused.body)).toContain("cannot be a carrier");
});

test("A4: add, replace and delete outbound routes", async ({ page, request }) => {
  user = seedUser(["Acme"]);
  const tenantId = user.tenants[0]!.id;
  const token = ((await (await request.post("/atsapbx.v1.AuthService/SignIn", { data: { email: user.email, password: FIXTURE_PASSWORD } })).json()) as { access: { token: string } }).access.token;
  teardown = () => cleanTelephony(request, token, tenantId);
  for (const name of ["Carrier R1", "Carrier R2"]) {
    expect((await api(request, token, "CreateTrunk", { tenantId, name, host: "198.51.100.30", channelLimit: 2 })).status).toBe(200);
  }
  const trunkIds = Object.fromEntries(((await api(request, token, "ListTrunks", { tenantId })).body.trunks as { name: string; trunkId: string }[]).map((t) => [t.name, t.trunkId]));
  const listed = async () =>
    (((await api(request, token, "ListRoutes", { tenantId })).body.routes ?? []) as Record<string, unknown>[])
      .map((r) => ({ prefix: r.prefixPattern, trunk: r.trunkId, cost: r.costPerMinuteMicros ?? "0", priority: r.priority ?? 0 }))
      .toSorted((a, b) => String(a.prefix).localeCompare(String(b.prefix)));

  await signIn(page, user.email);
  await page.goto("/trunks");
  const table = page.getByRole("table", { name: "Outbound routes of this tenant" });
  for (const [prefix, cost] of [["+237", "0.015"], ["+2376", ""]] as const) {
    await page.getByRole("button", { name: "Add route" }).click();
    const dialog = page.getByRole("dialog", { name: "Add an outbound route" });
    await dialog.getByLabel("Prefix").fill(prefix);
    await dialog.getByLabel("Cost per minute (optional)").fill(cost);
    if (prefix === "+2376") await expect(dialog.getByText(/overlaps \+237 \(Carrier R1\)/)).toBeVisible();
    await dialog.getByRole("button", { name: "Add route" }).click();
    await expect(page.getByText(`Route ${prefix} added.`)).toBeVisible();
  }
  await expect(table.getByRole("row", { name: /\+237 Carrier R1/ })).toContainText("0.015");
  expect(await listed()).toEqual([
    { prefix: "+237", trunk: trunkIds["Carrier R1"], cost: "15000", priority: 0 },
    { prefix: "+2376", trunk: trunkIds["Carrier R1"], cost: "0", priority: 0 },
  ]);

  // Replace +2376 onto the second carrier: new route first, then the old one goes.
  await page.getByRole("button", { name: "Actions for route +2376" }).click();
  await page.getByRole("menuitem", { name: "Replace…" }).click();
  await page.getByRole("dialog").getByLabel("Trunk").selectOption({ label: "Carrier R2" });
  await page.getByRole("dialog").getByLabel("Priority").fill("2");
  await page.getByRole("dialog").getByRole("button", { name: "Continue", exact: true }).click();
  await page.getByRole("dialog", { name: "Replace route +2376?" }).getByRole("button", { name: "Replace route" }).click();
  await expect(page.getByText("Route +2376 replaced.")).toBeVisible();
  await expect(table.getByRole("row", { name: /\+2376 Carrier R2/ })).toBeVisible();
  expect(await listed()).toEqual([
    { prefix: "+237", trunk: trunkIds["Carrier R1"], cost: "15000", priority: 0 },
    { prefix: "+2376", trunk: trunkIds["Carrier R2"], cost: "0", priority: 2 },
  ]);

  await page.getByRole("button", { name: "Actions for route +237", exact: true }).click();
  await page.getByRole("menuitem", { name: "Delete route…" }).click();
  await page.getByRole("dialog").getByRole("button", { name: "Delete route" }).click();
  await expect(page.getByText("Route +237 deleted.")).toBeVisible();
  expect((await listed()).map((r) => r.prefix)).toEqual(["+2376"]);
});

test("A4: assign an inbound number to an extension and remove it", async ({ page, request }) => {
  user = seedUser(["Acme"]);
  const tenantId = user.tenants[0]!.id;
  const token = ((await (await request.post("/atsapbx.v1.AuthService/SignIn", { data: { email: user.email, password: FIXTURE_PASSWORD } })).json()) as { access: { token: string } }).access.token;
  const number = `77${String(Date.now()).slice(-4)}`;
  const created = await api(request, token, "CreateExtension", { tenantId, number, displayName: "Inbound e2e", deviceType: "DEVICE_TYPE_SIP" });
  expect(created, JSON.stringify(created.body)).toMatchObject({ status: 200 });
  const extensionId = created.body.extension.extensionId as string;
  teardown = async () => {
    for (const n of (await api(request, token, "ListInboundNumbers", { tenantId })).body.numbers ?? []) {
      await api(request, token, "DeleteInboundNumber", { tenantId, inboundNumberId: n.inboundNumberId });
    }
    await api(request, token, "DeleteExtension", { tenantId, extensionId });
  };
  const did = `+237699${String(Date.now()).slice(-6)}`;

  await signIn(page, user.email);
  await page.goto("/trunks");
  await page.getByRole("button", { name: "Assign number" }).click();
  const dialog = page.getByRole("dialog", { name: "Assign an inbound number" });
  await dialog.getByLabel("Number").fill(did);
  await dialog.getByLabel("Rings extension").selectOption({ label: `${number} · Inbound e2e` });
  await dialog.getByRole("button", { name: "Assign number" }).click();
  await expect(page.getByText(`${did} now rings ${number} · Inbound e2e.`)).toBeVisible();

  // Stored as digits; the leading + is not significant.
  const stored = did.slice(1);
  const table = page.getByRole("table", { name: "Inbound numbers of this tenant" });
  await expect(table.getByRole("row", { name: new RegExp(`${stored} ${number} · Inbound e2e`) })).toBeVisible();
  expect((await api(request, token, "ListInboundNumbers", { tenantId })).body.numbers).toEqual([expect.objectContaining({ number: stored, extensionId })]);

  // The same number again, written without +, is the same number.
  await page.getByRole("button", { name: "Assign number" }).click();
  await dialog.getByLabel("Number").fill(stored);
  await dialog.getByRole("button", { name: "Assign number" }).click();
  // Named on the Number field (flow-number-refusal): the number is held by an inbound number.
  await expect(dialog.getByLabel("Number")).toHaveAttribute("aria-invalid", "true");
  await expect(dialog.getByText("That number is already used by an inbound number.")).toBeVisible();
  await dialog.getByRole("button", { name: "Cancel" }).click();

  await page.getByRole("button", { name: `Actions for number ${stored}` }).click();
  await page.getByRole("menuitem", { name: "Remove number…" }).click();
  await expect(page.getByRole("dialog")).toContainText(`stop ringing extension ${number} · Inbound e2e`);
  await page.getByRole("dialog").getByRole("button", { name: "Remove number" }).click();
  await expect(page.getByText(`${stored} removed.`)).toBeVisible();
  expect((await api(request, token, "ListInboundNumbers", { tenantId })).body.numbers ?? []).toEqual([]);
});

test("A4: emergency — no country is told, a country's numbers are built in, own numbers come and go", async ({ page, request }) => {
  user = seedUser(["Acme"]);
  const tenantId = user.tenants[0]!.id;
  const token = ((await (await request.post("/atsapbx.v1.AuthService/SignIn", { data: { email: user.email, password: FIXTURE_PASSWORD } })).json()) as { access: { token: string } }).access.token;
  const effective = async () =>
    (((await api(request, token, "GetEmergencyProfile", { tenantId })).body.numbers ?? []) as { number: string; builtIn?: boolean }[])
      .map((n) => `${n.number}${n.builtIn ? "*" : ""}`)
      .toSorted();

  await signIn(page, user.email);
  await page.goto("/trunks");
  const section = page.getByRole("region", { name: "Emergency numbers", exact: true });
  await expect(section.getByText("No emergency country is set")).toBeVisible();

  await section.getByRole("button", { name: "Set country" }).click();
  await page.getByRole("dialog").getByLabel("Country code").fill("cm");
  await page.getByRole("dialog").getByRole("button", { name: "Save country" }).click();
  await expect(page.getByText("Emergency country set to CM.")).toBeVisible();
  await expect(section).toContainText("Country: CM.");
  const table = section.getByRole("table", { name: "Effective emergency numbers of this tenant" });
  for (const n of ["112", "117"]) {
    await expect(table.getByRole("row", { name: new RegExp(`^${n} Built in`) })).toBeVisible();
    await expect(section.getByRole("button", { name: `Actions for emergency number ${n}` })).toHaveCount(0);
  }

  // A built-in number cannot be added again; the tenant's own can.
  await section.getByRole("button", { name: "Add number" }).click();
  const dialog = page.getByRole("dialog", { name: "Add an emergency number" });
  await dialog.getByLabel("Number").fill("117");
  await dialog.getByRole("button", { name: "Add number" }).click();
  await expect(dialog.getByText("This number is already a built-in emergency number.")).toBeVisible();
  await dialog.getByLabel("Number").fill("1500");
  await dialog.getByRole("button", { name: "Add number" }).click();
  await expect(table.getByRole("row", { name: /^1500 Added by this tenant/ })).toBeVisible();
  expect(await effective()).toContain("1500");

  // The server refuses to delete a built-in number even when asked directly.
  expect((await api(request, token, "DeleteEmergencyNumber", { tenantId, number: "117" })).status).toBe(400);

  await section.getByRole("button", { name: "Actions for emergency number 1500" }).click();
  await page.getByRole("menuitem", { name: "Remove…" }).click();
  await page.getByRole("dialog").getByRole("button", { name: "Remove number" }).click();
  await expect(page.getByText("Emergency number 1500 removed.")).toBeVisible();
  expect(await effective()).not.toContain("1500");
  expect(await effective()).toEqual(expect.arrayContaining(["112*", "117*"]));
});
