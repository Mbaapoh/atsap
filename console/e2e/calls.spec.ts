import { expect, test } from "./support/test";
import { mockSession } from "./support/session";

// calls-role-scoping 3.1: an agent's call history, in a real browser with
// the API mocked. The server returns only the agent's call; the console
// shows exactly that, worded as their own.

const OWN = { callId: "own", direction: "INTERNAL", state: "Terminated", sourceNumber: "1001", destNumber: "1002", startedAt: "2026-10-12T10:00:00Z", durationSeconds: 30, terminationReason: "normal clearing" };

test("calls: an agent sees only their calls, worded as such", async ({ page }) => {
  await mockSession(page, ["AGENT"]);
  await page.route("**/atsapbx.v1.TelephonyService/ListCalls", (route) =>
    route.fulfill({ contentType: "application/json", body: JSON.stringify({ calls: [OWN] }) }),
  );
  await page.goto("/calls");
  await expect(page.getByText("Calls you took part in, newest first, as the platform recorded them.")).toBeVisible();
  const table = page.getByRole("table", { name: "Calls of this tenant" });
  await expect(table.getByRole("row")).toHaveCount(2);
  await expect(table).toContainText("1002");
});

test("calls: an agent with no calls reads the agent empty state", async ({ page }) => {
  await mockSession(page, ["AGENT"]);
  await page.route("**/atsapbx.v1.TelephonyService/ListCalls", (route) =>
    route.fulfill({ contentType: "application/json", body: JSON.stringify({ calls: [] }) }),
  );
  await page.goto("/calls");
  await expect(page.getByText("You have not taken part in any calls yet")).toBeVisible();
});
