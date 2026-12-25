import type { Page } from "@playwright/test";
import { expect, test } from "./support/test";
import { mockSession } from "./support/session";

// pbx-ivr-flow-graph task 2.4, the browser tier on mocked transport:
// pbx-core/call-flows "The time zone decides the local time" and "Closed
// until the next transition". schedules.rig.spec.ts proves the same
// against the real API.

const json = (body: unknown, status = 200) => ({ status, contentType: "application/json", body: JSON.stringify(body) });

interface ScheduleWire {
  scheduleId: string;
  name: string;
  timeZone: string;
  ranges: { weekday?: number; startMinute?: number; endMinute?: number }[];
  override: string;
  overrideUntil?: string;
}

const weekdays = [1, 2, 3, 4, 5].map((weekday) => ({ weekday, startMinute: 480, endMinute: 1020 }));

// mockSchedules answers the Schedules page: the tenant zone (settable) and
// whatever schedules the test holds (a create adds one).
async function mockSchedules(page: Page, schedules: ScheduleWire[], zone = { value: "UTC" }): Promise<void> {
  await mockSession(page, ["TENANT_ADMIN"]);
  await page.route("**/atsapbx.v1.IdentityService/GetTenantTimeZone", (r) => r.fulfill(json({ timeZone: zone.value })));
  await page.route("**/atsapbx.v1.IdentityService/SetTenantTimeZone", (r) => {
    zone.value = (r.request().postDataJSON() as { timeZone: string }).timeZone;
    return r.fulfill(json({ timeZone: zone.value }));
  });
  await page.route("**/atsapbx.v1.PbxService/ListSchedules", (r) => r.fulfill(json({ schedules })));
}

test("schedules: set the tenant zone and add a weekday schedule shown in that zone", async ({ page }) => {
  const schedules: ScheduleWire[] = [];
  const zone = { value: "UTC" };
  await mockSchedules(page, schedules, zone);
  let created: { name: string; timeZone: string; ranges: ScheduleWire["ranges"] } | undefined;
  await page.route("**/atsapbx.v1.PbxService/CreateSchedule", (r) => {
    created = r.request().postDataJSON() as typeof created;
    const schedule = { scheduleId: "s1", name: created!.name, timeZone: created!.timeZone, ranges: created!.ranges, override: "SCHEDULE_OVERRIDE_NONE" };
    schedules.push(schedule);
    return r.fulfill(json({ schedule }));
  });

  await page.goto("/");
  await page.getByRole("navigation", { name: "Main" }).getByRole("link", { name: "Schedules" }).click();
  await expect(page.getByRole("heading", { level: 1, name: "Schedules" })).toBeVisible();
  await expect(page.getByText("No schedules yet.")).toBeVisible();

  const tenantZone = page.getByLabel("Tenant time zone");
  await expect(tenantZone).toHaveValue("UTC");
  await tenantZone.selectOption("Africa/Douala");
  await page.getByRole("button", { name: "Save time zone" }).click();
  await expect.poll(() => zone.value).toBe("Africa/Douala");
  await expect(tenantZone).toHaveValue("Africa/Douala");

  await page.getByRole("button", { name: "Add schedule" }).click();
  const add = page.getByRole("dialog", { name: "Add a schedule" });
  await expect(add.getByLabel("Time zone")).toHaveValue("Africa/Douala");
  await add.getByLabel("Name").fill("Office hours");
  for (const day of ["Monday", "Tuesday", "Wednesday", "Thursday", "Friday"]) {
    await add.getByRole("checkbox", { name: day }).check();
  }
  await add.getByLabel("Open from").fill("08:00");
  await add.getByLabel("Open until").fill("17:00");
  await add.getByRole("button", { name: "Create schedule" }).click();
  await expect(add).toBeHidden();
  expect(created).toMatchObject({ name: "Office hours", timeZone: "Africa/Douala", ranges: weekdays });

  const row = page.getByRole("table", { name: "Schedules of this tenant" }).getByRole("row", { name: /Office hours/ });
  await expect(row).toContainText("Africa/Douala");
  await expect(row).toContainText("08:00–17:00");
  await expect(row).toContainText("Following the schedule");

  // The zone reloads unchanged (acceptance S3).
  await page.reload();
  await expect(page.getByLabel("Tenant time zone")).toHaveValue("Africa/Douala");
});

