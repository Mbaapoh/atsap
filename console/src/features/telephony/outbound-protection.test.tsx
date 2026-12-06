import { screen, waitFor } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { http, HttpResponse } from "msw";
import { describe, expect, it } from "vitest";
import { routes } from "../../app/routes";
import { OUTBOUND_POLICY_URL, RESUME_OUTBOUND_URL, server, UPDATE_OUTBOUND_POLICY_URL } from "../../test/msw";
import { renderApp, signedIn, tenantA } from "../../test/session";

const policy = {
  dailySpendCapMicros: "0", monthlySpendCapMicros: "0", blockedPrefixes: [],
  anomalyCallThreshold: 20, anomalyWindowSeconds: 600,
  businessStartMinute: 480, businessEndMinute: 1080, suspended: false,
};

describe("outbound protection", () => {
  it("shows the guard and saves the administrator's settings", async () => {
    let body: unknown;
    server.use(
      http.post(OUTBOUND_POLICY_URL, () => HttpResponse.json({ policy })),
      http.post(UPDATE_OUTBOUND_POLICY_URL, async ({ request }) => {
        body = await request.json();
        return HttpResponse.json({ policy });
      }),
    );
    const user = userEvent.setup();
    renderApp(routes, "/trunks");
    expect(await screen.findByRole("heading", { name: "Outbound protection" })).toBeInTheDocument();
    await user.clear(await screen.findByLabelText("Daily spend cap"));
    await user.type(screen.getByLabelText("Daily spend cap"), "5");
    await user.type(screen.getByLabelText("Blocked prefixes"), "+1900, +239");
    await user.click(screen.getByRole("button", { name: "Save outbound protection" }));
    await waitFor(() => expect(body).toBeDefined());
    const sent = body as Record<string, unknown>;
    expect(sent.tenantId).toBe("11111111-1111-4111-8111-111111111111");
    expect(Number(sent.dailySpendCapMicros)).toBe(5_000_000);
    expect(sent.monthlySpendCapMicros ?? "0").toBe("0");
    expect(sent.blockedPrefixes).toEqual(["+1900", "+239"]);
    expect(await screen.findByText("Outbound protection saved.")).toBeInTheDocument();
  });

  it("explains a suspension and resumes it", async () => {
    let resumed = false;
    server.use(
      http.post(OUTBOUND_POLICY_URL, () => HttpResponse.json({
        policy: { ...policy, suspended: true, suspendedReason: "anomaly: high-volume international calling outside business hours" },
      })),
      http.post(RESUME_OUTBOUND_URL, () => {
        resumed = true;
        return HttpResponse.json({ policy });
      }),
    );
    const user = userEvent.setup();
    renderApp(routes, "/trunks");
    expect(await screen.findByText("Outbound calling is suspended")).toBeInTheDocument();
    await user.click(screen.getByRole("button", { name: "Resume outbound calling" }));
    await waitFor(() => expect(resumed).toBe(true));
    expect(await screen.findByText("Outbound calling resumed.")).toBeInTheDocument();
  });
});

describe("outbound protection edges", () => {
  it("is read-only without administrator rights", async () => {
    server.use(http.post(OUTBOUND_POLICY_URL, () => HttpResponse.json({ policy })));
    renderApp(routes, "/trunks", signedIn({ memberships: [{ ...tenantA, roles: ["AGENT"] }] }));
    expect(await screen.findByLabelText("Daily spend cap")).toBeDisabled();
    expect(screen.queryByRole("button", { name: "Save outbound protection" })).not.toBeInTheDocument();
  });

  it("reports a policy that cannot be loaded", async () => {
    server.use(http.post(OUTBOUND_POLICY_URL, () => HttpResponse.json({ code: "permission_denied", message: "no" }, { status: 403 })));
    renderApp(routes, "/trunks");
    expect(await screen.findByText("Your role cannot see this setting.")).toBeInTheDocument();
  });

  it("reports a failed save and a failed resume", async () => {
    server.use(
      http.post(OUTBOUND_POLICY_URL, () => HttpResponse.json({ policy: { ...policy, suspended: true, suspendedAt: "2026-11-04T00:00:00Z", suspendedReason: "test" } })),
      http.post(UPDATE_OUTBOUND_POLICY_URL, () => HttpResponse.json({ code: "internal", message: "no" }, { status: 500 })),
      http.post(RESUME_OUTBOUND_URL, () => HttpResponse.json({ code: "internal", message: "no" }, { status: 500 })),
    );
    const user = userEvent.setup();
    renderApp(routes, "/trunks");
    await user.click(await screen.findByRole("button", { name: "Save outbound protection" }));
    expect((await screen.findAllByRole("alert")).length).toBeGreaterThan(0);
    await user.click(screen.getByRole("button", { name: "Resume outbound calling" }));
    expect((await screen.findAllByRole("alert")).length).toBeGreaterThan(0);
  });
});

