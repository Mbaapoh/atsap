import { screen, within } from "@testing-library/react";
import { http, HttpResponse, type JsonBodyType } from "msw";
import { describe, expect, it } from "vitest";
import { routes } from "../../app/routes";
import { LICENCE_STATUS_URL, OVERVIEW_URLS, server, validLicence } from "../../test/msw";
import { renderApp, signedIn, tenantA } from "../../test/session";
import { checkedAt } from "../telephony/copy";
import { COMPLETED_WINDOW, RECENT_CALLS } from "./adapter";

// console-foundation task 3.1: the API-backed setup checklist and
// summaries. Nothing on the page is estimated: each step is done, to do,
// or "could not check", by a rule the page states.

const at = "2026-10-12T09:30:00Z";

async function item(title: string) {
  const heading = await screen.findByText(title, { selector: ".checklist-title" });
  const li = heading.closest("li");
  if (!li) throw new Error(`no checklist item ${title}`);
  return li;
}

async function expectState(title: string, state: string) {
  await expect.poll(async () => (await item(title)).textContent).toContain(state);
}

// When the overview's trunk was last observed (pbx-trunk-health-probing).
const observed = new Date();

describe("setup checklist", () => {
  it("a new tenant: licence in force, everything else still to do", async () => {
    renderApp(routes, "/");
    await expectState("Apply a licence", "Done");
    for (const t of ["Add a user", "Add an extension", "Connect a trunk and a route", "Complete a call"]) {
      await expectState(t, "To do");
    }
    expect(await screen.findByText("No calls yet")).toBeInTheDocument();
  });

  it("every step done, each from its own API fact", async () => {
    const bodies: Record<string, unknown[]> = {};
    const record = (name: string, response: JsonBodyType) =>
      http.post(OVERVIEW_URLS[name as keyof typeof OVERVIEW_URLS], async ({ request }) => {
        (bodies[name] ??= []).push(await request.json());
        return HttpResponse.json(response);
      });
    server.use(
      record("principals", { principals: [{}, {}] }),
      record("extensions", { extensions: [{ extensionId: "e" }] }),
      record("trunks", { trunks: [{ trunkId: "t1", name: "Carrier A", health: "TRUNK_HEALTH_DEGRADED", healthReason: "TRUNK_HEALTH_REASON_SLOW_RESPONSE", healthObservedAt: observed.toISOString() }] }),
      record("routes", { routes: [{ routeId: "r" }] }),
      record("calls", {
        calls: [{ callId: "c1", direction: "OUTBOUND", state: "Terminated", sourceNumber: "1001", destNumber: "+15550100", startedAt: at, answeredAt: at, durationSeconds: 125 }],
      }),
    );
    renderApp(routes, "/");

    for (const t of ["Apply a licence", "Add a user", "Add an extension", "Connect a trunk and a route", "Complete a call"]) {
      await expectState(t, "Done");
    }
    // Every read names the session's Tenant; the checklist asks for ended
    // calls only, the recent list for the latest few of any state.
    for (const name of Object.keys(bodies)) {
      for (const body of bodies[name]!) expect(body).toMatchObject({ tenantId: tenantA.tenantId });
    }
    expect(bodies.calls).toContainEqual({ tenantId: tenantA.tenantId, state: "Terminated", limit: COMPLETED_WINDOW });
    expect(bodies.calls).toContainEqual({ tenantId: tenantA.tenantId, limit: RECENT_CALLS });

    const calls = within(await screen.findByRole("region", { name: "Recent calls" }));
    expect(calls.getByText("Outbound")).toBeInTheDocument();
    expect(calls.getByText("Terminated")).toBeInTheDocument();
    expect(calls.getByText("2:05")).toBeInTheDocument();
    const trunks = within(await screen.findByRole("region", { name: "Trunk health" }));
    expect(trunks.getByText("Carrier A")).toBeInTheDocument();
    expect(trunks.getByText("Degraded")).toBeInTheDocument();
    expect(trunks.getByText(`Slow to respond · checked ${checkedAt(observed)}`)).toBeInTheDocument();
  });

  it("a call that ended without being answered does not complete the step", async () => {
    server.use(
      http.post(OVERVIEW_URLS.calls, () =>
        HttpResponse.json({ calls: [{ callId: "c1", direction: "INBOUND", state: "Terminated", startedAt: at, durationSeconds: 0 }] }),
      ),
    );
    renderApp(routes, "/");
    await expectState("Complete a call", "To do");
  });

  it("a trunk without a route is not a connected trunk", async () => {
    server.use(http.post(OVERVIEW_URLS.trunks, () => HttpResponse.json({ trunks: [{ trunkId: "t", name: "Carrier A", health: "TRUNK_HEALTH_HEALTHY" }] })));
    renderApp(routes, "/");
    await expectState("Connect a trunk and a route", "To do");
  });

  it("in Setup the licence step is to do", async () => {
    server.use(http.post(LICENCE_STATUS_URL, () => HttpResponse.json({ status: { ...validLicence, condition: "LICENSE_CONDITION_SETUP", channels: 0 } })));
    renderApp(routes, "/");
    await expectState("Apply a licence", "To do");
    expect(await screen.findByText("No channels licensed")).toBeInTheDocument();
  });

  it("a fact the role cannot read is reported as unchecked, never as done", async () => {
    server.use(http.post(OVERVIEW_URLS.principals, () => HttpResponse.json({ code: "permission_denied", message: "x" }, { status: 403 })));
    renderApp(routes, "/");
    await expectState("Add a user", "Could not check");
    expect((await item("Add a user")).textContent).toContain("Your role cannot see this, so it was not checked.");
  });

  it("a fact that fails to load is reported as unchecked", async () => {
    server.use(http.post(OVERVIEW_URLS.routes, () => HttpResponse.json({ code: "unavailable", message: "x" }, { status: 503 })));
    renderApp(routes, "/");
    await expectState("Connect a trunk and a route", "Could not check");
    expect((await item("Connect a trunk and a route")).textContent).toContain("This could not be checked just now.");
  });

  it("states each step's rule", async () => {
    renderApp(routes, "/");
    expect((await item("Complete a call")).textContent).toContain("Done when one of the latest ended calls was answered before it ended.");
  });
});

