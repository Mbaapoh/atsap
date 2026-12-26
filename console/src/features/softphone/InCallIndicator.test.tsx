import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { act, render, screen, waitFor, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { http, HttpResponse } from "msw";
import { useEffect } from "react";
import { afterEach, describe, expect, it, vi } from "vitest";
import { createMemoryRouter, Outlet, RouterProvider } from "react-router";
import { ApiProvider } from "../../api/ApiProvider";
import { createApiClients } from "../../api/clients";
import { createApiTransport } from "../../api/transport";
import { SessionContext, SessionController } from "../auth/adapter";
import { SessionStore } from "../auth/session";
import { server } from "../../test/msw";
import { signedIn, tenantA, TEST_BASE } from "../../test/session";
import type { CallState, Softphone } from "./client";
import { InCallIndicator, coarseDuration } from "./InCallIndicator";
import { SoftphoneProvider, useSoftphone } from "./SoftphoneProvider";

// softphone-call-presence 1.2: the shell's in-call region for a browser
// phone call (identity/sessions "A browser-phone call in progress is
// visible on every page").

class FakeSoftphone implements Softphone {
  delegate: Softphone["delegate"] = { onRegistration() {}, onCall() {} };
  hung = 0;
  registered = false;
  async connect() {
    this.registered = true;
    this.delegate.onRegistration("registered");
  }
  async disconnect() {
    this.delegate.onRegistration("idle");
    this.delegate.onCall("idle");
  }
  async call() {}
  async answer() {}
  async reject() {}
  async hangup() {
    this.hung++;
    this.delegate.onCall("ended");
  }
  mute() {}
  sendDigits() {
    return true;
  }
  callState(state: CallState, remote?: string) {
    this.delegate.onCall(state, remote);
  }
}

// Connected registers the fake as the page's browser phone, as the phone
// page's Connect does, so its call events reach the provider.
function Connected() {
  const { connect } = useSoftphone();
  useEffect(() => {
    void connect({ url: "ws://x", username: "e_1001", password: "p", domain: "d" });
  }, [connect]);
  return null;
}

const webrtc1002 = { extensionId: "e-1002", number: "1002", displayName: "Kitchen", deviceType: "DEVICE_TYPE_WEBRTC", authUsername: "e_1002", registration: "REGISTRATION_STATUS_REGISTERED" };

async function renderAt(path: string, fake: FakeSoftphone, roles = ["TENANT_ADMIN"]) {
  server.use(http.post(`${TEST_BASE}/atsapbx.v1.PbxService/ListExtensions`, () => HttpResponse.json({ extensions: [webrtc1002] })));
  const store = new SessionStore(signedIn({ memberships: [{ ...tenantA, roles }] }));
  const queryClient = new QueryClient({ defaultOptions: { queries: { retry: false } } });
  const clients = createApiClients(createApiTransport({ baseUrl: TEST_BASE, accessToken: store.accessToken, refresh: () => Promise.resolve(false) }));
  const controller = new SessionController(clients.auth, store);
  const router = createMemoryRouter(
    [
      {
        element: (
          <>
            <Connected />
            <InCallIndicator />
            <input aria-label="Notes" />
            <Outlet />
          </>
        ),
        children: [
          { path: "/users", element: <h1>Users</h1> },
          { path: "/phone", element: <h1>Browser phone</h1> },
        ],
      },
    ],
    { initialEntries: [path] },
  );
  render(
    <QueryClientProvider client={queryClient}>
      <ApiProvider clients={clients}>
        <SessionContext.Provider value={controller}>
          <SoftphoneProvider client={fake}>
            <RouterProvider router={router} />
          </SoftphoneProvider>
        </SessionContext.Provider>
      </ApiProvider>
    </QueryClientProvider>,
  );
  await waitFor(() => expect(fake.registered).toBe(true));
  return router;
}

const region = () => screen.queryByRole("region", { name: "Browser phone call" });

afterEach(() => {
  vi.useRealTimers();
  vi.restoreAllMocks();
});

describe("in-call indicator", () => {
  it("shows who, a running duration, Return to call and Hang up", async () => {
    const fake = new FakeSoftphone();
    await renderAt("/users", fake);
    vi.useFakeTimers({ toFake: ["setInterval", "clearInterval", "Date"] });
    act(() => fake.callState("in-call", "e_1002"));

    const r = region();
    if (!r) throw new Error("no in-call region");
    // The engine id is never shown: the directory names the extension.
    expect(await within(r).findByText("In call with 1002 · Kitchen")).toBeInTheDocument();
    expect(r).not.toHaveTextContent("e_1002");
    expect(within(r).getByRole("link", { name: "Return to call" })).toHaveAttribute("href", "/phone");
    expect(within(r).getByRole("button", { name: "Hang up" })).toBeInTheDocument();
    const time = r.querySelector("time");
    expect(time).toHaveTextContent("0:00");

    act(() => {
      vi.advanceTimersByTime(65_000);
    });
    expect(time).toHaveTextContent("1:05");
    expect(time).toHaveAttribute("datetime", "PT65S");
  });

  it("says Calling and offers Cancel before the call is answered", async () => {
    const fake = new FakeSoftphone();
    await renderAt("/users", fake);
    act(() => fake.callState("calling", "1009"));
    const r = region();
    if (!r) throw new Error("no in-call region");
    expect(within(r).getByText("Calling 1009…")).toBeInTheDocument();
    expect(within(r).getByRole("button", { name: "Cancel" })).toBeInTheDocument();
    expect(within(r).queryByRole("button", { name: "Hang up" })).not.toBeInTheDocument();
    expect(r.querySelector("time")).toBeNull();
  });

  it("Hang up ends the call and the region disappears; Cancel ends a call not yet answered", async () => {
    const user = userEvent.setup();
    const fake = new FakeSoftphone();
    await renderAt("/users", fake);
    act(() => fake.callState("in-call", "1002"));
    await user.click(screen.getByRole("button", { name: "Hang up" }));
    expect(fake.hung).toBe(1);
    expect(region()).not.toBeInTheDocument();

    act(() => fake.callState("calling", "1003"));
    await user.click(screen.getByRole("button", { name: "Cancel" }));
    expect(fake.hung).toBe(2);
    expect(region()).not.toBeInTheDocument();
  });

  it("is a labelled region with a polite status, read on a change of state, not every second", async () => {
    const fake = new FakeSoftphone();
    await renderAt("/users", fake);
    vi.useFakeTimers({ toFake: ["setInterval", "clearInterval", "Date"] });
    const status = screen.getByRole("status");
    expect(status).toHaveAttribute("aria-live", "polite");
    expect(status).toHaveTextContent("");

    act(() => fake.callState("calling", "1009"));
    expect(status).toHaveTextContent("Calling 1009…");
    act(() => fake.callState("in-call", "1009"));
    expect(status).toHaveTextContent("In call with 1009");
    const said = status.textContent;

    // The ticking clock is hidden from assistive technology and outside the
    // live status; only a coarse duration, refreshed each minute, is read.
    const r = region();
    if (!r) throw new Error("no in-call region");
    expect(r.querySelector("time")).toHaveAttribute("aria-hidden", "true");
    expect(r).toHaveTextContent("Call time: under a minute");
    act(() => {
      vi.advanceTimersByTime(30_000);
    });
    expect(status.textContent).toBe(said);
    act(() => {
      vi.advanceTimersByTime(31_000);
    });
    expect(status.textContent).toBe(said);
    expect(r).toHaveTextContent("Call time: 1 minute");
    expect(r.querySelector("[aria-live]")).toBeNull();

    // The end is announced once the region has gone.
    act(() => fake.callState("ended", "1009"));
    expect(region()).not.toBeInTheDocument();
    expect(status).toHaveTextContent("Call ended");
  });

  it("does not take focus when it appears, and is operable by keyboard", async () => {
    const user = userEvent.setup();
    const fake = new FakeSoftphone();
    const router = await renderAt("/users", fake);
    const notes = screen.getByRole("textbox", { name: "Notes" });
    notes.focus();
    act(() => fake.callState("in-call", "1002"));
    expect(region()).toBeInTheDocument();
    expect(notes).toHaveFocus();

    // Hang up by keyboard.
    const hangup = screen.getByRole("button", { name: "Hang up" });
    hangup.focus();
    await user.keyboard("{Enter}");
    expect(fake.hung).toBe(1);

    // Return to call by keyboard.
    act(() => fake.callState("in-call", "1002"));
    const back = screen.getByRole("link", { name: "Return to call" });
    // The region sits before the page in tab order: Return to call, then
    // Hang up.
    notes.focus();
    await user.tab({ shift: true });
    expect(screen.getByRole("button", { name: "Hang up" })).toHaveFocus();
    await user.tab({ shift: true });
    expect(back).toHaveFocus();
    back.focus();
    await user.keyboard("{Enter}");
    expect(router.state.location.pathname).toBe("/phone");
    expect(region()).not.toBeInTheDocument();
  });

  it("renders nothing when idle, ringing in, ended, not connected, or on /phone", async () => {
    const fake = new FakeSoftphone();
    const router = await renderAt("/phone", fake);
    expect(region()).not.toBeInTheDocument();
    act(() => fake.callState("in-call", "1002"));
    // The phone page has its own controls; nothing is duplicated there,
    // and nothing is announced.
    expect(region()).not.toBeInTheDocument();
    expect(screen.getByRole("status")).toHaveTextContent("");

    act(() => fake.callState("ended", "1002"));
    await act(() => router.navigate("/users"));
    // A call that ended on the phone page is not announced elsewhere.
    expect(region()).not.toBeInTheDocument();
    expect(screen.getByRole("status")).toHaveTextContent("");
    act(() => fake.callState("idle"));
    expect(region()).not.toBeInTheDocument();
    act(() => fake.callState("incoming", "1002"));
    expect(region()).not.toBeInTheDocument();
  });

  it("names a remote that is not in the directory without showing an engine id", async () => {
    const fake = new FakeSoftphone();
    await renderAt("/users", fake, ["AGENT"]);
    act(() => fake.callState("in-call", "e_deadbeef"));
    expect(region()).toHaveTextContent("In call with Unknown caller");
    act(() => fake.callState("ended"));
    act(() => fake.callState("in-call", "+237600000000"));
    expect(region()).toHaveTextContent("In call with +237600000000");
  });
});

describe("coarse duration", () => {
  it("names the call time in whole minutes", () => {
    expect(coarseDuration(0)).toBe("Call time: under a minute");
    expect(coarseDuration(59)).toBe("Call time: under a minute");
    expect(coarseDuration(60)).toBe("Call time: 1 minute");
    expect(coarseDuration(119)).toBe("Call time: 1 minute");
    expect(coarseDuration(120)).toBe("Call time: 2 minutes");
    expect(coarseDuration(3725)).toBe("Call time: 62 minutes");
  });
});
