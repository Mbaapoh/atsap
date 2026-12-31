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
// Until task 4.4 lands the slice-4 message RPCs (and ATSAPBX_STORAGE_KEK is
// configured on the rig) ListVoicemails answers Unimplemented and each spec
// skips with that reason; once active, an empty mailbox fails rather than
// skipping, and results are verified against ListVoicemails and ListAudit.

interface MessageWire {
  messageId: string;
  mailboxId: string;
  folder?: string;
  callerNumber?: string;
  callerName?: string;
  durationMs?: number;
}

interface AuditRecordWire {
  action: string;
  actorId: string;
  resourceType: string;
  resourceId: string;
  afterStateJson?: string;
}

function escapeRegExp(s: string): string {
  return s.replace(/[.*+?^${}()|[\]\\]/g, "\\$&");
}

function formatCallerWire(m: MessageWire): string {
  if (m.callerName && m.callerNumber) return `${m.callerName} (${m.callerNumber})`;
  return m.callerName || m.callerNumber || "Unknown caller";
}

function formatDurationWire(ms = 0): string {
  const totalSec = Math.max(0, Math.round(ms / 1000));
  const mins = Math.floor(totalSec / 60);
  const secs = totalSec % 60;
  return `${String(mins)}:${String(secs).padStart(2, "0")}`;
}

async function probeMessagesAPI(request: APIRequestContext, token: string, tenantId: string, mailboxId: string) {
  const probe = await request.post("/atsapbx.v1.PbxService/ListVoicemails", {
    data: { tenantId, mailboxId },
    headers: { Authorization: `Bearer ${token}` },
  });
  const unimplemented = probe.status() === 501 || ((await probe.json().catch(() => ({}))) as { code?: string }).code === "unimplemented";
  test.skip(unimplemented, "the slice-4 voicemail message RPCs are not active yet (task 4.4 not landed or ATSAPBX_STORAGE_KEK unset)");
  expect(probe.status()).toBe(200);
}

async function listMessages(
  request: APIRequestContext,
  token: string,
  tenantId: string,
  mailboxId: string,
  folder?: "VOICEMAIL_FOLDER_NEW" | "VOICEMAIL_FOLDER_SAVED",
): Promise<MessageWire[]> {
  const res = await request.post("/atsapbx.v1.PbxService/ListVoicemails", {
    data: { tenantId, mailboxId, ...(folder ? { folder } : {}), limit: 100 },
    headers: { Authorization: `Bearer ${token}` },
  });
  expect(res.status()).toBe(200);
  return ((await res.json()) as { messages?: MessageWire[] }).messages ?? [];
}

test("voicemail: the owner sees the message left on the rig", async ({ page, request }) => {
  const { admin, agentEmail, numbers, mailboxes } = await tenantWithExtensions(request);
  const tenantId = user!.tenants[0]!.id;
  const mb = (await mailboxes()).find((x) => x.extensionNumber === numbers[1])!;
  await probeMessagesAPI(request, admin.token, tenantId, mb.mailboxId);
  const messages = await listMessages(request, admin.token, tenantId, mb.mailboxId, "VOICEMAIL_FOLDER_NEW");
  expect(messages.length, "expected at least one deposited New voicemail message on the rig").toBeGreaterThan(0);
  const expected = messages[0]!;

  await signIn(page, agentEmail, AGENT_PASSWORD);
  await page.goto("/voicemail");
  await expect(page.getByRole("tab", { name: /New/ })).toBeVisible();
  await expect(page.getByRole("tab", { name: /Saved/ })).toBeVisible();
  const newTable = page.getByRole("table", { name: "New voicemail messages" });
  const row = newTable.getByRole("row", { name: new RegExp(escapeRegExp(formatCallerWire(expected))) });
  await expect(row).toBeVisible();
  await expect(row).toContainText(formatDurationWire(expected.durationMs));
});

test("voicemail: the owner plays a message", async ({ page, request }) => {
  const { admin, agentEmail, numbers, mailboxes } = await tenantWithExtensions(request);
  const tenantId = user!.tenants[0]!.id;
  const mb = (await mailboxes()).find((x) => x.extensionNumber === numbers[1])!;
  await probeMessagesAPI(request, admin.token, tenantId, mb.mailboxId);
  const messages = await listMessages(request, admin.token, tenantId, mb.mailboxId, "VOICEMAIL_FOLDER_NEW");
  expect(messages.length, "expected at least one deposited New voicemail message to play").toBeGreaterThan(0);
  const target = messages[0]!;

  await signIn(page, agentEmail, AGENT_PASSWORD);
  await page.goto("/voicemail");
  const playBtn = page.getByRole("button", { name: `Play message from ${formatCallerWire(target)}` }).first();
  const mediaPromise = page.waitForRequest((req) => req.url().includes("/media/rec/"));
  await playBtn.click();
  const mediaReq = await mediaPromise;
  const mediaUrl = new URL(mediaReq.url());
  expect(mediaUrl.origin).toBe(new URL(page.url()).origin);
  expect(mediaUrl.pathname).toMatch(/^\/media\/rec\/[^/]+$/);

  const audio = page.locator("audio");
  await expect(audio).toBeVisible();
  await expect.poll(() => audio.evaluate((el: HTMLAudioElement) => el.readyState)).toBeGreaterThanOrEqual(3);
  await expect(page.getByText("This message's audio could not be read")).toHaveCount(0);
});

