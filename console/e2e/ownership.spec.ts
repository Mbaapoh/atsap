import { expect, test } from "@playwright/test";
import { mockSession } from "./support/session";

// console-review-fixes task 5.2 in a real browser, API mocked
// (pbx-core/extension-management: "An administrator assigns an owner").
// The mocked API keeps the owner in memory, so the list read after each
// save reflects what the dialog sent.

const TENANT = "11111111-1111-4111-8111-111111111111";
const EXTENSION = "22222222-2222-4222-8222-222222222222";
const OWNER = { principalId: "33333333-3333-4333-8333-333333333333", email: "ana@example.test", displayName: "Ana Admin" };

test("ownership: the assign dialog sets and clears Assigned to", async ({ page }) => {
  await mockSession(page);
  let owner: typeof OWNER | null = null;
  const sent: { rpc: string; body: unknown }[] = [];

  await page.route("**/atsapbx.v1.PbxService/ListExtensions", (route) =>
    route.fulfill({
      contentType: "application/json",
      body: JSON.stringify({
        extensions: [{
          extensionId: EXTENSION, tenantId: TENANT, number: "1001", displayName: "Front desk", deviceType: "DEVICE_TYPE_SIP",
          ...(owner ? { assignedPrincipalId: owner.principalId, assignedPrincipalName: owner.displayName, assignedPrincipalEmail: owner.email } : {}),
        }],
      }),
    }),
  );
  await page.route("**/atsapbx.v1.IdentityService/ListPrincipals", (route) =>
    route.fulfill({
      contentType: "application/json",
      body: JSON.stringify({
        principals: [
          { principal: { ...OWNER, tenantId: TENANT, role: "TENANT_ADMIN", status: "PRINCIPAL_STATUS_ACTIVE" } },
          // A disabled membership is not offered as an owner.
          { principal: { principalId: "44444444-4444-4444-8444-444444444444", tenantId: TENANT, email: "gone@example.test", displayName: "Gone", role: "TENANT_ADMIN", status: "PRINCIPAL_STATUS_DISABLED" } },
        ],
      }),
    }),
  );
  await page.route("**/atsapbx.v1.PbxService/AssignExtension", (route) => {
    sent.push({ rpc: "AssignExtension", body: route.request().postDataJSON() });
    owner = OWNER;
    return route.fulfill({ contentType: "application/json", body: JSON.stringify({ extension: { extensionId: EXTENSION, number: "1001" } }) });
  });
  await page.route("**/atsapbx.v1.PbxService/UnassignExtension", (route) => {
    sent.push({ rpc: "UnassignExtension", body: route.request().postDataJSON() });
    owner = null;
    return route.fulfill({ contentType: "application/json", body: JSON.stringify({ extension: { extensionId: EXTENSION, number: "1001" } }) });
  });

  await page.goto("/extensions");
  const row = page.getByRole("table", { name: "Extensions of this tenant" }).getByRole("row", { name: /1001/ });
  await expect(row).toContainText("Unassigned");
  const actions = page.getByRole("button", { name: "Actions for extension 1001" });

  // Assign: the dialog offers active members only, and the row names the owner.
  await actions.click();
  await page.getByRole("menuitem", { name: "Assign…" }).click();
  const dialog = page.getByRole("dialog", { name: "Assign extension 1001" });
  const select = dialog.getByLabel("Assigned to");
  await expect(select).toHaveValue("");
  await expect(select.getByRole("option")).toHaveText(["No owner", "Ana Admin · ana@example.test"]);
  await select.selectOption({ label: "Ana Admin · ana@example.test" });
  await dialog.getByRole("button", { name: "Save assignment" }).click();
  await expect(dialog).toBeHidden();
  await expect(row).toContainText("Ana Admin · ana@example.test");
  expect(sent).toEqual([{ rpc: "AssignExtension", body: { tenantId: TENANT, extensionId: EXTENSION, principalId: OWNER.principalId } }]);

  // Clear: the action now reads "Change owner…", the dialog opens on the
  // current owner, and "No owner" unassigns.
  await actions.click();
  await page.getByRole("menuitem", { name: "Change owner…" }).click();
  await expect(dialog.getByLabel("Assigned to")).toHaveValue(OWNER.principalId);
  await dialog.getByLabel("Assigned to").selectOption({ label: "No owner" });
  await dialog.getByRole("button", { name: "Save assignment" }).click();
  await expect(dialog).toBeHidden();
  await expect(row).toContainText("Unassigned");
  expect(sent[1]).toEqual({ rpc: "UnassignExtension", body: { tenantId: TENANT, extensionId: EXTENSION } });
});
