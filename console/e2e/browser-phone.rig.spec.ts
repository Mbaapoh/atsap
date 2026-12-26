import type { APIRequestContext, Page } from "@playwright/test";
import { expect, test } from "./support/test";
import { engineContacts, FIXTURE_PASSWORD, rigAvailable, seedUser, signIn, type RigUser } from "./support/rig";

// console-browser-phone: two real browsers register WEBRTC extensions over
// the rig's WebSocket transport and call each other. Audio is not measured
// here (UAT's job); the SIP sessions, the console states and the call
// record are the proof.

test.use({
  permissions: ["microphone"],
  launchOptions: { args: ["--use-fake-device-for-media-stream", "--use-fake-ui-for-media-stream"] },
});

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
  try {
    await teardown?.();
  } finally {
    teardown = undefined;
    user?.cleanup();
    user = undefined;
  }
});

async function apiToken(request: APIRequestContext, email: string): Promise<string> {
  const res = await request.post("/atsapbx.v1.AuthService/SignIn", { data: { email, password: FIXTURE_PASSWORD } });
  return ((await res.json()) as { access: { token: string } }).access.token;
}

// apiTokenIn signs a person with several memberships in and chooses the
// tenant: SignIn issues no access token until RefreshSession names one.
async function apiTokenIn(request: APIRequestContext, email: string, tenantId: string): Promise<string> {
  const signedIn = await request.post("/atsapbx.v1.AuthService/SignIn", { data: { email, password: FIXTURE_PASSWORD } });
  expect(signedIn.status()).toBe(200);
  const res = await request.post("/atsapbx.v1.AuthService/RefreshSession", { data: { tenantId } });
  expect(res.status()).toBe(200);
  return ((await res.json()) as { access: { token: string } }).access.token;
}

// deleteExtensions signs in afresh (the test's own token may belong to a
// session the test signed out) and fails loudly on any non-2xx, so a
// delete that never lands cannot leave projected endpoints behind.
async function deleteExtensions(request: APIRequestContext, email: string, tenantId: string, ids: string[]): Promise<void> {
  const token = await apiTokenIn(request, email, tenantId);
  for (const id of ids) {
    const res = await request.post("/atsapbx.v1.PbxService/DeleteExtension", { data: { tenantId, extensionId: id }, headers: { Authorization: `Bearer ${token}` } });
    expect(res.ok(), `DeleteExtension ${id}: ${res.status()} ${await res.text()}`).toBe(true);
  }
}

interface WebRTC {
  id: string;
  number: string;
  name: string;
  secret: string;
}

async function createWebRTC(request: APIRequestContext, token: string, tenantId: string, number: string, name: string): Promise<WebRTC> {
  const res = await request.post("/atsapbx.v1.PbxService/CreateExtension", {
    data: { tenantId, number, displayName: name, deviceType: "DEVICE_TYPE_WEBRTC" },
    headers: { Authorization: `Bearer ${token}` },
  });
  expect(res.status()).toBe(200);
  const body = (await res.json()) as { extension: { extensionId: string; number: string; displayName: string }; secret: string };
  return { id: body.extension.extensionId, number: body.extension.number, name: body.extension.displayName, secret: body.secret };
}

// endpointId is the engine endpoint id of an extension ("e_" + its UUID's
// hex), as pbx/domain derives it.
function endpointId(ext: WebRTC): string {
  return `e_${ext.id.replace(/-/g, "")}`;
}

async function connect(page: Page, email: string, ext: WebRTC) {
  await signIn(page, email);
  await registerOnPhonePage(page, ext);
}

async function registerOnPhonePage(page: Page, ext: WebRTC) {
  await page.goto("/phone");
  const select = page.getByLabel("WEBRTC extension");
  await expect(select.locator("option", { hasText: ext.number })).toHaveCount(1);
  await select.selectOption({ label: `${ext.number} · ${ext.name}` });
  await page.getByLabel("SIP password").fill(ext.secret);
  await page.getByRole("button", { name: "Connect" }).click();
  await expect(page.getByText(`Registered as ${ext.number}`)).toBeVisible({ timeout: 15_000 });
}

