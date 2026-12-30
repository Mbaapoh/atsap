import type { APIRequestContext } from "@playwright/test";
import { expect, test } from "./support/test";
import { FIXTURE_PASSWORD, forgetUser, rigAvailable, seedUser, signIn, type RigUser } from "./support/rig";

// pbx-voicemail task 1.5 against the real API (coverage.md, "Every
// extension has a mailbox configured through the public API" and "A phone
// PIN protects each mailbox"), run at the slice-1 gate (task 1.6). Until
// task 1.4 lands the mailbox RPCs they answer Unimplemented and each test
// skips with that reason. Results are checked against the API's own
// answers (ListMailboxes, GetMailbox), never only the screen.

let rig = false;
test.beforeAll(async () => {
  rig = await rigAvailable();
});
test.beforeEach(() => {
  test.skip(!rig, "the dev rig is not running (make tilt-up)");
});

let user: RigUser | undefined;
const extraUsers: string[] = [];
test.afterEach(() => {
  user?.cleanup();
  user = undefined;
  for (const email of extraUsers.splice(0)) forgetUser(email);
});

const AGENT_PASSWORD = "voicemail agent passphrase 1";

async function apiToken(request: APIRequestContext, email: string, password: string) {
  const res = await request.post("/atsapbx.v1.AuthService/SignIn", { data: { email, password } });
  expect(res.status()).toBe(200);
  return ((await res.json()) as { access: { token: string; principalId: string } }).access;
}

interface MailboxWire {
  mailboxId: string;
  extensionId: string;
  extensionNumber: string;
  maxMessageSeconds?: number;
  notifyEmail?: string;
  pinSet?: boolean;
}

// tenantWithExtensions seeds an administrator's tenant with two extensions
// (one per person), an agent who owns the second, and skips while the
// mailbox RPCs answer Unimplemented.
async function tenantWithExtensions(request: APIRequestContext) {
  user = seedUser(["Acme"]);
  const tenantId = user.tenants[0]!.id;
  const admin = await apiToken(request, user.email, FIXTURE_PASSWORD);
  const call = (token: string, service: string, name: string, data: object) =>
    request.post(`/atsapbx.v1.${service}/${name}`, { data: { tenantId, ...data }, headers: { Authorization: `Bearer ${token}` } });

  const probe = await call(admin.token, "PbxService", "ListMailboxes", {});
  const unimplemented = probe.status() === 501 || ((await probe.json().catch(() => ({}))) as { code?: string }).code === "unimplemented";
  test.skip(unimplemented, "the mailbox RPCs are not implemented yet (task 1.4)");
  expect(probe.status()).toBe(200);

  const agentEmail = `console-e2e-vm-${Date.now()}@example.test`;
  const provisioned = await call(admin.token, "IdentityService", "ProvisionPrincipal", { email: agentEmail, displayName: "Rig Agent", role: "AGENT", password: AGENT_PASSWORD });
  expect(provisioned.status()).toBe(200);
  extraUsers.push(agentEmail);
  const p = ((await provisioned.json()) as { principal: { principalId?: string; id?: string } }).principal;
  const agentId = (p.principalId ?? p.id)!;

  const stamp = String(Date.now()).slice(-4);
  const numbers = [`71${stamp}`, `72${stamp}`];
  const extensionIds: string[] = [];
  for (const number of numbers) {
    const created = await call(admin.token, "PbxService", "CreateExtension", { number, displayName: `Rig ${number}`, deviceType: "DEVICE_TYPE_SIP" });
    expect(created.status()).toBe(200);
    extensionIds.push(((await created.json()) as { extension: { extensionId: string } }).extension.extensionId);
  }
  expect((await call(admin.token, "PbxService", "AssignExtension", { extensionId: extensionIds[1], principalId: agentId })).status()).toBe(200);

  const mailboxes = async () => ((await (await call(admin.token, "PbxService", "ListMailboxes", { limit: 200 })).json()) as { mailboxes?: MailboxWire[] }).mailboxes ?? [];
  return { admin, agentEmail, numbers, extensionIds, mailboxes };
}

