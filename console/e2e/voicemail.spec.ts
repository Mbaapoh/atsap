import type { Page } from "@playwright/test";
import { expect, expectAccessible, test } from "./support/test";
import { mockSession } from "./support/session";

// pbx-voicemail task 1.5, the browser tier on mocked transport (coverage.md,
// "Every extension has a mailbox configured through the public API", "A
// phone PIN protects each mailbox" and "Voicemail is not offered to a member
// without an extension"). The mocks are the frozen 1.0c contract's wire
// form; voicemail.rig.spec.ts proves the same against the real API at the
// slice-1 gate (task 1.6).

const json = (body: unknown, status = 200) => ({ status, contentType: "application/json", body: JSON.stringify(body) });
const refusal = (code: string, message: string) => json({ code, message }, code === "not_found" ? 404 : code === "permission_denied" ? 403 : 400);

const PBX = "**/atsapbx.v1.PbxService/";

interface MailboxWire {
  mailboxId: string;
  extensionId: string;
  extensionNumber: string;
  name: string;
  enabled?: boolean;
  notifyEmail?: string;
  maxMessages: number;
  maxMessageSeconds: number;
  newCount?: number;
  savedCount?: number;
  greetings?: Record<string, boolean>;
  pinSet?: boolean;
  pinLocked?: boolean;
  ownerPrincipalId?: string;
  ownerDisplayName?: string;
}

// The e2e session's principal is "p" (support/session.ts); it owns 1001.
const ana: MailboxWire = {
  mailboxId: "00000000-0000-4000-8000-000000000c01",
  extensionId: "00000000-0000-4000-8000-000000000e01",
  extensionNumber: "1001",
  name: "Ana Ndip",
  enabled: true,
  maxMessages: 100,
  maxMessageSeconds: 180,
  newCount: 2,
  greetings: { unavailable: true },
  pinSet: true,
  ownerPrincipalId: "p",
  ownerDisplayName: "Ana Ndip",
};
const ben: MailboxWire = {
  mailboxId: "00000000-0000-4000-8000-000000000c02",
  extensionId: "00000000-0000-4000-8000-000000000e02",
  extensionNumber: "1002",
  name: "Ben Tabi",
  enabled: true,
  maxMessages: 50,
  maxMessageSeconds: 180,
  pinSet: true,
  pinLocked: true,
  ownerPrincipalId: "00000000-0000-4000-8000-0000000000a2",
  ownerDisplayName: "Ben Tabi",
};

// mockVoicemail answers the six slice-1 RPCs from mailboxes the test holds;
// UpdateMailbox and SetPhonePin change them, as the server would.
async function mockVoicemail(page: Page, roles: string[]): Promise<{ held: MailboxWire[]; updates: Record<string, unknown>[] }> {
  await mockSession(page, roles);
  const held = [structuredClone(ana), structuredClone(ben)];
  const updates: Record<string, unknown>[] = [];
  await page.route(PBX + "ListMailboxes", (r) => {
    const { ownedOnly } = r.request().postDataJSON() as { ownedOnly?: boolean };
    const admin = roles.includes("TENANT_ADMIN");
    return r.fulfill(json({ mailboxes: held.filter((x) => (admin && !ownedOnly) || x.ownerPrincipalId === "p") }));
  });
  await page.route(PBX + "UpdateMailbox", (r) => {
    const body = r.request().postDataJSON() as Record<string, unknown> & { mailboxId: string; notifyEmail?: string; maxMessages?: number; maxMessageSeconds?: number };
    updates.push(body);
    if (body.maxMessageSeconds !== undefined && (body.maxMessageSeconds < 10 || body.maxMessageSeconds > 600)) return r.fulfill(refusal("invalid_argument", "Between 10 and 600 seconds"));
    const x = held.find((m) => m.mailboxId === body.mailboxId)!;
    if (body.notifyEmail !== undefined) x.notifyEmail = body.notifyEmail;
    if (body.maxMessages !== undefined) x.maxMessages = body.maxMessages;
    if (body.maxMessageSeconds !== undefined) x.maxMessageSeconds = body.maxMessageSeconds;
    return r.fulfill(json({ mailbox: x }));
  });
  await page.route(PBX + "SetPhonePin", (r) => {
    const body = r.request().postDataJSON() as { extensionId: string; pin: string };
    if (/^(\d)\1+$|^1234$/.test(body.pin)) return r.fulfill(refusal("invalid_argument", "Use 4–10 digits that are not easy to guess"));
    const x = held.find((m) => m.extensionId === body.extensionId)!;
    x.pinSet = true;
    x.pinLocked = false;
    return r.fulfill(json({ mailbox: x }));
  });
  await page.route(PBX + "GetVoicemailSettings", (r) => r.fulfill(json({ settings: { retentionDays: 180, emailLinkDays: 7, requirePinOwnDevice: true } })));
  await page.route(PBX + "UpdateVoicemailSettings", (r) => {
    const { settings } = r.request().postDataJSON() as { settings: { retentionDays: number } };
    if (settings.retentionDays < 7 || settings.retentionDays > 3650) return r.fulfill(refusal("invalid_argument", "Keep messages between 7 and 3650 days"));
    return r.fulfill(json({ settings }));
  });
  return { held, updates };
}