test("browser phone: two WEBRTC extensions register, call, answer and hang up", async ({ page, browser, request }) => {
  test.setTimeout(90_000);
  user = seedUser(["Acme"]);
  const tenantId = user.tenants[0]!.id;
  const token = await apiToken(request, user.email);
  const stamp = String(Date.now()).slice(-4);
  const a = await createWebRTC(request, token, tenantId, `81${stamp}`, "Browser A");
  const b = await createWebRTC(request, token, tenantId, `82${stamp}`, "Browser B");
  teardown = async () => {
    await deleteExtensions(request, user!.email, tenantId, [a.id, b.id]);
  };

  const contextB = await browser.newContext({ permissions: ["microphone"] });
  const pageB = await contextB.newPage();
  try {
    await connect(page, user.email, a);
    await connect(pageB, user.email, b);

    await page.getByLabel("Number to call").fill(b.number);
    await page.getByRole("button", { name: "Call", exact: true }).click();

    await expect(pageB.getByText(`Incoming call from ${a.number} · Browser A`)).toBeVisible({ timeout: 15_000 });
    await pageB.getByRole("button", { name: "Answer" }).click();

    await expect(page.getByText(`In call with ${b.number} · Browser B`)).toBeVisible({ timeout: 15_000 });
    await expect(pageB.getByText(`In call with ${a.number} · Browser A`)).toBeVisible({ timeout: 15_000 });

    await page.getByRole("button", { name: "Hang up" }).click();
    await expect(page.getByText("Call ended")).toBeVisible({ timeout: 10_000 });

    // The call is an ordinary extension call: the platform records it.
    await expect
      .poll(async () => {
        const res = await request.post("/atsapbx.v1.TelephonyService/ListCalls", {
          data: { tenantId, limit: 10 },
          headers: { Authorization: `Bearer ${token}` },
        });
        const calls = ((await res.json()) as { calls?: { direction: string; sourceNumber: string; destNumber: string }[] }).calls ?? [];
        return calls.some((c) => c.direction === "INTERNAL" && c.sourceNumber === a.number && c.destNumber === b.number);
      }, { timeout: 10_000 })
      .toBe(true);
  } finally {
    await contextB.close();
  }
});

// console-review-fixes 4.2 (R7, HLD-19 §6): the browser phone ends with the
// session or the tenant. The phone registers over the rig's WebSocket
// transport (SIP_WEBRTC_URL), never UDP 5070/5071. The engine's contact
// row is the proof: it exists while registered and is gone once the
// console unregisters. A contact that outlived the session would expire
// only after the registration interval, far beyond the poll below.

test("browser phone: signing out unregisters, and the engine holds no contact", async ({ page, request }) => {
  test.setTimeout(60_000);
  user = seedUser(["Acme"]);
  const tenantId = user.tenants[0]!.id;
  const token = await apiToken(request, user.email);
  const a = await createWebRTC(request, token, tenantId, `83${String(Date.now()).slice(-4)}`, "Browser A");
  teardown = async () => {
    await deleteExtensions(request, user!.email, tenantId, [a.id]);
  };

  await connect(page, user.email, a);
  await expect.poll(() => engineContacts(endpointId(a)).length, { timeout: 10_000 }).toBe(1);

  await page.getByRole("link", { name: "Account" }).first().click();
  await page.getByRole("button", { name: "Sign out" }).click();
  await expect(page.getByRole("heading", { level: 1, name: "Sign in" })).toBeVisible();

  await expect.poll(() => engineContacts(endpointId(a)), { timeout: 10_000 }).toEqual([]);
});

test("browser phone: switching tenant disconnects, and the engine holds no contact", async ({ page, request }) => {
  test.setTimeout(60_000);
  user = seedUser(["Acme", "Globex"]);
  const [acme, globex] = user.tenants;
  const token = await apiTokenIn(request, user.email, acme!.id);
  const a = await createWebRTC(request, token, acme!.id, `84${String(Date.now()).slice(-4)}`, "Acme phone");
  teardown = async () => {
    await deleteExtensions(request, user!.email, acme!.id, [a.id]);
  };

  // Two memberships: sign-in lands on the Tenant choice, not the overview.
  await page.goto("/sign-in");
  await page.getByLabel("Email").fill(user.email);
  await page.getByRole("button", { name: "Continue" }).click();
  await page.getByLabel("Password", { exact: true }).fill(FIXTURE_PASSWORD);
  await page.getByRole("button", { name: "Sign in" }).click();
  await expect(page.getByRole("heading", { level: 1, name: "Choose a tenant" })).toBeVisible();
  await page.getByRole("button", { name: new RegExp(acme!.name) }).click();
  await expect(page.locator(".tenant-indicator")).toContainText(acme!.name);

  await registerOnPhonePage(page, a);
  await expect.poll(() => engineContacts(endpointId(a)).length, { timeout: 10_000 }).toBe(1);

  await page.getByRole("link", { name: "Switch tenant" }).click();
  await page.getByRole("button", { name: new RegExp(globex!.name) }).click();
  await expect(page.locator(".tenant-indicator")).toContainText(globex!.name);

  await expect.poll(() => engineContacts(endpointId(a)), { timeout: 10_000 }).toEqual([]);

  // The next tenant's phone page offers nothing from the old one.
  await page.goto("/phone");
  await expect(page.getByRole("heading", { level: 1, name: "Browser phone" })).toBeVisible();
  await expect(page.getByText(`Registered as ${a.number}`)).toHaveCount(0);
  await expect(page.getByText("No WEBRTC extension yet")).toBeVisible();
  await expect(page.getByLabel("WEBRTC extension").locator("option", { hasText: a.number })).toHaveCount(0);
});