describe("summaries", () => {
  it("shows the server's licence condition and channels in use", async () => {
    server.use(http.post(LICENCE_STATUS_URL, () => HttpResponse.json({ status: { ...validLicence, condition: "LICENSE_CONDITION_CAPACITY_WARNING", channelsInUse: 13 } })));
    renderApp(routes, "/");
    const card = within(await screen.findByRole("region", { name: "Licence" }));
    expect(card.getByText(/Capacity warning/)).toBeInTheDocument();
    expect(card.getByText("13 of 16 channels in use")).toBeInTheDocument();
  });

  it("shows a call state exactly as the server reports it", async () => {
    server.use(http.post(OVERVIEW_URLS.calls, () => HttpResponse.json({ calls: [{ callId: "c", direction: "INBOUND", state: "Presenting", startedAt: at }] })));
    renderApp(routes, "/");
    const calls = within(await screen.findByRole("region", { name: "Recent calls" }));
    expect(await calls.findByText("Presenting")).toBeInTheDocument();
    expect(calls.queryByText(/Answered|Missed|Failed/)).not.toBeInTheDocument();
  });

  it("invents no metrics: no CPU, memory, uptime or health score", async () => {
    renderApp(routes, "/");
    await screen.findByText("No calls yet");
    expect(document.body.textContent).not.toMatch(/CPU|memory|uptime|health score|%/i);
  });

  it("hides the trunk summary when there are no trunks", async () => {
    renderApp(routes, "/");
    await screen.findByText("No calls yet");
    expect(screen.queryByRole("region", { name: "Trunk health" })).not.toBeInTheDocument();
  });
});

describe("recent calls wording by role (calls-role-scoping 3.1)", () => {
  it("tells an agent these are the calls they took part in, and the empty state says so", async () => {
    renderApp(routes, "/", signedIn({ memberships: [{ ...tenantA, roles: ["AGENT"] }] }));
    expect(await screen.findByText("Calls you took part in")).toBeInTheDocument();
    expect(await screen.findByText("You have not taken part in any calls yet")).toBeInTheDocument();
  });

  it("keeps the tenant wording for an administrator", async () => {
    renderApp(routes, "/");
    expect(await screen.findByText("No calls yet")).toBeInTheDocument();
    expect(screen.queryByText("Calls you took part in")).not.toBeInTheDocument();
  });
});

