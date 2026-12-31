import { screen, waitFor, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { describe, expect, it } from "vitest";
import { primaryNav } from "./nav";
import { routes } from "./routes";
import type { SessionState } from "../features/auth/session";
import { renderApp, signedIn, tenantA } from "../test/session";
import { initialSession } from "../features/auth/session";

function renderAt(path: string, state?: SessionState) {
  return renderApp(routes, path, state).router;
}

describe("Phase A route tree", () => {
  it.each([
    ["/", "Overview"],
    ["/licence", "Licence"],
    ["/users", "Users"],
    ["/extensions", "Extensions"],
    ["/trunks", "Trunks & routes"],
    ["/flows", "Call flows"],
    ["/queues", "Queues"],
    ["/schedules", "Schedules"],
    ["/voicemail", "Voicemail"],
    ["/calls", "Call history"],
    ["/reports", "Reports"],
    ["/account", "Account"],
  ])("%s renders its page heading", async (path, title) => {
    renderAt(path);
    expect(await screen.findByRole("heading", { level: 1, name: title })).toBeInTheDocument();
  });

  it("an unknown address says so, inside the shell", () => {
    renderAt("/recordings");
    expect(screen.getByRole("heading", { level: 1, name: "Page not found" })).toBeInTheDocument();
    expect(screen.getByRole("navigation", { name: "Main" })).toBeInTheDocument();
  });

  it("sign-in stands outside the shell", () => {
    renderAt("/sign-in", { ...initialSession, status: "signed-out" });
    expect(screen.getByRole("heading", { level: 1, name: "Sign in" })).toBeInTheDocument();
    expect(screen.queryByRole("navigation", { name: "Main" })).not.toBeInTheDocument();
  });

  it("navigation offers the workflow screens; Licence lives in the top bar", () => {
    renderAt("/");
    const nav = screen.getByRole("navigation", { name: "Main" });
    const labels = Array.from(nav.querySelectorAll("a")).map((a) => a.textContent);
    expect(labels).toEqual([...primaryNav.filter((n) => !n.agentOnly && !n.platformOnly).map((n) => n.label), "Account"]);
    expect(labels).toEqual(["Overview", "Users", "Extensions", "Trunks & routes", "Call flows", "Queues", "Schedules", "Voicemail", "Call history", "Reports", "Account"]);
    for (const dormant of ["Licence", "Recordings", "Agents", "Google"]) {
      expect(nav).not.toHaveTextContent(dormant);
    }
  });

  // Scenario: "A non-administrator is not offered Call flows" (pbx-core/call-flows,
  // console-review-fixes task 2.3, design 6).
  it.each(["AGENT", "SUPERVISOR"])("hides Call flows from a %s", async (role) => {
    renderApp(routes, "/", signedIn({ memberships: [{ ...tenantA, roles: [role] }] }));
    const nav = screen.getByRole("navigation", { name: "Main" });
    expect(within(nav).getByRole("link", { name: "Call history" })).toBeInTheDocument();
    expect(within(nav).queryByRole("link", { name: "Call flows" })).not.toBeInTheDocument();
    // The small-screen drawer shares NavLinks and must agree.
    await userEvent.setup().click(screen.getByRole("button", { name: "Open navigation" }));
    const drawer = screen.getByRole("dialog", { name: "AtsaPBX" });
    expect(within(drawer).queryByRole("link", { name: "Call flows" })).not.toBeInTheDocument();
  });

  // Scenario: "Queue configuration is not offered to agents" (pbx-queues
  // 2.6): Queues needs pbx.queue.read, which an agent lacks; the agent has
  // their own page instead.
  it("hides /queues for an agent and shows /agent", async () => {
    renderApp(routes, "/", signedIn({ memberships: [{ ...tenantA, roles: ["AGENT"] }] }));
    const nav = screen.getByRole("navigation", { name: "Main" });
    expect(await within(nav).findByRole("link", { name: "Agent" })).toBeInTheDocument();
    expect(within(nav).queryByRole("link", { name: "Queues" })).not.toBeInTheDocument();
  });

  // pbx-queues task 6.2 (product-owner verdict S17b): navigation follows
  // identity's role->permission map. AGENT holds call.read and
  // pbx.agent.self only; SUPERVISOR adds principal.read and pbx.queue.read;
  // extension.read, trunk.read and route.read come with the administrator's
  // wildcard alone. Both hold pbx.self.voicemail and the default mocks give
  // them extension 1001, so Voicemail is offered (pbx-voicemail 1.5).
  it.each([
    ["AGENT", ["Overview", "Agent", "Voicemail", "Call history", "Reports", "Account"]],
    ["SUPERVISOR", ["Overview", "Agent", "Users", "Queues", "Voicemail", "Call history", "Reports", "Account"]],
  ])("a %s sees only the sections their permissions read", async (role, expected) => {
    renderApp(routes, "/", signedIn({ memberships: [{ ...tenantA, roles: [role] }] }));
    const nav = screen.getByRole("navigation", { name: "Main" });
    await within(nav).findByRole("link", { name: "Agent" });
    await within(nav).findByRole("link", { name: "Voicemail" });
    expect(Array.from(nav.querySelectorAll("a")).map((a) => a.textContent)).toEqual(expected);
    await userEvent.setup().click(screen.getByRole("button", { name: "Open navigation" }));
    const drawer = screen.getByRole("dialog", { name: "AtsaPBX" });
    expect(Array.from(drawer.querySelectorAll("a")).map((a) => a.textContent)).toEqual(expected);
  });

  it("offers Queues to a supervisor, who may read them", async () => {
    renderApp(routes, "/", signedIn({ memberships: [{ ...tenantA, roles: ["SUPERVISOR"] }] }));
    const nav = screen.getByRole("navigation", { name: "Main" });
    expect(within(nav).getByRole("link", { name: "Queues" })).toHaveAttribute("href", "/queues");
  });

  it("moves focus to the new page heading and announces it after navigation", async () => {
    const user = userEvent.setup();
    renderAt("/");
    await user.click(screen.getByRole("link", { name: "Extensions" }));
    const heading = await screen.findByRole("heading", { level: 1, name: "Extensions" });
    await waitFor(() => expect(heading).toHaveFocus());
    expect(screen.getByText("Extensions page")).toBeInTheDocument();
    expect(screen.getByRole("link", { name: "Extensions" })).toHaveAttribute("aria-current", "page");
  });

  it("the small-screen drawer traps focus, closes on Escape and returns focus to the menu button", async () => {
    const user = userEvent.setup();
    renderAt("/");
    const menu = screen.getByRole("button", { name: "Open navigation" });
    expect(menu).toHaveAttribute("aria-expanded", "false");
    await user.click(menu);

    const drawer = screen.getByRole("dialog", { name: "AtsaPBX" });
    expect(menu).toHaveAttribute("aria-expanded", "true");
    const close = within(drawer).getByRole("button", { name: "Close navigation" });
    expect(close).toHaveFocus();
    const links = within(drawer).getAllByRole("link");
    links[links.length - 1]!.focus();
    await user.tab();
    expect(close).toHaveFocus();

    await user.keyboard("{Escape}");
    expect(screen.queryByRole("dialog")).not.toBeInTheDocument();
    expect(menu).toHaveFocus();
  });

  it("choosing a page in the drawer closes it and lands on the page heading", async () => {
    const user = userEvent.setup();
    renderAt("/");
    await user.click(screen.getByRole("button", { name: "Open navigation" }));
    await user.click(within(screen.getByRole("dialog")).getByRole("link", { name: "Call history" }));
    expect(screen.queryByRole("dialog")).not.toBeInTheDocument();
    const heading = await screen.findByRole("heading", { level: 1, name: "Call history" });
    await waitFor(() => expect(heading).toHaveFocus());
  });
});
