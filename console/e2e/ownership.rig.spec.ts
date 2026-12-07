import { expect, test } from "@playwright/test";
import { FIXTURE_PASSWORD, rigAvailable, seedUser, signIn, type RigUser } from "./support/rig";

// console-review-fixes task 5.2 against the real API
// (pbx-core/extension-management: "An administrator assigns an owner";
// "Unassigned and deleted extensions"). Both changes are audited.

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

interface AuditRecord {
  action: string;
  actorId: string;
  resourceType: string;
  resourceId: string;
  beforeStateJson?: string;
  afterStateJson?: string;
}

test("ownership: assign an extension, see Assigned to, unassign, and find both audit entries", async ({ page, request }) => {
  user = seedUser(["Acme"]);
  const tenantId = user.tenants[0]!.id;
  const signedIn = await request.post("/atsapbx.v1.AuthService/SignIn", { data: { email: user.email, password: FIXTURE_PASSWORD } });
  expect(signedIn.status()).toBe(200);
  const { access } = (await signedIn.json()) as { access: { token: string; principalId: string } };
  const auth = { Authorization: `Bearer ${access.token}` };
  const number = `73${String(Date.now()).slice(-4)}`;
  const res = await request.post("/atsapbx.v1.PbxService/CreateExtension", {
    data: { tenantId, number, displayName: "Owned e2e", deviceType: "DEVICE_TYPE_SIP" },
    headers: auth,
  });
  expect(res.status()).toBe(200);
  const extensionId = ((await res.json()) as { extension: { extensionId: string } }).extension.extensionId;
  teardown = async () => {
    await request.post("/atsapbx.v1.PbxService/DeleteExtension", { data: { tenantId, extensionId }, headers: auth });
  };

  await signIn(page, user.email);
  await page.goto("/extensions");
  const row = page.getByRole("table", { name: "Extensions of this tenant" }).getByRole("row", { name: new RegExp(number) });
  await expect(row).toContainText("Unassigned");
  const actions = page.getByRole("button", { name: `Actions for extension ${number}` });
  const dialog = page.getByRole("dialog", { name: `Assign extension ${number}` });
  const owner = `Console e2e · ${user.email}`;

  // Assign to the signed-in administrator's own membership.
  await actions.click();
  await page.getByRole("menuitem", { name: "Assign…" }).click();
  await dialog.getByLabel("Assigned to").selectOption({ label: owner });
  await dialog.getByRole("button", { name: "Save assignment" }).click();
  await expect(dialog).toBeHidden();
  await expect(row).toContainText(owner);

  // The owner survives a reload: it is the server's, not the screen's.
  await page.reload();
  await expect(row).toContainText(owner);

  // Unassign: the line stays, without an owner.
  await actions.click();
  await page.getByRole("menuitem", { name: "Change owner…" }).click();
  await dialog.getByLabel("Assigned to").selectOption({ label: "No owner" });
  await dialog.getByRole("button", { name: "Save assignment" }).click();
  await expect(dialog).toBeHidden();
  await expect(row).toContainText("Unassigned");
  await page.reload();
  await expect(row).toContainText("Unassigned");

  // Both changes are in the tenant's audit log, attributed to the administrator.
  const audit = await request.post("/atsapbx.v1.IdentityService/ListAudit", { data: { tenantId, limit: 50 }, headers: auth });
  expect(audit.status()).toBe(200);
  const { records } = (await audit.json()) as { records?: AuditRecord[] };
  const forExtension = (records ?? []).filter((r) => r.resourceId === extensionId);
  const assigned = forExtension.find((r) => r.action === "extension.assigned");
  const unassigned = forExtension.find((r) => r.action === "extension.unassigned");
  expect(assigned).toMatchObject({ actorId: access.principalId, resourceType: "extension" });
  expect(JSON.parse(assigned?.afterStateJson ?? "{}")).toMatchObject({ principal_id: access.principalId, email: user.email });
  expect(unassigned).toMatchObject({ actorId: access.principalId, resourceType: "extension" });
  expect(JSON.parse(unassigned?.beforeStateJson ?? "{}")).toMatchObject({ principal_id: access.principalId });
});
