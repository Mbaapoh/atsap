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