// softphone-call-presence (F-B): a call is visible and endable from every
// page, and a vanished page does not leave the far end up.

interface Pair {
  a: WebRTC;
  b: WebRTC;
  pageA: Page;
  pageB: Page;
  closeB: () => Promise<void>;
  closeA: () => Promise<void>;
}

// callPair registers two WEBRTC extensions in two contexts (A first, B on
// its own), A calls B, B answers and both show the call.
async function callPair(browser: import("@playwright/test").Browser, request: APIRequestContext, prefix: string): Promise<Pair> {
  user = seedUser(["Acme"]);
  const tenantId = user.tenants[0]!.id;
  const token = await apiToken(request, user.email);
  const stamp = String(Date.now()).slice(-4);
  const a = await createWebRTC(request, token, tenantId, `${prefix}1${stamp}`, "Browser A");
  const b = await createWebRTC(request, token, tenantId, `${prefix}2${stamp}`, "Browser B");
  teardown = async () => {
    await deleteExtensions(request, user!.email, tenantId, [a.id, b.id]);
  };
  const opts = { permissions: ["microphone" as const] };
  const contextA = await browser.newContext(opts);
  const contextB = await browser.newContext(opts);
  const pageA = await contextA.newPage();
  const pageB = await contextB.newPage();
  await connect(pageA, user.email, a);
  await connect(pageB, user.email, b);
  await pageA.getByLabel("Number to call").fill(b.number);
  await pageA.getByRole("button", { name: "Call", exact: true }).click();
  await expect(pageB.getByText(`Incoming call from ${a.number} · Browser A`)).toBeVisible({ timeout: 15_000 });
  await pageB.getByRole("button", { name: "Answer" }).click();
  await expect(pageA.getByText(`In call with ${b.number} · Browser B`)).toBeVisible({ timeout: 15_000 });
  await expect(pageB.getByText(`In call with ${a.number} · Browser A`)).toBeVisible({ timeout: 15_000 });
  return { a, b, pageA, pageB, closeA: () => contextA.close().catch(() => undefined), closeB: () => contextB.close().catch(() => undefined) };
}

test("softphone-call-presence: a call stays visible on another page and Hang up there ends it", async ({ browser, request }) => {
  test.setTimeout(90_000);
  const p = await callPair(browser, request, "85");
  try {
    // Client-side navigation: a full page load would end the call.
    await p.pageA.getByRole("link", { name: "Reports" }).first().click();
    await expect(p.pageA).toHaveURL(/\/reports/);
    const region = p.pageA.getByRole("region", { name: "Browser phone call" });
    await expect(region).toBeVisible();
    await expect(region).toContainText(p.b.number);
    await expect(region.getByRole("link", { name: "Return to call" })).toBeVisible();
    await expect(p.pageB.getByText(`In call with ${p.a.number} · Browser A`)).toBeVisible();

    await region.getByRole("button", { name: "Hang up" }).click();
    await expect(region).toHaveCount(0);
    await expect(p.pageB.getByText("Call ended")).toBeVisible({ timeout: 10_000 });
  } finally {
    await p.closeA();
    await p.closeB();
  }
});

test("softphone-call-presence: reload mid-call releases the far end in 3 s", async ({ browser, request }) => {
  test.setTimeout(90_000);
  const p = await callPair(browser, request, "86");
  try {
    await p.pageA.reload();
    await expect(p.pageB.getByText("Call ended")).toBeVisible({ timeout: 3_000 });
  } finally {
    await p.closeA();
    await p.closeB();
  }
});

test("softphone-call-presence: closing the page mid-call releases the far end promptly", async ({ browser, request }) => {
  test.setTimeout(90_000);
  const p = await callPair(browser, request, "87");
  try {
    await p.pageA.close({ runBeforeUnload: false });
    await expect(p.pageB.getByText("Call ended")).toBeVisible({ timeout: 3_000 });
  } finally {
    await p.closeA();
    await p.closeB();
  }
});

// @slow: about 35 s. The browser leg dies with no BYE (the renderer
// crashes, so no pagehide runs and the media stops); the engine's
// rtp_timeout (30 s, projected by the engine) is the only thing that can
// end the call. Run at change end with the whole rig tier.
test("softphone-call-presence: a browser that dies without a BYE is hung up by the engine within the media timeout @slow", async ({ browser, request }) => {
  test.slow();
  test.setTimeout(120_000);
  const p = await callPair(browser, request, "88");
  try {
    const started = Date.now();
    await p.pageA.goto("chrome://crash").catch(() => undefined);
    await expect(p.pageB.getByText("Call ended")).toBeVisible({ timeout: 45_000 });
    const seconds = (Date.now() - started) / 1000;
    console.log(`far end released ${seconds.toFixed(1)} s after the renderer crashed`);
    // Not a BYE (that would be under 3 s): the engine timeout did it.
    expect(seconds).toBeGreaterThan(5);
  } finally {
    await p.closeA();
    await p.closeB();
  }
});
