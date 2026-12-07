import { expect, test, type Page } from "@playwright/test";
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
