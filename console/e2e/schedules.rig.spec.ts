import type { APIRequestContext } from "@playwright/test";
import { expect, test } from "./support/test";
import { FIXTURE_PASSWORD, rigAvailable, seedUser, signIn, type RigUser } from "./support/rig";

// pbx-ivr-flow-graph task 2.4 against the real API on the rig:
// pbx-core/call-flows "The time zone decides the local time", "Closed
// until the next transition" and "Schedules are isolated per tenant".
// Changes go through the console; the API (GetTenantTimeZone,
// GetSchedule, ListSchedules) is the evidence. Schedules are removed
// through the API before the seeded tenants are deleted.

let rig = false;
test.beforeAll(async () => {
  rig = await rigAvailable();
});
test.beforeEach(() => {
  test.skip(!rig, "the dev rig is not running (make tilt-up)");
});

const users: RigUser[] = [];
const teardowns: (() => Promise<void>)[] = [];
test.afterEach(async () => {
  for (const t of teardowns.splice(0)) await t();
  for (const u of users.splice(0)) u.cleanup();
});

interface ScheduleWire {
  scheduleId: string;
  name: string;
  timeZone: string;
  ranges?: { weekday?: number; startMinute?: number; endMinute?: number }[];
  override?: string;
  overrideUntil?: string;
}

const weekdays = [1, 2, 3, 4, 5].map((weekday) => ({ weekday, startMinute: 480, endMinute: 1020 }));

// api signs u in through the public API and returns a caller for its first
// tenant, and registers a teardown that deletes every schedule it lists.
async function api(request: APIRequestContext, u: RigUser) {
  const tenantId = u.tenants[0]!.id;
  const signedIn = await request.post("/atsapbx.v1.AuthService/SignIn", { data: { email: u.email, password: FIXTURE_PASSWORD } });
  expect(signedIn.status()).toBe(200);
  const token = ((await signedIn.json()) as { access: { token: string } }).access.token;
  const call = (service: string, rpc: string, data: Record<string, unknown>) =>
    request.post(`/atsapbx.v1.${service}/${rpc}`, { data: { tenantId, ...data }, headers: { Authorization: `Bearer ${token}` } });
  const list = async (): Promise<ScheduleWire[]> => {
    const res = await call("PbxService", "ListSchedules", {});
    expect(res.status(), await res.text()).toBe(200);
    return ((await res.json()) as { schedules?: ScheduleWire[] }).schedules ?? [];
  };
  teardowns.push(async () => {
    for (const s of await list()) await call("PbxService", "DeleteSchedule", { scheduleId: s.scheduleId });
  });
  return { call, list };
}

test("schedules: an administrator sets the tenant zone and adds a weekday schedule", async ({ page, request }) => {
  const user = seedUser(["Acme"]);
  users.push(user);
  const { call, list } = await api(request, user);

  await signIn(page, user.email);
  await page.getByRole("navigation", { name: "Main" }).getByRole("link", { name: "Schedules" }).click();
  await expect(page.getByRole("heading", { level: 1, name: "Schedules" })).toBeVisible();
  const zone = page.getByLabel("Tenant time zone");
  await expect(zone).toHaveValue("UTC");
  await zone.selectOption("Africa/Douala");
  const saved = page.waitForResponse("**/atsapbx.v1.IdentityService/SetTenantTimeZone");
  await page.getByRole("button", { name: "Save time zone" }).click();
  expect((await saved).status()).toBe(200);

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

  // After a reload the zone and the hours read back unchanged (acceptance S3).
  await page.reload();
  await expect(page.getByLabel("Tenant time zone")).toHaveValue("Africa/Douala");
  const row = page.getByRole("table", { name: "Schedules of this tenant" }).getByRole("row", { name: /Office hours/ });
  await expect(row).toContainText("Africa/Douala");
  await expect(row).toContainText("08:00–17:00");

  const tz = await call("IdentityService", "GetTenantTimeZone", {});
  expect(tz.status()).toBe(200);
  expect(((await tz.json()) as { timeZone: string }).timeZone).toBe("Africa/Douala");
  const stored = await list();
  expect(stored).toHaveLength(1);
  expect(stored[0]).toMatchObject({ name: "Office hours", timeZone: "Africa/Douala" });
  expect(stored[0]!.ranges!.toSorted((a, b) => (a.weekday ?? 0) - (b.weekday ?? 0))).toEqual(weekdays);
});

test("schedules: an administrator forces closed until next and clears it", async ({ page, request }) => {
  const user = seedUser(["Acme"]);
  users.push(user);
  const { call } = await api(request, user);
  const created = await call("PbxService", "CreateSchedule", { name: "Office hours", timeZone: "Africa/Douala", ranges: weekdays });
  expect(created.status(), await created.text()).toBe(200);
  const scheduleId = ((await created.json()) as { schedule: ScheduleWire }).schedule.scheduleId;
  const read = async () => {
    const res = await call("PbxService", "GetSchedule", { scheduleId });
    expect(res.status()).toBe(200);
    return ((await res.json()) as { schedule: ScheduleWire }).schedule;
  };

  await signIn(page, user.email);
  await page.goto("/schedules");
  const row = page.getByRole("table", { name: "Schedules of this tenant" }).getByRole("row", { name: /Office hours/ });
  await expect(row).toContainText("Following the schedule");

  await row.getByRole("button", { name: "Override…" }).click();
  const dialog = page.getByRole("dialog", { name: "Override Office hours" });
  await dialog.getByRole("radio", { name: "Closed until the next opening" }).check();
  await dialog.getByRole("button", { name: "Set override" }).click();
  await expect(dialog).toBeHidden();
  await expect(row).toContainText("Closed until");
  const closed = await read();
  expect(closed.override).toBe("SCHEDULE_OVERRIDE_CLOSED_UNTIL_NEXT");
  expect(closed.overrideUntil).toBeTruthy();
  expect(new Date(closed.overrideUntil!).getTime()).toBeGreaterThan(Date.now());

  await row.getByRole("button", { name: "Override…" }).click();
  await dialog.getByRole("radio", { name: "Follow the schedule" }).check();
  await dialog.getByRole("button", { name: "Set override" }).click();
  await expect(dialog).toBeHidden();
  await expect(row).toContainText("Following the schedule");
  await expect(row).not.toContainText("Closed until");
  const cleared = await read();
  expect(cleared.override).toBe("SCHEDULE_OVERRIDE_NONE");
  expect(cleared.overrideUntil).toBeUndefined();
});

