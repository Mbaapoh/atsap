import type { Page } from "@playwright/test";
import { expect, test } from "./support/test";
import { mockSession } from "./support/session";

// console-review-fixes slice 1 (R5), the browser tier on mocked transport:
// pbx-core/call-flows "Republishing without edits keeps the menu" and
// "A refused publish is visible in the dialog". flows.rig.spec.ts proves
// the same against the real API.

const json = (body: unknown, status = 200) => ({ status, contentType: "application/json", body: JSON.stringify(body) });

interface FlowWire {
  flowId: string;
  number: string;
  name: string;
  activeVersion: number;
  config: Record<string, unknown>;
}

// mockFlows answers the Call flows page's reads: two extensions, no
// holidays, and whatever flows the test holds (a create adds one).
async function mockFlows(page: Page, flows: FlowWire[]): Promise<void> {
  await mockSession(page, ["TENANT_ADMIN"]);
  const ext = (extensionId: string, number: string) => ({ extensionId, number, displayName: `Desk ${number}`, authUsername: `e_${extensionId}`, deviceType: "DEVICE_TYPE_SIP" });
  await page.route("**/atsapbx.v1.PbxService/ListExtensions", (r) => r.fulfill(json({ extensions: [ext("x1", "1001"), ext("x2", "1002")] })));
  await page.route("**/atsapbx.v1.PbxService/ListHolidays", (r) => r.fulfill(json({ holidays: [] })));
  await page.route("**/atsapbx.v1.PbxService/ListFlows", (r) => r.fulfill(json({ flows })));
}

const menuFlow: FlowWire = {
  flowId: "f1",
  number: "4420",
  name: "Main line",
  activeVersion: 1,
  config: {
    openExtensionId: "x1",
    closedExtensionId: "x2",
    businessStartMinute: 540,
    businessEndMinute: 1020,
    prompt: "sound:demo-congrats",
    menu: { "1": "x1", "2": "x2" },
    menuTimeoutSeconds: 7,
    noInputExtensionId: "x2",
    invalidExtensionId: "x1",
  },
};

test("call flows: create a flow, then publish it unchanged and keep its menu", async ({ page }) => {
  const flows: FlowWire[] = [];
  await mockFlows(page, flows);
  let created: { number: string; name: string; config: Record<string, unknown> } | undefined;
  await page.route("**/atsapbx.v1.PbxService/CreateFlow", (r) => {
    created = r.request().postDataJSON() as typeof created;
    const flow = { flowId: "f1", number: created!.number, name: created!.name, activeVersion: 1, config: created!.config };
    flows.push(flow);
    return r.fulfill(json({ flow }));
  });
  const published: { flowId: string; config: Record<string, unknown> }[] = [];
  await page.route("**/atsapbx.v1.PbxService/PublishFlow", (r) => {
    const body = r.request().postDataJSON() as { flowId: string; config: Record<string, unknown> };
    published.push(body);
    flows[0] = { ...flows[0]!, activeVersion: 2, config: body.config };
    return r.fulfill(json({ flow: flows[0] }));
  });

  await page.goto("/flows");
  await expect(page.getByRole("heading", { level: 1, name: "Call flows" })).toBeVisible();
  await expect(page.getByText("No call flows yet.")).toBeVisible();

  // Create a flow with a menu.
  await page.getByRole("button", { name: "Add flow" }).click();
  const add = page.getByRole("dialog", { name: "Add a call flow" });
  await add.getByLabel("DID number").fill("4420");
  await add.getByLabel("Name").fill("Main line");
  await add.getByLabel("Open destination").selectOption({ label: "1001" });
  await add.getByLabel("Closed destination").selectOption({ label: "1002" });
  await add.getByLabel("Open from (UTC)").fill("09:00");
  await add.getByLabel("Open until (UTC)").fill("17:00");
  await add.getByLabel("Prompt").fill("sound:demo-congrats");
  await add.getByLabel("Menu (digit=extension, comma-separated)").fill("1=1001, 2=1002");
  await add.getByLabel("Menu timeout (seconds)").fill("7");
  await add.getByLabel("No input destination").selectOption({ label: "1002" });
  await add.getByLabel("Invalid input destination").selectOption({ label: "1001" });
  await add.getByRole("button", { name: "Create flow" }).click();
  await expect(add).toBeHidden();
  expect(created).toMatchObject({ number: "4420", name: "Main line", config: menuFlow.config });

  // Publish it again without touching anything.
  const row = page.getByRole("table", { name: "Call flows of this tenant" }).getByRole("row", { name: /4420/ });
  await expect(row).toContainText("v1");
  await expect(row).toContainText("1001");
  await row.getByRole("button", { name: "Publish…" }).click();
  const publish = page.getByRole("dialog", { name: "Publish Main line" });
  await expect(publish.getByLabel("Menu (digit=extension, comma-separated)")).toHaveValue("1=1001, 2=1002");
  await publish.getByRole("button", { name: "Publish version" }).click();
  await expect(publish).toBeHidden();
  await expect(row).toContainText("v2");

  // The intercepted PublishFlow carries the created revision unchanged.
  expect(published).toHaveLength(1);
  expect(published[0]!.flowId).toBe("f1");
  expect(published[0]!.config).toEqual(created!.config);
  expect(published[0]!.config).toEqual(menuFlow.config);
});

