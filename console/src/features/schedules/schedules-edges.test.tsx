import { screen, waitFor, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { http, HttpResponse } from "msw";
import { describe, expect, it } from "vitest";
import { routes } from "../../app/routes";
import { server } from "../../test/msw";
import { renderApp, signedIn, tenantA } from "../../test/session";

// pbx-ivr-flow-graph task 2.4, the Schedules screen's edges: who may use it,
// failed reads, and refusals outside the override dialog. schedules.test.tsx
// holds the scenarios themselves.

const PBX = "http://localhost:3000/atsapbx.v1.PbxService/";
const IDENTITY = "http://localhost:3000/atsapbx.v1.IdentityService/";
const invalid = () => HttpResponse.json({ code: "invalid_argument", message: "pq: nope" }, { status: 400 });

describe("schedules edges", () => {
  it("an agent is told schedules need administrator rights, and nothing is fetched", async () => {
    let fetched = false;
    server.use(http.post(PBX + "ListSchedules", () => { fetched = true; return HttpResponse.json({}); }));
    renderApp(routes, "/schedules", signedIn({ memberships: [{ ...tenantA, roles: ["AGENT"] }] }));
    expect(await screen.findByRole("heading", { level: 1, name: "Schedules" })).toBeInTheDocument();
    expect(screen.getByText(/needs administrator rights/)).toBeInTheDocument();
    expect(screen.queryByLabelText("Tenant time zone")).not.toBeInTheDocument();
    expect(fetched).toBe(false);
  });

  it("says when the tenant zone and the schedules cannot be loaded", async () => {
    server.use(
      http.post(IDENTITY + "GetTenantTimeZone", invalid),
      http.post(PBX + "ListSchedules", invalid),
    );
    renderApp(routes, "/schedules");
    expect(await screen.findByText("The tenant time zone could not be loaded")).toBeInTheDocument();
    expect(await screen.findByText("Schedules could not be loaded")).toBeInTheDocument();
    expect(screen.getByRole("button", { name: "Add schedule" })).toBeDisabled();
    expect(screen.getByRole("button", { name: "Save time zone" })).toBeDisabled();
    expect(document.body.textContent).not.toMatch(/pq:/);
  });

  it("a refused time zone is said on the page and the choice is kept", async () => {
    server.use(http.post(IDENTITY + "SetTenantTimeZone", invalid));
    const user = userEvent.setup();
    renderApp(routes, "/schedules");
    const zone = await screen.findByLabelText("Tenant time zone");
    await waitFor(() => expect(zone).toHaveValue("UTC"));
    await user.selectOptions(zone, "Europe/Paris");
    await user.click(screen.getByRole("button", { name: "Save time zone" }));
    const alert = await screen.findByRole("alert");
    expect(alert).toHaveTextContent("Some details are not valid. Check them and try again.");
    expect(zone).toHaveValue("Europe/Paris");
  });

  it("a refused new schedule is said in the dialog; a schedule without hours and forced open reads so", async () => {
    let sent: unknown;
    server.use(
      http.post(PBX + "ListSchedules", () =>
        HttpResponse.json({ schedules: [{ scheduleId: "s9", name: "Emergency", timeZone: "UTC", ranges: [], override: "SCHEDULE_OVERRIDE_OPEN" }] }),
      ),
      http.post(PBX + "CreateSchedule", async ({ request }) => { sent = await request.json(); return invalid(); }),
    );
    const user = userEvent.setup();
    renderApp(routes, "/schedules");
    const row = await screen.findByRole("row", { name: /Emergency/ });
    expect(row).toHaveTextContent("Never open");
    expect(row).toHaveTextContent("Forced open");

    await waitFor(() => expect(screen.getByRole("button", { name: "Add schedule" })).toBeEnabled());
    await user.click(screen.getByRole("button", { name: "Add schedule" }));
    const dialog = within(screen.getByRole("dialog", { name: "Add a schedule" }));
    await user.type(dialog.getByLabelText("Name"), "Weekend");
    await user.selectOptions(dialog.getByLabelText("Time zone"), "Africa/Lagos");
    await user.click(dialog.getByRole("checkbox", { name: "Sunday" }));
    await user.click(dialog.getByRole("checkbox", { name: "Saturday" }));
    await user.click(dialog.getByRole("checkbox", { name: "Saturday" }));
    await user.clear(dialog.getByLabelText("Open from"));
    await user.click(dialog.getByRole("button", { name: "Create schedule" }));

    const alert = await dialog.findByRole("alert");
    expect(alert).toHaveTextContent("Some details are not valid. Check them and try again.");
    await waitFor(() => expect(alert).toHaveFocus());
    // Sunday is weekday 0 (omitted on the wire); an emptied time is sent as
    // invalid (-1) for the server to refuse, never guessed as midnight.
    expect(sent).toEqual({ tenantId: tenantA.tenantId, name: "Weekend", timeZone: "Africa/Lagos", ranges: [{ startMinute: -1, endMinute: 1020 }] });
    expect(dialog.getByLabelText("Name")).toHaveValue("Weekend");
    await user.click(dialog.getByRole("button", { name: "Cancel" }));
    expect(screen.queryByRole("dialog", { name: "Add a schedule" })).not.toBeInTheDocument();
  });

  it("an opening that runs until 00:00 runs to the end of the day (1440)", async () => {
    let sent: unknown;
    server.use(
      http.post(PBX + "CreateSchedule", async ({ request }) => { sent = await request.json(); return invalid(); }),
    );
    const user = userEvent.setup();
    renderApp(routes, "/schedules");
    await waitFor(() => expect(screen.getByRole("button", { name: "Add schedule" })).toBeEnabled());
    await user.click(screen.getByRole("button", { name: "Add schedule" }));
    const dialog = within(screen.getByRole("dialog", { name: "Add a schedule" }));
    await user.type(dialog.getByLabelText("Name"), "All day");
    await user.click(dialog.getByRole("checkbox", { name: "Monday" }));
    await user.clear(dialog.getByLabelText("Open from"));
    await user.type(dialog.getByLabelText("Open from"), "00:00");
    await user.clear(dialog.getByLabelText("Open until"));
    await user.type(dialog.getByLabelText("Open until"), "00:00");
    await user.click(dialog.getByRole("button", { name: "Create schedule" }));
    await dialog.findByRole("alert");
    expect(sent).toMatchObject({ ranges: [{ weekday: 1, endMinute: 1440 }] });
  });
});