// UAT gap: an agent was shown the administrator's setup steps, each
// "could not check", and no word about their missing extension.
const MAILBOXES_URL = "http://localhost:3000/atsapbx.v1.PbxService/ListMailboxes";
const agentSession = () => signedIn({ memberships: [{ ...tenantA, roles: ["AGENT"] }] });

describe("setup steps by role", () => {
  it("an administrator still sees every setup step", async () => {
    renderApp(routes, "/");
    expect(await screen.findByRole("list", { name: "Setup checklist" })).toBeInTheDocument();
    for (const t of ["Apply a licence", "Add a user", "Add an extension", "Connect a trunk and a route", "Complete a call"]) {
      expect(await item(t)).toBeInTheDocument();
    }
    expect(screen.getByText("Setup progress and recent activity for this tenant.")).toBeInTheDocument();
  });

  it("an agent sees no setup section and reads none of its facts", async () => {
    const read: string[] = [];
    server.use(
      ...(["principals", "extensions", "trunks", "routes"] as const).map((name) =>
        http.post(OVERVIEW_URLS[name], () => {
          read.push(name);
          return HttpResponse.json({});
        }),
      ),
      http.post(MAILBOXES_URL, () => HttpResponse.json({ mailboxes: [{ mailboxId: "m1", number: "1001" }] })),
    );
    renderApp(routes, "/", agentSession());
    expect(await screen.findByText("Calls you took part in")).toBeInTheDocument();
    expect(await screen.findByText("Recent activity for this tenant.")).toBeInTheDocument();
    expect(screen.queryByRole("heading", { name: "Setup" })).not.toBeInTheDocument();
    expect(screen.queryByRole("list", { name: "Setup checklist" })).not.toBeInTheDocument();
    expect(screen.queryByText(/Your role cannot see this/)).not.toBeInTheDocument();
    expect(read).toEqual([]);
  });

  it("a supervisor sees no setup section either", async () => {
    renderApp(routes, "/", signedIn({ memberships: [{ ...tenantA, roles: ["SUPERVISOR"] }] }));
    expect(await screen.findByText("No calls yet")).toBeInTheDocument();
    expect(screen.queryByRole("heading", { name: "Setup" })).not.toBeInTheDocument();
  });
});

describe("no extension assigned", () => {
  it("tells an agent without an extension to ask an administrator", async () => {
    server.use(http.post(MAILBOXES_URL, () => HttpResponse.json({ mailboxes: [] })));
    renderApp(routes, "/", agentSession());
    const phone = within(await screen.findByRole("region", { name: "Your phone" }));
    expect(phone.getByText("No extension is assigned to you")).toBeInTheDocument();
    expect(phone.getByText("Ask an administrator to assign you one. You need an extension to make and take calls.")).toBeInTheDocument();
  });

  it("says nothing to an agent who has an extension", async () => {
    server.use(http.post(MAILBOXES_URL, () => HttpResponse.json({ mailboxes: [{ mailboxId: "m1", number: "1001" }] })));
    renderApp(routes, "/", agentSession());
    expect(await screen.findByText("Calls you took part in")).toBeInTheDocument();
    await expect.poll(() => screen.queryByRole("region", { name: "Recent calls" })).not.toBeNull();
    expect(screen.queryByText("No extension is assigned to you")).not.toBeInTheDocument();
  });

  it("does not guess when the extension check fails", async () => {
    server.use(http.post(MAILBOXES_URL, () => HttpResponse.json({ code: "unavailable", message: "x" }, { status: 503 })));
    renderApp(routes, "/", agentSession());
    expect(await screen.findByText("Calls you took part in")).toBeInTheDocument();
    expect(screen.queryByText("No extension is assigned to you")).not.toBeInTheDocument();
  });

  it("is never shown to an administrator", async () => {
    renderApp(routes, "/");
    await item("Add an extension");
    expect(screen.queryByRole("region", { name: "Your phone" })).not.toBeInTheDocument();
  });
});