test("call flows: a refused publish is announced inside the dialog", async ({ page }) => {
  await mockFlows(page, [menuFlow]);
  let publishes = 0;
  await page.route("**/atsapbx.v1.PbxService/PublishFlow", (r) => {
    publishes += 1;
    return r.fulfill(json({ code: "invalid_argument", message: "a flow menu needs a prompt" }, 400));
  });

  await page.goto("/flows");
  const row = page.getByRole("table", { name: "Call flows of this tenant" }).getByRole("row", { name: /4420/ });
  await expect(row).toContainText("1001");
  await row.getByRole("button", { name: "Publish…" }).click();
  const dialog = page.getByRole("dialog", { name: "Publish Main line" });
  const menu = dialog.getByLabel("Menu (digit=extension, comma-separated)");
  await expect(menu).toHaveValue("1=1001, 2=1002");
  // A menu without a prompt: the server refuses it.
  await dialog.getByLabel("Prompt").fill("");
  await dialog.getByRole("button", { name: "Publish version" }).click();
  await expect.poll(() => publishes).toBe(1);

  // The refusal is inside the open dialog (not behind its backdrop), has
  // focus, and the administrator's input is kept.
  const alert = dialog.getByRole("alert");
  await expect(alert).toContainText("Some details are not valid. Check them and try again.");
  await expect(alert).toBeFocused();
  await expect(dialog).toBeVisible();
  await expect(dialog.getByLabel("Prompt")).toHaveValue("");
  await expect(menu).toHaveValue("1=1001, 2=1002");
  await expect(dialog.getByLabel("Closed destination")).toHaveValue("x2");

  // Nothing was published: the flow is still on v1 once the dialog closes.
  await dialog.getByRole("button", { name: "Cancel" }).click();
  await expect(dialog).toBeHidden();
  await expect(row).toContainText("v1");
  expect(publishes).toBe(1);
});

// console-review-fixes slice 2 (R7): pbx-core/call-flows "Call flows are
// offered to administrators only", "Malformed menu entries are refused,
// never dropped" and "Rolling back a flow is confirmed".

test("call flows: an agent is not offered Call flows", async ({ page }) => {
  await mockSession(page, ["AGENT"]);
  await page.goto("/");
  const nav = page.getByRole("navigation", { name: "Main" });
  await expect(nav.getByRole("link", { name: "Call history" })).toBeVisible();
  await expect(nav.getByRole("link", { name: "Call flows" })).toHaveCount(0);
});

test("call flows: an agent at /flows is told administrator rights are needed", async ({ page }) => {
  await mockSession(page, ["AGENT"]);
  const sent: string[] = [];
  page.on("request", (req) => {
    const rpc = /PbxService\/(ListFlows|ListHolidays|ListFlowVersions)$/.exec(req.url());
    if (rpc) sent.push(rpc[1]!);
  });
  await page.route("**/atsapbx.v1.PbxService/ListFlows", (r) => r.fulfill(json({ flows: [menuFlow] })));
  await page.route("**/atsapbx.v1.PbxService/ListHolidays", (r) => r.fulfill(json({ holidays: [] })));

  await page.goto("/flows");
  await expect(page.getByRole("heading", { level: 1, name: "Call flows" })).toBeVisible();
  await expect(page.getByText("Managing call flows needs administrator rights.")).toBeVisible();
  await expect(page.getByRole("button", { name: "Add flow" })).toHaveCount(0);
  await expect(page.getByRole("heading", { name: "Holidays" })).toHaveCount(0);
  await page.waitForLoadState("networkidle");
  expect(sent).toEqual([]);
});