test("schedules: a second tenant's administrator sees none of the first tenant's schedules", async ({ page, request }) => {
  const first = seedUser(["Acme"]);
  const second = seedUser(["Globex"]);
  users.push(first, second);
  const a = await api(request, first);
  const created = await a.call("PbxService", "CreateSchedule", { name: "Acme hours", timeZone: "Africa/Douala", ranges: weekdays });
  expect(created.status(), await created.text()).toBe(200);
  const scheduleId = ((await created.json()) as { schedule: ScheduleWire }).schedule.scheduleId;

  await signIn(page, second.email);
  await page.goto("/schedules");
  await expect(page.getByRole("heading", { level: 1, name: "Schedules" })).toBeVisible();
  await expect(page.getByText("No schedules yet.")).toBeVisible();
  await expect(page.getByText("Acme hours")).toHaveCount(0);

  // The other tenant's id is answered as not found, the same as a made-up id.
  const b = await api(request, second);
  for (const [rpc, data] of [
    ["GetSchedule", { scheduleId }],
    ["SetScheduleOverride", { scheduleId, override: "SCHEDULE_OVERRIDE_CLOSED" }],
  ] as const) {
    const res = await b.call("PbxService", rpc, data);
    expect(res.status(), `${rpc} ${await res.text()}`).toBe(404);
  }
  // Still there, unchanged, for its owner.
  const own = await a.call("PbxService", "GetSchedule", { scheduleId });
  expect(own.status()).toBe(200);
  expect(((await own.json()) as { schedule: ScheduleWire }).schedule.override).toBe("SCHEDULE_OVERRIDE_NONE");
});

// pbx-ivr-flow-graph 5.2 (design D7), scenario "Deleting a schedule a flow
// uses": a schedule an active flow version branches on cannot be deleted;
// the console names the flow and the schedule stays.
test("schedules: deleting a schedule a flow uses is refused naming the flow", async ({ page, request }) => {
  const user = seedUser(["Acme"]);
  users.push(user);
  const { call, list } = await api(request, user);
  const stamp = String(Date.now()).slice(-4);
  const scheduleName = `Guarded hours ${stamp}`;
  const created = await call("PbxService", "CreateSchedule", { name: scheduleName, timeZone: "Africa/Douala", ranges: weekdays });
  expect(created.status(), await created.text()).toBe(200);
  const scheduleId = ((await created.json()) as { schedule: ScheduleWire }).schedule.scheduleId;

  const ext = await call("PbxService", "CreateExtension", { number: `75${stamp}`, displayName: "Schedule e2e", deviceType: "DEVICE_TYPE_SIP" });
  expect(ext.status()).toBe(200);
  const extensionId = ((await ext.json()) as { extension: { extensionId: string } }).extension.extensionId;
  const flowName = `Hours line ${stamp}`;
  const flow = await call("PbxService", "CreateFlow", { number: `9${String(Date.now()).slice(-9)}`, name: flowName, config: { openExtensionId: extensionId } });
  expect(flow.status(), await flow.text()).toBe(200);
  const flowId = ((await flow.json()) as { flow: { flowId: string } }).flow.flowId;
  // The flow goes before the schedule teardown runs: the schedule cannot
  // be deleted while the flow uses it.
  teardowns.unshift(async () => {
    await call("PbxService", "DeleteFlow", { flowId });
    await call("PbxService", "DeleteExtension", { extensionId });
  });
  const published = await call("PbxService", "PublishFlow", {
    flowId,
    graph: {
      entry: "hours",
      nodes: {
        hours: { schedule: { scheduleId, open: "bye", closed: "bye" } },
        bye: { hangup: { reason: "bye" } },
      },
    },
  });
  expect(published.status(), await published.text()).toBe(200);

  await signIn(page, user.email);
  await page.goto("/schedules");
  const row = page.getByRole("table", { name: "Schedules of this tenant" }).getByRole("row", { name: new RegExp(scheduleName) });
  await row.getByRole("button", { name: "Delete…" }).click();
  const confirm = page.getByRole("dialog", { name: `Delete schedule ${scheduleName}?` });
  const refused = page.waitForResponse("**/atsapbx.v1.PbxService/DeleteSchedule");
  await confirm.getByRole("button", { name: "Delete schedule" }).click();
  expect((await refused).status()).toBe(400);
  await expect(confirm).toContainText(`Schedule ${scheduleName} is still used by the call flow ${flowName}. Change that flow first, then delete it.`);
  await confirm.getByRole("button", { name: "Cancel" }).click();
  await expect(row).toContainText("Africa/Douala");
  expect((await list()).map((s) => s.scheduleId)).toContain(scheduleId);
});