describe("outbound protection branches", () => {
  it("saves empty fields as their defaults and accepts midnight hours", async () => {
    let body: Record<string, unknown> | undefined;
    server.use(
      http.post(OUTBOUND_POLICY_URL, () => HttpResponse.json({ policy })),
      http.post(UPDATE_OUTBOUND_POLICY_URL, async ({ request }) => {
        body = (await request.json()) as Record<string, unknown>;
        return HttpResponse.json({ policy });
      }),
    );
    const user = userEvent.setup();
    renderApp(routes, "/trunks");
    for (const label of ["Daily spend cap", "Monthly spend cap", "Blocked prefixes", "Fraud calls before suspension", "Fraud window (seconds)"]) {
      await user.clear(await screen.findByLabelText(label));
    }
    await user.clear(screen.getByLabelText("Business hours start (UTC)"));
    await user.clear(screen.getByLabelText("Business hours end (UTC)"));
    await user.click(screen.getByRole("button", { name: "Save outbound protection" }));
    await waitFor(() => expect(body).toBeDefined());
    expect(Number(body?.anomalyWindowSeconds)).toBe(600);
    expect(body?.businessStartMinute ?? 0).toBe(480);

    await user.type(screen.getByLabelText("Business hours start (UTC)"), "00:00");
    await user.type(screen.getByLabelText("Business hours end (UTC)"), "00:00");
    await user.click(screen.getByRole("button", { name: "Save outbound protection" }));
    await waitFor(() => expect(body?.businessStartMinute ?? 0).toBe(0));
    expect(body?.businessEndMinute ?? 0).toBe(0);
  });

  it("explains a generic load failure and an empty suspension reason", async () => {
    server.use(http.post(OUTBOUND_POLICY_URL, () => HttpResponse.json({ code: "internal", message: "no" }, { status: 500 })));
    const first = renderApp(routes, "/trunks");
    expect(await screen.findByText("Something went wrong. Try again, and contact your administrator if it continues.")).toBeInTheDocument();
    first.unmount();

    server.use(http.post(OUTBOUND_POLICY_URL, () => HttpResponse.json({ policy: { ...policy, suspended: true, suspendedReason: "" } })));
    renderApp(routes, "/trunks");
    expect(await screen.findByText(/An administrator suspended outbound calling/)).toBeInTheDocument();
  });
});