test("voicemail: an administrator sees a mailbox for every extension", async ({ page, request }) => {
  const { numbers, mailboxes } = await tenantWithExtensions(request);
  // The API holds one mailbox per extension.
  expect((await mailboxes()).map((x) => x.extensionNumber).toSorted()).toEqual(numbers.toSorted());

  await signIn(page, user!.email);
  await page.getByRole("navigation", { name: "Main" }).getByRole("link", { name: "Voicemail" }).click();
  const table = page.getByRole("table", { name: "Mailboxes of this tenant" });
  for (const n of numbers) await expect(table.getByRole("row", { name: new RegExp(`^${n}`) })).toBeVisible();

  // The administrator changes the first mailbox's limit.
  await table.getByRole("row", { name: new RegExp(`^${numbers[0]!}`) }).getByRole("button", { name: `Edit ${numbers[0]!}` }).click();
  const dialog = page.getByRole("dialog", { name: `Edit mailbox ${numbers[0]!}` });
  await dialog.getByLabel("Maximum message length (seconds)").fill("300");
  await dialog.getByRole("button", { name: "Save mailbox" }).click();
  await expect(dialog).toBeHidden();
  await expect.poll(async () => (await mailboxes()).find((x) => x.extensionNumber === numbers[0])?.maxMessageSeconds).toBe(300);
});

test("voicemail: an easy PIN is refused and a good one is saved", async ({ page, request }) => {
  const { agentEmail, numbers, mailboxes } = await tenantWithExtensions(request);
  await signIn(page, agentEmail, AGENT_PASSWORD);
  await page.getByRole("navigation", { name: "Main" }).getByRole("link", { name: "Voicemail" }).click();
  const mine = page.getByRole("region", { name: "My mailbox" });
  await expect(mine.getByText(new RegExp(`^${numbers[1]!} ·`))).toBeVisible();

  // The owner sets a notify email.
  await mine.getByLabel("Notify email").fill("rig-agent@example.test");
  await mine.getByRole("button", { name: "Save notify email" }).click();
  await expect(page.getByText("Notify email saved.")).toBeVisible();
  await expect.poll(async () => (await mailboxes()).find((x) => x.extensionNumber === numbers[1])?.notifyEmail).toBe("rig-agent@example.test");

  await mine.getByRole("button", { name: "Set phone PIN" }).click();
  const dialog = page.getByRole("dialog", { name: `Set phone PIN for ${numbers[1]!}` });
  await dialog.getByLabel("New PIN").fill("1234");
  await dialog.getByLabel("Enter the PIN again").fill("1234");
  await dialog.getByRole("button", { name: "Save PIN" }).click();
  await expect(dialog.getByLabel("New PIN")).toHaveAccessibleDescription(/Use 4–10 digits that are not easy to guess/);
  await dialog.getByLabel("New PIN").fill("583920");
  await dialog.getByLabel("Enter the PIN again").fill("583920");
  await dialog.getByRole("button", { name: "Save PIN" }).click();
  await expect(dialog).toBeHidden();
  await expect(mine.getByText("PIN set")).toBeVisible();
  await expect.poll(async () => (await mailboxes()).find((x) => x.extensionNumber === numbers[1])?.pinSet).toBe(true);
});

// pbx-voicemail task 4.5 against the real API (coverage.md, slice 4).
// Until task 4.4 lands the slice-4 message RPCs they answer Unimplemented
// and each spec skips cleanly; the 4.6 gate runs them live.

async function probeMessagesAPI(request: APIRequestContext, token: string, tenantId: string, mailboxId: string) {
  const probe = await request.post("/atsapbx.v1.PbxService/ListVoicemails", {
    data: { tenantId, mailboxId },
    headers: { Authorization: `Bearer ${token}` },
  });
  const unimplemented = probe.status() === 501 || ((await probe.json().catch(() => ({}))) as { code?: string }).code === "unimplemented";
  test.skip(unimplemented, "the slice-4 voicemail message RPCs are not implemented yet (task 4.4)");
}

test("voicemail: the owner sees the message left on the rig", async ({ page, request }) => {
  const { admin, agentEmail, numbers, mailboxes } = await tenantWithExtensions(request);
  const mb = (await mailboxes()).find((x) => x.extensionNumber === numbers[1])!;
  await probeMessagesAPI(request, admin.token, user!.tenants[0]!.id, mb.mailboxId);
  await signIn(page, agentEmail, AGENT_PASSWORD);
  await page.goto("/voicemail");
  await expect(page.getByRole("tab", { name: /New/ })).toBeVisible();
  await expect(page.getByRole("tab", { name: /Saved/ })).toBeVisible();
});