test("schedules: force closed until next, see when it ends, then clear it", async ({ page }) => {
  let schedule: ScheduleWire = { scheduleId: "s1", name: "Office hours", timeZone: "Africa/Douala", ranges: weekdays, override: "SCHEDULE_OVERRIDE_NONE" };
  const schedules = [schedule];
  await mockSchedules(page, schedules, { value: "Africa/Douala" });
  const sent: string[] = [];
  await page.route("**/atsapbx.v1.PbxService/SetScheduleOverride", (r) => {
    const { override } = r.request().postDataJSON() as { override: string };
    sent.push(override);
    schedule =
      override === "SCHEDULE_OVERRIDE_CLOSED_UNTIL_NEXT"
        ? { ...schedule, override, overrideUntil: "2026-12-28T07:00:00Z" }
        : { ...schedule, override, overrideUntil: undefined };
    schedules[0] = schedule;
    return r.fulfill(json({ schedule }));
  });

  await page.goto("/schedules");
  const row = page.getByRole("table", { name: "Schedules of this tenant" }).getByRole("row", { name: /Office hours/ });
  await expect(row).toContainText("Following the schedule");

  await row.getByRole("button", { name: "Override…" }).click();
  const dialog = page.getByRole("dialog", { name: "Override Office hours" });
  await dialog.getByRole("radio", { name: "Closed until the next opening" }).check();
  await dialog.getByRole("button", { name: "Set override" }).click();
  await expect(dialog).toBeHidden();
  await expect(row).toContainText("Closed until");
  // 07:00 UTC is 08:00 in Douala: the end is shown in the schedule's zone.
  await expect(row).toContainText(/\b0?8:00\b/);

  await row.getByRole("button", { name: "Override…" }).click();
  await expect(dialog.getByRole("radio", { name: "Closed until the next opening" })).toBeChecked();
  await dialog.getByRole("radio", { name: "Follow the schedule" }).check();
  await dialog.getByRole("button", { name: "Set override" }).click();
  await expect(dialog).toBeHidden();
  await expect(row).toContainText("Following the schedule");
  await expect(row).not.toContainText("Closed until");
  expect(sent).toEqual(["SCHEDULE_OVERRIDE_CLOSED_UNTIL_NEXT", "SCHEDULE_OVERRIDE_NONE"]);
});

test("schedules: a refused new schedule is announced inside the dialog", async ({ page }) => {
  await mockSchedules(page, []);
  let creates = 0;
  await page.route("**/atsapbx.v1.PbxService/CreateSchedule", (r) => {
    creates += 1;
    return r.fulfill(json({ code: "invalid_argument", message: "pq: ranges overlap" }, 400));
  });

  await page.goto("/schedules");
  await page.getByRole("button", { name: "Add schedule" }).click();
  const add = page.getByRole("dialog", { name: "Add a schedule" });
  await add.getByLabel("Name").fill("Office hours");
  await add.getByRole("checkbox", { name: "Monday" }).check();
  await add.getByLabel("Open from").fill("08:00");
  await add.getByLabel("Open until").fill("17:00");
  await add.getByRole("button", { name: "Create schedule" }).click();
  await expect.poll(() => creates).toBe(1);

  const alert = add.getByRole("alert");
  await expect(alert).toContainText("Some details are not valid. Check them and try again.");
  await expect(alert).toBeFocused();
  await expect(add.getByLabel("Name")).toHaveValue("Office hours");
  await expect(page.locator("body")).not.toContainText("pq:");
});

test("schedules: an agent is not offered Schedules", async ({ page }) => {
  await mockSession(page, ["AGENT"]);
  await page.goto("/");
  const nav = page.getByRole("navigation", { name: "Main" });
  await expect(nav.getByRole("link", { name: "Call history" })).toBeVisible();
  await expect(nav.getByRole("link", { name: "Schedules" })).toHaveCount(0);
});