test("voicemail: the owner sets a notify email", async ({ page }) => {
  const { updates } = await mockVoicemail(page, ["AGENT"]);
  await page.goto("/");
  await page.getByRole("navigation", { name: "Main" }).getByRole("link", { name: "Voicemail" }).click();
  await expect(page.getByRole("heading", { level: 1, name: "Voicemail" })).toBeVisible();
  const mine = page.getByRole("region", { name: "My mailbox" });
  await expect(mine.getByText("1001 · Ana Ndip")).toBeVisible();
  await expect(mine.getByText("PIN set")).toBeVisible();
  await mine.getByLabel("Notify email").fill("ana@acme.test");
  await mine.getByRole("button", { name: "Save notify email" }).click();
  await expect(page.getByText("Notify email saved.")).toBeVisible();
  await expect(mine.getByLabel("Notify email")).toHaveValue("ana@acme.test");
  // The owner sends the notify email alone, never a limit.
  expect(updates).toEqual([{ tenantId: "11111111-1111-4111-8111-111111111111", mailboxId: ana.mailboxId, notifyEmail: "ana@acme.test" }]);
  // An owner is not offered the administrator's list or settings.
  await expect(page.getByRole("region", { name: "Mailboxes" })).toHaveCount(0);
  await expect(page.getByRole("button", { name: "Voicemail settings" })).toHaveCount(0);
});

test("voicemail: an easy PIN is refused in the dialog and a good one is saved", async ({ page }) => {
  await mockVoicemail(page, ["AGENT"]);
  await page.goto("/voicemail");
  const mine = page.getByRole("region", { name: "My mailbox" });
  await mine.getByRole("button", { name: "Set phone PIN" }).click();
  const dialog = page.getByRole("dialog", { name: "Set phone PIN for 1001" });
  await dialog.getByLabel("New PIN").fill("1234");
  await dialog.getByLabel("Enter the PIN again").fill("1234");
  await dialog.getByRole("button", { name: "Save PIN" }).click();
  await expect(dialog.getByLabel("New PIN")).toHaveAccessibleDescription(/Use 4–10 digits that are not easy to guess/);
  await expectAccessible(page, "the PIN dialog with a refusal");
  await dialog.getByLabel("New PIN").fill("4071");
  await dialog.getByLabel("Enter the PIN again").fill("4071");
  await dialog.getByRole("button", { name: "Save PIN" }).click();
  await expect(dialog).toBeHidden();
  await expect(page.getByText("Phone PIN saved.")).toBeVisible();
});

test("voicemail: an administrator changes a limit and resets a locked PIN", async ({ page }) => {
  await mockVoicemail(page, ["TENANT_ADMIN"]);
  await page.goto("/voicemail");
  const table = page.getByRole("table", { name: "Mailboxes of this tenant" });
  const row = (n: string) => table.getByRole("row", { name: new RegExp(`^${n}`) });
  await expect(row("1002")).toContainText("Locked");

  await row("1001").getByRole("button", { name: "Edit 1001" }).click();
  const edit = page.getByRole("dialog", { name: "Edit mailbox 1001" });
  await edit.getByLabel("Maximum message length (seconds)").fill("5");
  await edit.getByRole("button", { name: "Save mailbox" }).click();
  await expect(edit.getByLabel("Maximum message length (seconds)")).toHaveAccessibleDescription(/Between 10 and 600 seconds/);
  await expectAccessible(page, "the mailbox dialog with a refusal");
  await edit.getByLabel("Maximum message length (seconds)").fill("300");
  await edit.getByRole("button", { name: "Save mailbox" }).click();
  await expect(edit).toBeHidden();
  await expect(row("1001")).toContainText("100 messages, 300 s");

  await row("1002").getByRole("button", { name: "Set PIN for 1002" }).click();
  const pin = page.getByRole("dialog", { name: "Set phone PIN for 1002" });
  await pin.getByLabel("New PIN").fill("583920");
  await pin.getByLabel("Enter the PIN again").fill("583920");
  await pin.getByRole("button", { name: "Save PIN" }).click();
  await expect(pin).toBeHidden();
  await expect(row("1002")).not.toContainText("Locked");
});

test("voicemail: a retention of 3 days is refused in the dialog", async ({ page }) => {
  await mockVoicemail(page, ["TENANT_ADMIN"]);
  await page.goto("/voicemail");
  await page.getByRole("button", { name: "Voicemail settings" }).click();
  const dialog = page.getByRole("dialog", { name: "Voicemail settings" });
  const keep = dialog.getByLabel("Keep messages for (days)");
  await expect(keep).toHaveValue("180");
  await keep.fill("3");
  await dialog.getByRole("button", { name: "Save settings" }).click();
  await expect(keep).toHaveAccessibleDescription(/Keep messages between 7 and 3650 days/);
  await expect(dialog).toBeVisible();
  await expectAccessible(page, "the Voicemail settings dialog with a refusal");
});

test("voicemail: an agent with no extension sees no mailbox", async ({ page }) => {
  // mockSession answers ListMailboxes with none.
  await mockSession(page, ["AGENT"]);
  await page.goto("/");
  const nav = page.getByRole("navigation", { name: "Main" });
  await expect(nav.getByRole("link", { name: "Call history" })).toBeVisible();
  await expect(nav.getByRole("link", { name: "Voicemail" })).toHaveCount(0);
  await page.goto("/voicemail");
  await expect(page.getByText(/There is no mailbox for you/)).toBeVisible();
});
