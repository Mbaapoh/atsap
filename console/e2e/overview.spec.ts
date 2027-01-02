import { expect, test } from "./support/test";
import { mockSession } from "./support/session";

// UAT gap (fix/console-agent-overview), the browser tier on mocked
// transport: an agent with no extension sees no administrator setup steps
// and is told to ask for one. The shared fixture scans each end state
// with axe (D-103).

test("overview: an agent without an extension sees no setup steps and is told to ask for one", async ({ page }) => {
  await mockSession(page, ["AGENT"]);
  await page.goto("/");
  await expect(page.getByRole("heading", { level: 1, name: "Overview" })).toBeVisible();
  const phone = page.getByRole("region", { name: "Your phone" });
  await expect(phone.getByText("No extension is assigned to you")).toBeVisible();
  await expect(page.getByRole("heading", { name: "Setup" })).toHaveCount(0);
  await expect(page.getByText("Could not check")).toHaveCount(0);
});

test("overview: an administrator still sees the setup checklist", async ({ page }) => {
  await mockSession(page);
  await page.goto("/");
  await expect(page.getByRole("list", { name: "Setup checklist" })).toBeVisible();
  await expect(page.getByRole("region", { name: "Your phone" })).toHaveCount(0);
});