// pbx-core/call-placement: "Outbound protection is entered in route-cost
// units and validated" (console-review-fixes 3.1, design 5).
describe("outbound protection in currency units", () => {
  function capture() {
    const sent: Record<string, unknown>[] = [];
    let stored: Record<string, unknown> = { ...policy };
    server.use(
      http.post(OUTBOUND_POLICY_URL, () => HttpResponse.json({ policy: stored })),
      http.post(UPDATE_OUTBOUND_POLICY_URL, async ({ request }) => {
        const body = (await request.json()) as Record<string, unknown>;
        sent.push(body);
        stored = { ...stored, ...body, suspended: false };
        return HttpResponse.json({ policy: stored });
      }),
    );
    return sent;
  }

  async function replace(user: ReturnType<typeof userEvent.setup>, label: string, value: string) {
    const input = await screen.findByLabelText(label);
    await user.clear(input);
    if (value !== "") await user.type(input, value);
  }

  // Scenario: A cap in units is stored as micros.
  it("sends a 5.25 daily cap as 5,250,000 micros and shows 5.25", async () => {
    const sent = capture();
    const user = userEvent.setup();
    const first = renderApp(routes, "/trunks");
    expect(await screen.findByLabelText("Daily spend cap")).toBeInTheDocument();
    expect(screen.getByLabelText("Monthly spend cap")).toBeInTheDocument();
    expect(screen.queryByText(/micros/i)).not.toBeInTheDocument();
    expect(screen.queryByLabelText(/micros/i)).not.toBeInTheDocument();
    expect(screen.getAllByText(/Same units as route cost; 0 means unlimited/).length).toBeGreaterThan(0);

    await replace(user, "Daily spend cap", "5.25");
    await user.click(screen.getByRole("button", { name: "Save outbound protection" }));
    await waitFor(() => expect(sent).toHaveLength(1));
    expect(Number(sent[0]!.dailySpendCapMicros)).toBe(5_250_000);
    expect(Number(sent[0]!.monthlySpendCapMicros ?? 0)).toBe(0);
    expect(await screen.findByText("Outbound protection saved.")).toBeInTheDocument();
    first.unmount();

    // After a reload the stored micros read back in units.
    renderApp(routes, "/trunks");
    expect(await screen.findByLabelText("Daily spend cap")).toHaveValue("5.25");
    expect(screen.getByLabelText("Monthly spend cap")).toHaveValue("0");
  });

  // Scenario: A malformed cap is refused in the form.
  it.each([
    ["-1", "Daily spend cap"],
    ["abc", "Daily spend cap"],
    ["1.1234567", "Monthly spend cap"],
  ])("refuses a cap of %s with a field error and sends nothing", async (value, label) => {
    const sent = capture();
    const user = userEvent.setup();
    renderApp(routes, "/trunks");
    await replace(user, label, value);
    await user.click(screen.getByRole("button", { name: "Save outbound protection" }));
    await waitFor(() => expect(screen.getByLabelText(label)).toHaveAttribute("aria-invalid", "true"));
    const other = label === "Daily spend cap" ? "Monthly spend cap" : "Daily spend cap";
    expect(screen.getByLabelText(other)).not.toHaveAttribute("aria-invalid");
    expect(screen.queryByText("Outbound protection saved.")).not.toBeInTheDocument();
    expect(sent).toHaveLength(0);
  });

  it("refuses a negative or fractional threshold or window", async () => {
    const cases: [string, string][] = [
      ["Fraud calls before suspension", "-1"],
      ["Fraud calls before suspension", "2.5"],
      ["Fraud window (seconds)", "-60"],
      ["Fraud window (seconds)", "1.5"],
    ];
    for (const [label, value] of cases) {
      const sent = capture();
      const user = userEvent.setup();
      const view = renderApp(routes, "/trunks");
      await replace(user, label, value);
      await user.click(screen.getByRole("button", { name: "Save outbound protection" }));
      await waitFor(() => expect(screen.getByLabelText(label)).toHaveAttribute("aria-invalid", "true"));
      expect(screen.getByLabelText("Daily spend cap")).not.toHaveAttribute("aria-invalid");
      expect(sent, `${label} = ${value}`).toHaveLength(0);
      view.unmount();
    }
  });

  // Scenario: A malformed blocked prefix is refused.
  it("names 9a in '+44, 9a' and sends nothing", async () => {
    const sent = capture();
    const user = userEvent.setup();
    renderApp(routes, "/trunks");
    await replace(user, "Blocked prefixes", "+44, 9a");
    await user.click(screen.getByRole("button", { name: "Save outbound protection" }));
    const field = screen.getByLabelText("Blocked prefixes");
    await waitFor(() => expect(field).toHaveAttribute("aria-invalid", "true"));
    expect(field).toHaveAccessibleDescription(/9a/);
    expect(field).not.toHaveAccessibleDescription(/\+44/);
    await waitFor(() => expect(field).toHaveFocus());
    expect(sent).toHaveLength(0);
  });

  // Scenario: Server-valid settings are accepted.
  it("saves threshold 0 and an overnight 22:00–06:00 window as entered", async () => {
    const sent = capture();
    const user = userEvent.setup();
    renderApp(routes, "/trunks");
    await replace(user, "Fraud calls before suspension", "0");
    await replace(user, "Business hours start (UTC)", "22:00");
    await replace(user, "Business hours end (UTC)", "06:00");
    await user.click(screen.getByRole("button", { name: "Save outbound protection" }));
    await waitFor(() => expect(sent).toHaveLength(1));
    expect(Number(sent[0]!.anomalyCallThreshold ?? 0)).toBe(0);
    expect(Number(sent[0]!.businessStartMinute ?? 0)).toBe(22 * 60);
    expect(Number(sent[0]!.businessEndMinute ?? 0)).toBe(6 * 60);
    expect(await screen.findByText("Outbound protection saved.")).toBeInTheDocument();

    // Equal start and end mean business all day, and are saved as entered.
    await replace(user, "Business hours start (UTC)", "09:00");
    await replace(user, "Business hours end (UTC)", "09:00");
    await user.click(screen.getByRole("button", { name: "Save outbound protection" }));
    await waitFor(() => expect(sent).toHaveLength(2));
    expect(Number(sent[1]!.businessStartMinute ?? 0)).toBe(9 * 60);
    expect(Number(sent[1]!.businessEndMinute ?? 0)).toBe(9 * 60);
    expect(screen.getByLabelText("Fraud calls before suspension")).not.toHaveAttribute("aria-invalid");
  });
});