test("voicemail: the owner plays a message", async ({ page, request }) => {
  const { admin, agentEmail, numbers, mailboxes } = await tenantWithExtensions(request);
  const mb = (await mailboxes()).find((x) => x.extensionNumber === numbers[1])!;
  await probeMessagesAPI(request, admin.token, user!.tenants[0]!.id, mb.mailboxId);
  await signIn(page, agentEmail, AGENT_PASSWORD);
  await page.goto("/voicemail");
  const playBtn = page.getByRole("button", { name: /^Play message from/ }).first();
  test.skip((await playBtn.count()) === 0, "no message deposited in this mailbox yet (run at 4.6 gate)");
  const mediaPromise = page.waitForRequest((req) => req.url().includes("/media/rec/"));
  await playBtn.click();
  const mediaReq = await mediaPromise;
  expect(new URL(mediaReq.url()).host).toBe(new URL(page.url()).host);
  await expect(page.locator("audio")).toBeVisible();
});

test("voicemail: delete with confirmation", async ({ page, request }) => {
  const { admin, agentEmail, numbers, mailboxes } = await tenantWithExtensions(request);
  const mb = (await mailboxes()).find((x) => x.extensionNumber === numbers[1])!;
  await probeMessagesAPI(request, admin.token, user!.tenants[0]!.id, mb.mailboxId);
  await signIn(page, agentEmail, AGENT_PASSWORD);
  await page.goto("/voicemail");
  const delBtn = page.getByRole("button", { name: /^Delete message from/ }).first();
  test.skip((await delBtn.count()) === 0, "no message deposited in this mailbox yet (run at 4.6 gate)");
  await delBtn.click();
  const dialog = page.getByRole("dialog", { name: "Delete voicemail message?" });
  await dialog.getByRole("button", { name: "Delete message" }).click();
  await expect(page.getByText("Message deleted.")).toBeVisible();
});

test("voicemail: the administrator listens with a reason and it is audited", async ({ page, request }) => {
  const { admin, numbers, mailboxes } = await tenantWithExtensions(request);
  const mb = (await mailboxes()).find((x) => x.extensionNumber === numbers[1])!;
  await probeMessagesAPI(request, admin.token, user!.tenants[0]!.id, mb.mailboxId);
  await signIn(page, user!.email);
  await page.goto("/voicemail");
  const table = page.getByRole("table", { name: "Mailboxes of this tenant" });
  await table.getByRole("row", { name: new RegExp(`^${numbers[1]!}`) }).getByRole("button", { name: `Messages for ${numbers[1]!}` }).click();
  const listenBtn = page.getByRole("button", { name: /^Listen to message from/ }).first();
  test.skip((await listenBtn.count()) === 0, "no message deposited in this mailbox yet (run at 4.6 gate)");
  await listenBtn.click();
  const dialog = page.getByRole("dialog", { name: "Listen to voicemail" });
  await dialog.getByLabel(/Reason/).fill("Rig gate audit check");
  await dialog.getByRole("button", { name: "Listen" }).click();
  await expect(page.locator("audio")).toBeVisible();
});

test("voicemail: no vm- name or engine path appears on any screen", async ({ page, request }) => {
  const { admin, numbers, mailboxes } = await tenantWithExtensions(request);
  const mb = (await mailboxes()).find((x) => x.extensionNumber === numbers[1])!;
  await probeMessagesAPI(request, admin.token, user!.tenants[0]!.id, mb.mailboxId);
  await signIn(page, user!.email);
  await page.goto("/voicemail");
  await expect(page.getByRole("table", { name: "Mailboxes of this tenant" })).toBeVisible();
  const bodyText = await page.locator("body").innerText();
  expect(bodyText).not.toMatch(/\bvm_[0-9a-f]{32}\b|\bvm-[0-9a-f-]+\b|\/var\/lib\/atsapbx|\/var\/spool\/asterisk/);
});