test("call flows: a malformed menu entry is named and nothing is sent", async ({ page }) => {
  await mockFlows(page, [menuFlow]);
  let publishes = 0;
  await page.route("**/atsapbx.v1.PbxService/PublishFlow", (r) => {
    publishes += 1;
    return r.fulfill(json({ flow: { ...menuFlow, activeVersion: 2 } }));
  });

  await page.goto("/flows");
  const row = page.getByRole("table", { name: "Call flows of this tenant" }).getByRole("row", { name: /4420/ });
  await expect(row).toContainText("1001");
  await row.getByRole("button", { name: "Publish…" }).click();
  const dialog = page.getByRole("dialog", { name: "Publish Main line" });
  const menu = dialog.getByLabel("Menu (digit=extension, comma-separated)");

  // An unknown extension is named.
  await menu.fill("1=1001, 2=9999");
  await dialog.getByRole("button", { name: "Publish version" }).click();
  await expect(menu).toHaveAccessibleDescription(/Menu entry "2=9999" names no extension of this tenant\./);
  await expect(menu).toHaveAttribute("aria-invalid", "true");
  await expect(menu).toBeFocused();
  await expect(menu).toHaveValue("1=1001, 2=9999");

  // A repeated digit is named.
  await menu.fill("1=1001, 1=1002");
  await dialog.getByRole("button", { name: "Publish version" }).click();
  await expect(menu).toHaveAccessibleDescription(/Digit 1 is used more than once in the menu\./);
  await expect(menu).toBeFocused();
  await expect(menu).toHaveValue("1=1001, 1=1002");

  await expect(dialog).toBeVisible();
  await dialog.getByRole("button", { name: "Cancel" }).click();
  await expect(row).toContainText("v1");
  expect(publishes).toBe(0);
});

// mockVersions answers ListFlowVersions with v1 and v2 of the flow, and
// counts RollbackFlow calls, moving the held flow to the rolled-back version.
async function mockVersions(page: Page, flows: FlowWire[]) {
  const rollbacks: { flowId: string; version: number }[] = [];
  await page.route("**/atsapbx.v1.PbxService/ListFlowVersions", (r) =>
    r.fulfill(json({ versions: [
      { version: 1, config: menuFlow.config, publishedAt: "2026-12-01T10:00:00Z" },
      { version: 2, config: menuFlow.config, publishedAt: "2026-12-02T10:00:00Z" },
    ] })),
  );
  await page.route("**/atsapbx.v1.PbxService/RollbackFlow", (r) => {
    const body = r.request().postDataJSON() as { flowId: string; version: number };
    rollbacks.push(body);
    flows[0] = { ...flows[0]!, activeVersion: body.version };
    return r.fulfill(json({ flow: flows[0] }));
  });
  return rollbacks;
}

test("call flows: rollback asks first, and declining sends nothing", async ({ page }) => {
  const flows: FlowWire[] = [{ ...menuFlow, activeVersion: 2 }];
  await mockFlows(page, flows);
  const rollbacks = await mockVersions(page, flows);

  await page.goto("/flows");
  const row = page.getByRole("table", { name: "Call flows of this tenant" }).getByRole("row", { name: /4420/ });
  await expect(row).toContainText("v2");
  await row.getByRole("button", { name: "Versions" }).click();
  const dialog = page.getByRole("dialog", { name: "Versions of Main line" });
  const v1 = dialog.getByRole("row", { name: /v1/ });

  let asked = "";
  page.once("dialog", (d) => { asked = d.message(); void d.dismiss(); });
  await v1.getByRole("button", { name: "Roll back" }).click();
  await expect.poll(() => asked).toContain("Roll back Main line to v1?");

  await expect(dialog).toBeVisible();
  await expect(dialog.getByRole("alert")).toHaveCount(0);
  await dialog.getByRole("button", { name: "Close" }).click();
  await expect(row).toContainText("v2");
  expect(rollbacks).toEqual([]);
});

test("call flows: an accepted rollback names the flow and version", async ({ page }) => {
  const flows: FlowWire[] = [{ ...menuFlow, activeVersion: 2 }];
  await mockFlows(page, flows);
  const rollbacks = await mockVersions(page, flows);

  await page.goto("/flows");
  const row = page.getByRole("table", { name: "Call flows of this tenant" }).getByRole("row", { name: /4420/ });
  await expect(row).toContainText("v2");
  await row.getByRole("button", { name: "Versions" }).click();
  const dialog = page.getByRole("dialog", { name: "Versions of Main line" });

  let asked = "";
  page.once("dialog", (d) => { asked = d.message(); void d.accept(); });
  await dialog.getByRole("row", { name: /v1/ }).getByRole("button", { name: "Roll back" }).click();
  await expect(dialog).toBeHidden();
  expect(asked).toBe("Roll back Main line to v1? Calls to its DID use v1 straight away.");
  expect(rollbacks).toEqual([{ tenantId: "11111111-1111-4111-8111-111111111111", flowId: "f1", version: 1 }]);
  await expect(page.getByRole("status", { name: "Notifications" })).toContainText("Call flow Main line rolled back to v1.");
  await expect(row).toContainText("v1");
});