test("voicemail: delete with confirmation", async ({ page, request }) => {
  const { admin, agentEmail, numbers, mailboxes } = await tenantWithExtensions(request);
  const tenantId = user!.tenants[0]!.id;
  const mb = (await mailboxes()).find((x) => x.extensionNumber === numbers[1])!;
  await probeMessagesAPI(request, admin.token, tenantId, mb.mailboxId);
  const messages = await listMessages(request, admin.token, tenantId, mb.mailboxId, "VOICEMAIL_FOLDER_NEW");
  expect(messages.length, "expected at least one deposited New voicemail message to delete").toBeGreaterThan(0);
  const target = messages[0]!;

  await signIn(page, agentEmail, AGENT_PASSWORD);
  await page.goto("/voicemail");
  const delBtn = page.getByRole("button", { name: `Delete message from ${formatCallerWire(target)}` }).first();
  await delBtn.click();
  const dialog = page.getByRole("dialog", { name: "Delete voicemail message?" });
  await dialog.getByRole("button", { name: "Delete message" }).click();
  await expect(page.getByText("Message deleted.")).toBeVisible();
  await expect.poll(async () => (await listMessages(request, admin.token, tenantId, mb.mailboxId)).some((m) => m.messageId === target.messageId)).toBe(false);
});

test("voicemail: the administrator listens with a reason and it is audited", async ({ page, request }) => {
  const { admin, numbers, mailboxes } = await tenantWithExtensions(request);
  const tenantId = user!.tenants[0]!.id;
  const mb = (await mailboxes()).find((x) => x.extensionNumber === numbers[1])!;
  await probeMessagesAPI(request, admin.token, tenantId, mb.mailboxId);
  const messages = await listMessages(request, admin.token, tenantId, mb.mailboxId, "VOICEMAIL_FOLDER_NEW");
  expect(messages.length, "expected at least one deposited New voicemail message for admin Listen").toBeGreaterThan(0);
  const target = messages[0]!;

  await signIn(page, user!.email);
  await page.goto("/voicemail");
  const table = page.getByRole("table", { name: "Mailboxes of this tenant" });
  await table.getByRole("row", { name: new RegExp(`^${numbers[1]!}`) }).getByRole("button", { name: `Messages for ${numbers[1]!}` }).click();
  const listenBtn = page.getByRole("button", { name: `Listen to message from ${formatCallerWire(target)}` }).first();
  await listenBtn.click();
  const dialog = page.getByRole("dialog", { name: "Listen to voicemail" });
  await dialog.getByLabel(/Reason/).fill("Rig gate audit check");
  await dialog.getByRole("button", { name: "Listen" }).click();

  const audio = page.locator("audio");
  await expect(audio).toBeVisible();
  await expect.poll(() => audio.evaluate((el: HTMLAudioElement) => el.readyState)).toBeGreaterThanOrEqual(3);
  await expect(page.getByText("This message's audio could not be read")).toHaveCount(0);

  const auditRes = await request.post("/atsapbx.v1.IdentityService/ListAudit", {
    data: { tenantId, limit: 50 },
    headers: { Authorization: `Bearer ${admin.token}` },
  });
  expect(auditRes.status()).toBe(200);
  const { records } = (await auditRes.json()) as { records?: AuditRecordWire[] };
  const listened = (records ?? []).find((r) => r.action === "voicemail.listened" && r.resourceId === target.messageId);
  expect(listened).toMatchObject({
    actorId: admin.principalId,
    resourceType: "voicemail_message",
    resourceId: target.messageId,
  });
  expect(JSON.parse(listened?.afterStateJson ?? "{}")).toMatchObject({
    mailbox_id: mb.mailboxId,
    message_id: target.messageId,
    reason: "Rig gate audit check",
  });
});

test("voicemail: no vm- name or engine path appears on any screen", async ({ page, request }) => {
  const { admin, numbers, mailboxes } = await tenantWithExtensions(request);
  const tenantId = user!.tenants[0]!.id;
  const mb = (await mailboxes()).find((x) => x.extensionNumber === numbers[1])!;
  await probeMessagesAPI(request, admin.token, tenantId, mb.mailboxId);
  await signIn(page, user!.email);
  await page.goto("/voicemail");
  const table = page.getByRole("table", { name: "Mailboxes of this tenant" });
  await expect(table).toBeVisible();
  await table.getByRole("row", { name: new RegExp(`^${numbers[1]!}`) }).getByRole("button", { name: `Messages for ${numbers[1]!}` }).click();
  await expect(page.getByRole("tab", { name: /New/ })).toBeVisible();
  const bodyText = await page.locator("body").innerText();
  expect(bodyText).not.toMatch(/\bvm_[0-9a-f]{32}\b|\bvm-[0-9a-f-]+\b|\/var\/lib\/atsapbx|\/var\/spool\/asterisk/);
});
