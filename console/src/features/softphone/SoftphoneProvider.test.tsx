import { act, fireEvent, render, screen, waitFor, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { http, HttpResponse } from "msw";
import type { ReactNode } from "react";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { createApiClients } from "../../api/clients";
import { createApiTransport } from "../../api/transport";
import { routes } from "../../app/routes";
import { server } from "../../test/msw";
import { renderApp, signedIn, tenantA, tenantB, TEST_BASE } from "../../test/session";
import { SessionContext, SessionController } from "../auth/adapter";
import { SessionStore } from "../auth/session";
import { SipSoftphone } from "./client";
import { SoftphoneProvider, useSoftphone } from "./SoftphoneProvider";
import type { Ringtone } from "./ringtone";

// phones records every SIP client the provider creates and what happened
// to it, in order, next to the server's SignOut (logged by its handler).
// hold, when set, keeps a disconnect pending: the unregister still in
// flight. connectHold does the same for a connect: the registration still
// in flight. failDisconnect makes the unregister reject (the WebSocket is
// already gone); failAfterHold makes a held connect fail once released.
type Delegate = { onRegistration(state: string, error?: string): void; onCall(state: string, remote?: string, error?: string): void };
interface Recorded {
  delegate: Delegate;
  connection: { password: string; number?: string } | null;
  connects: number;
  disconnects: number;
}
const phones = vi.hoisted(() => ({
  instances: [] as Recorded[],
  log: [] as string[],
  hold: null as Promise<void> | null,
  connectHold: null as Promise<void> | null,
  failDisconnect: false,
  failAfterHold: false,
  sent: [] as string[],
  sendOk: true,
}));

// The dynamic import is mocked so the provider's lazy SIP.js loading and
// its failure paths are testable without a browser or an engine. The app
// routes' own SoftphoneProvider loads this mock too.
vi.mock("./client", () => {
  class MockClient {
    delegate: Delegate = { onRegistration() {}, onCall() {} };
    connection: { password: string; number?: string } | null = null;
    connects = 0;
    disconnects = 0;
    constructor() {
      phones.instances.push(this);
    }
    async connect(c: { password: string; number?: string }) {
      if (c.password === "fail") throw new Error("sip failed");
      if (phones.connectHold) await phones.connectHold;
      if (phones.failAfterHold) throw new Error("sip failed while registering");
      this.connects++;
      this.connection = c;
      phones.log.push("connect");
      this.delegate.onRegistration("registered");
    }
    async disconnect() {
      this.disconnects++;
      phones.log.push("disconnect");
      if (phones.hold) await phones.hold;
      this.connection = null;
      if (phones.failDisconnect) throw new Error("unregister failed");
      this.delegate.onRegistration("idle");
      this.delegate.onCall("idle");
    }
    async call() {}
    async answer() {}
    async reject() {}
    async hangup() {}
    mute() {}
    sendDigits(digits: string) {
      if (!phones.sendOk) return false;
      phones.sent.push(digits);
      return true;
    }
  }
  return { SipSoftphone: MockClient };
});

beforeEach(() => {
  phones.instances.length = 0;
  phones.log.length = 0;
  phones.hold = null;
  phones.connectHold = null;
  phones.failDisconnect = false;
  phones.failAfterHold = false;
  phones.sent.length = 0;
  phones.sendOk = true;
});
afterEach(() => {
  vi.useRealTimers();
  vi.restoreAllMocks();
});

// withSession gives the provider the signed-in session it reads.
function withSession(children: ReactNode, store = new SessionStore(signedIn())) {
  const clients = createApiClients(createApiTransport({ baseUrl: TEST_BASE, accessToken: store.accessToken, refresh: () => Promise.resolve(false) }));
  const controller = new SessionController(clients.auth, store);
  return <SessionContext.Provider value={controller}>{children}</SessionContext.Provider>;
}

function Probe() {
  const phone = useSoftphone();
  return (
    <div>
      <p>{phone.registration}</p>
      <p>{phone.error ?? "no-error"}</p>
      <button type="button" onClick={() => void phone.connect({ url: "ws://x", username: "u", password: "p", domain: "d" })}>
        connect
      </button>
      <button type="button" onClick={() => void phone.connect({ url: "ws://x", username: "u", password: "fail", domain: "d" })}>
        fail
      </button>
      <button type="button" onClick={() => void phone.disconnect()}>
        disconnect
      </button>
    </div>
  );
}

describe("softphone provider", () => {
  it("loads the SIP client lazily, connects and disconnects", async () => {
    const user = userEvent.setup();
    render(
      withSession(
        <SoftphoneProvider>
          <Probe />
        </SoftphoneProvider>,
      ),
    );
    await user.click(screen.getByRole("button", { name: "connect" }));
    expect(await screen.findByText("registered")).toBeInTheDocument();
    await user.click(screen.getByRole("button", { name: "disconnect" }));
    expect(await screen.findByText("idle")).toBeInTheDocument();
  });

  it("reports a client that cannot connect", async () => {
    const user = userEvent.setup();
    render(
      withSession(
        <SoftphoneProvider>
          <Probe />
        </SoftphoneProvider>,
      ),
    );
    await user.click(screen.getByRole("button", { name: "fail" }));
    expect(await screen.findByText("error")).toBeInTheDocument();
    expect(screen.getByText("The browser phone could not connect. Check the extension password and signalling address.")).toBeInTheDocument();
  });

  it("clears the error on disconnect", async () => {
    const user = userEvent.setup();
    render(
      withSession(
        <SoftphoneProvider>
          <Probe />
        </SoftphoneProvider>,
      ),
    );
    await user.click(screen.getByRole("button", { name: "fail" }));
    expect(await screen.findByText("error")).toBeInTheDocument();
    await user.click(screen.getByRole("button", { name: "disconnect" }));
    expect(await screen.findByText("idle")).toBeInTheDocument();
    expect(screen.getByText("no-error")).toBeInTheDocument();
  });
});

// --- a connect that outlives its scope (console-review-fixes 4.1 review):
// the tenant changes while SIP.js is still loading, or while the client is
// still registering. The connect must not publish state or stay connected
// under the new tenant.

describe("softphone connect races a scope change", () => {
  const inTenantB = () =>
    signedIn({
      access: { token: "tok-b", expiresAt: null, tenantId: tenantB.tenantId, principalId: tenantB.principalId },
      memberships: [tenantA, tenantB],
    });

  it("abandons a connect whose tenant changed while SIP.js loaded", async () => {
    const user = userEvent.setup();
    const store = new SessionStore(signedIn({ memberships: [tenantA, tenantB] }));
    let loaded!: (phone: SipSoftphone) => void;
    const load = vi.fn<() => Promise<SipSoftphone>>(
      () =>
        new Promise<SipSoftphone>((r) => {
          loaded = r;
        }),
    );
    render(
      withSession(
        <SoftphoneProvider load={load}>
          <Probe />
        </SoftphoneProvider>,
        store,
      ),
    );
    await user.click(screen.getByRole("button", { name: "connect" }));
    expect(load).toHaveBeenCalledTimes(1);

    // The tenant changes before the import resolves.
    act(() => store.set(inTenantB()));
    const phone = new SipSoftphone() as unknown as Recorded;
    await act(async () => {
      loaded(phone as unknown as SipSoftphone);
    });
    await settle();

    // Never connected, nothing published, no password held.
    expect(phone.connects).toBe(0);
    expect(phone.connection).toBeNull();
    expect(screen.getByText("idle")).toBeInTheDocument();
    expect(screen.getByText("no-error")).toBeInTheDocument();
  });

  it("ends a connect whose tenant changed while it registered", async () => {
    const user = userEvent.setup();
    const store = new SessionStore(signedIn({ memberships: [tenantA, tenantB] }));
    let registered!: () => void;
    phones.connectHold = new Promise<void>((r) => {
      registered = r;
    });
    render(
      withSession(
        <SoftphoneProvider>
          <Probe />
        </SoftphoneProvider>,
        store,
      ),
    );
    await user.click(screen.getByRole("button", { name: "connect" }));
    await settle();
    const phone = phones.instances.at(-1);
    if (!phone) throw new Error("no SIP client was created");

    // The tenant changes while the registration is in flight, then it
    // completes.
    act(() => store.set(inTenantB()));
    await act(async () => {
      registered();
    });
    await settle();

    // The late "registered" is not shown, and the client is disconnected.
    expect(screen.getByText("idle")).toBeInTheDocument();
    expect(phone.connection).toBeNull();
    expect(phone.disconnects).toBeGreaterThanOrEqual(1);
    expect(phones.log.at(-1)).toBe("disconnect");
  });

  // identity/sessions: Switching tenant disconnects the phone. The
  // registration fails after the tenant changed, and ending the stale
  // client fails too: the old tenant's failure is not shown in the new one.
  it("shows no error when a connect whose tenant changed fails and its unregister fails", async () => {
    const user = userEvent.setup();
    const store = new SessionStore(signedIn({ memberships: [tenantA, tenantB] }));
    let registered!: () => void;
    phones.connectHold = new Promise<void>((r) => {
      registered = r;
    });
    render(
      withSession(
        <SoftphoneProvider>
          <Probe />
        </SoftphoneProvider>,
        store,
      ),
    );
    await user.click(screen.getByRole("button", { name: "connect" }));
    await settle();
    const phone = phones.instances.at(-1);
    if (!phone) throw new Error("no SIP client was created");

    act(() => store.set(inTenantB()));
    phones.failAfterHold = true;
    phones.failDisconnect = true;
    await act(async () => {
      registered();
    });
    await settle();

    expect(phone.connects).toBe(0);
    expect(phone.disconnects).toBeGreaterThanOrEqual(1);
    expect(screen.getByText("idle")).toBeInTheDocument();
    expect(screen.getByText("no-error")).toBeInTheDocument();
  });
});

// --- identity/sessions: the browser phone ends with the session or the
// tenant (console-review-fixes 4.1, design 7). These render the app's own
// routes, so the provider, Account's Sign out and the tenant switch are
// the real ones; only the SIP client is the mock above.

const auth = (method: string) => `${TEST_BASE}/atsapbx.v1.AuthService/${method}`;
const EXTENSIONS_URL = `${TEST_BASE}/atsapbx.v1.PbxService/ListExtensions`;
const wireMember = (m: typeof tenantA) => ({ tenantId: m.tenantId, tenantName: m.tenantName, principalId: m.principalId, roles: m.roles });
const ext = (id: string, number: string, displayName: string) => ({
  extensionId: id,
  number,
  displayName,
  deviceType: "DEVICE_TYPE_WEBRTC",
  authUsername: `e_${number}`,
  registration: "REGISTRATION_STATUS_REGISTERED",
});
// ENDS_CALL is the confirmation's meaning: it says the call will end.
const ENDS_CALL = expect.stringMatching(/end.*call/i);

// Each tenant sees only its own WEBRTC extension: tenant A 1001, tenant B
// (token tok-b) 3001.
function rigHandlers() {
  server.use(
    http.post(EXTENSIONS_URL, ({ request }) =>
      HttpResponse.json({
        extensions: request.headers.get("authorization")?.includes("tok-b") ? [ext("e-3001", "3001", "Globex desk")] : [ext("e-1001", "1001", "Reception")],
      }),
    ),
    http.post(auth("SignOut"), () => {
      phones.log.push("SignOut");
      return HttpResponse.json({});
    }),
    http.post(auth("RefreshSession"), async ({ request }) => {
      const body = (await request.json()) as { tenantId?: string };
      if (body.tenantId === tenantB.tenantId) {
        return HttpResponse.json({
          access: { token: "tok-b", tenantId: tenantB.tenantId, principalId: tenantB.principalId, expiresAt: "2030-01-01T00:00:00Z" },
          memberships: [wireMember(tenantA), wireMember(tenantB)],
        });
      }
      return HttpResponse.json({ code: "unauthenticated", message: "session ended" }, { status: 401 });
    }),
  );
}

// connect1001 registers tenant A's extension 1001 from the Browser phone
// page and returns the SIP client that did it.
async function connect1001(user: ReturnType<typeof userEvent.setup>): Promise<Recorded> {
  const select = await screen.findByLabelText("WEBRTC extension");
  await within(select).findByRole("option", { name: "1001 · Reception" });
  await user.type(screen.getByLabelText("SIP password"), "secret");
  await user.click(screen.getByRole("button", { name: "Connect" }));
  expect(await screen.findByText("Registered as 1001")).toBeInTheDocument();
  const phone = phones.instances.at(-1);
  if (!phone) throw new Error("no SIP client was created");
  return phone;
}

// settle lets pending promises and requests run without advancing past
// any two-second timeout.
async function settle(ms = 50) {
  await act(async () => {
    await new Promise((r) => setTimeout(r, ms));
  });
}

describe("softphone follows the session", () => {
  it("disconnects the phone when the session signs out", async () => {
    rigHandlers();
    const confirm = vi.spyOn(window, "confirm").mockReturnValue(true);
    const user = userEvent.setup();
    const { router, store } = renderApp(routes, "/phone");
    const phone = await connect1001(user);

    await act(() => router.navigate("/account"));
    await user.click(await screen.findByRole("button", { name: "Sign out" }));
    expect(await screen.findByText("You have signed out")).toBeInTheDocument();

    // Hung up, unregistered, and the client no longer holds the password.
    expect(phone.disconnects).toBe(1);
    expect(phone.connection).toBeNull();
    // No call was in progress, so nobody was asked.
    expect(confirm).not.toHaveBeenCalled();

    // The next person in this browser sees a disconnected phone.
    act(() => store.set(signedIn()));
    await act(() => router.navigate("/phone"));
    expect(await screen.findByLabelText("SIP password")).toHaveValue("");
    expect(screen.queryByText(/Registered as/)).not.toBeInTheDocument();
    expect(screen.getByRole("link", { name: "Browser phone" })).toBeInTheDocument();
  });

  it("awaits the disconnect before the server sign-out, and signs out anyway after 2 s", async () => {
    rigHandlers();
    const user = userEvent.setup();

    // 1. The unregister is still in flight: SignOut waits for it.
    let release!: () => void;
    const first = renderApp(routes, "/phone");
    await connect1001(user);
    await act(() => first.router.navigate("/account"));
    phones.hold = new Promise<void>((r) => {
      release = r;
    });
    await user.click(await screen.findByRole("button", { name: "Sign out" }));
    await settle();
    expect(phones.log).toEqual(["connect", "disconnect"]);
    act(() => release());
    expect(await screen.findByText("You have signed out")).toBeInTheDocument();
    expect(phones.log).toEqual(["connect", "disconnect", "SignOut"]);
    first.unmount();

    // 2. The unregister never finishes: after 2 s the person is signed
    // out anyway.
    phones.log.length = 0;
    phones.hold = new Promise<void>(() => {});
    const second = renderApp(routes, "/phone");
    await connect1001(user);
    await act(() => second.router.navigate("/account"));
    const signOut = await screen.findByRole("button", { name: "Sign out" });
    vi.useFakeTimers({ toFake: ["setTimeout", "clearTimeout"] });
    fireEvent.click(signOut);
    await act(() => vi.advanceTimersByTimeAsync(1900));
    expect(phones.log).toEqual(["connect", "disconnect"]);
    expect(second.store.get().status).toBe("signed-in");
    await act(() => vi.advanceTimersByTimeAsync(200));
    vi.useRealTimers();
    expect(await screen.findByText("You have signed out")).toBeInTheDocument();
    expect(phones.log).toEqual(["connect", "disconnect", "SignOut"]);
  });

  it("disconnects when the tenant changes and shows no extension from the old tenant", async () => {
    rigHandlers();
    const confirm = vi.spyOn(window, "confirm").mockReturnValue(true);
    const user = userEvent.setup();
    const { router, store } = renderApp(routes, "/phone", signedIn({ memberships: [tenantA, tenantB] }));
    const phone = await connect1001(user);

    await user.click(screen.getByRole("link", { name: "Switch tenant" }));
    await user.click(await screen.findByRole("button", { name: /Globex/ }));
    expect(await screen.findByRole("heading", { level: 1, name: "Overview" })).toBeInTheDocument();
    expect(store.get().access?.tenantId).toBe(tenantB.tenantId);

    // Tenant A's registration ended, without asking (no call).
    await waitFor(() => expect(phone.disconnects).toBe(1));
    expect(phone.connection).toBeNull();
    expect(confirm).not.toHaveBeenCalled();

    // In tenant B the phone is disconnected, offers B's extension, and
    // shows nothing of A's.
    await act(() => router.navigate("/phone"));
    const select = await screen.findByLabelText("WEBRTC extension");
    await within(select).findByRole("option", { name: "3001 · Globex desk" });
    expect(screen.getByLabelText("SIP password")).toHaveValue("");
    expect(screen.queryByText(/Registered as/)).not.toBeInTheDocument();
    expect(screen.getByRole("link", { name: "Browser phone" })).toBeInTheDocument();
    expect(document.body.textContent).not.toContain("1001");

    // It does not reconnect until the person connects again.
    await settle();
    expect(phones.instances.reduce((n, p) => n + p.connects, 0)).toBe(1);
  });

  it("ignores the old tenant's unregister finishing after the phone reconnected in the new tenant", async () => {
    rigHandlers();
    const user = userEvent.setup();
    const { router } = renderApp(routes, "/phone", signedIn({ memberships: [tenantA, tenantB] }));
    const old = await connect1001(user);

    // Tenant A's unregister is slow to finish.
    let release!: () => void;
    phones.hold = new Promise<void>((r) => {
      release = r;
    });
    await user.click(screen.getByRole("link", { name: "Switch tenant" }));
    await user.click(await screen.findByRole("button", { name: /Globex/ }));
    expect(await screen.findByRole("heading", { level: 1, name: "Overview" })).toBeInTheDocument();
    await waitFor(() => expect(old.disconnects).toBe(1));

    // The person connects tenant B's extension before it finishes.
    await act(() => router.navigate("/phone"));
    const select = await screen.findByLabelText("WEBRTC extension");
    await within(select).findByRole("option", { name: "3001 · Globex desk" });
    await user.type(screen.getByLabelText("SIP password"), "secret");
    await user.click(screen.getByRole("button", { name: "Connect" }));
    expect(await screen.findByText("Registered as 3001")).toBeInTheDocument();

    // Tenant A's unregister completes: tenant B's phone stays registered.
    act(() => release());
    await settle();
    expect(old.connection).toBeNull();
    expect(screen.getByText("Registered as 3001")).toBeInTheDocument();
  });

  it("asks before Sign out or Switch tenant ends a call; declining keeps the call and session", async () => {
    rigHandlers();
    const user = userEvent.setup();
    const { router, store } = renderApp(routes, "/phone", signedIn({ memberships: [tenantA, tenantB] }));
    const phone = await connect1001(user);
    act(() => phone.delegate.onCall("in-call", "1002"));
    expect(await screen.findByText("In call with 1002")).toBeInTheDocument();
    const confirm = vi.spyOn(window, "confirm").mockReturnValue(false);

    // Sign out, declined.
    await act(() => router.navigate("/account"));
    await user.click(await screen.findByRole("button", { name: "Sign out" }));
    expect(confirm).toHaveBeenCalledTimes(1);
    expect(confirm).toHaveBeenLastCalledWith(ENDS_CALL);
    await settle();
    expect(phones.log).toEqual(["connect"]);
    expect(phone.disconnects).toBe(0);
    expect(store.get().status).toBe("signed-in");
    expect(router.state.location.pathname).toBe("/account");
    expect(screen.getByRole("button", { name: "Sign out" })).toBeEnabled();
    expect(screen.getByRole("link", { name: "Phone: in call" })).toBeInTheDocument();

    // Switch tenant, declined.
    await user.click(screen.getByRole("link", { name: "Switch tenant" }));
    expect(confirm).toHaveBeenCalledTimes(2);
    expect(confirm).toHaveBeenLastCalledWith(ENDS_CALL);
    await settle();
    expect(router.state.location.pathname).toBe("/account");
    expect(store.get().access?.tenantId).toBe(tenantA.tenantId);
    expect(phones.log).toEqual(["connect"]);
    expect(phone.disconnects).toBe(0);
    expect(screen.getByRole("link", { name: "Phone: in call" })).toBeInTheDocument();

    // Sign out, accepted: the call ends and the person is signed out.
    confirm.mockReturnValue(true);
    await user.click(screen.getByRole("button", { name: "Sign out" }));
    expect(await screen.findByText("You have signed out")).toBeInTheDocument();
    expect(phones.log).toEqual(["connect", "disconnect", "SignOut"]);
  });

  it("disconnects without asking when the session expires", async () => {
    rigHandlers();
    const user = userEvent.setup();
    const { controller, router } = renderApp(routes, "/phone");
    const phone = await connect1001(user);
    act(() => phone.delegate.onCall("in-call", "1002"));
    expect(await screen.findByText("In call with 1002")).toBeInTheDocument();
    const confirm = vi.spyOn(window, "confirm").mockReturnValue(false);

    // The server will no longer renew the session.
    await act(async () => {
      await controller.refresh();
    });
    await waitFor(() => expect(router.state.location.pathname).toBe("/sign-in"));

    await waitFor(() => expect(phone.disconnects).toBe(1));
    expect(phone.connection).toBeNull();
    expect(confirm).not.toHaveBeenCalled();
  });
});

// The unregister can fail (the SIP WebSocket is already closed). Each way
// out of the session still completes, the client still forgets its
// password, and the failure is not left unhandled.
describe("softphone follows the session when the unregister fails", () => {
  // identity/sessions: Signing out unregisters the phone.
  it("signs out when the unregister fails", async () => {
    rigHandlers();
    const user = userEvent.setup();
    const { router, store } = renderApp(routes, "/phone");
    const phone = await connect1001(user);
    phones.failDisconnect = true;

    await act(() => router.navigate("/account"));
    await user.click(await screen.findByRole("button", { name: "Sign out" }));
    expect(await screen.findByText("You have signed out")).toBeInTheDocument();
    expect(phones.log).toEqual(["connect", "disconnect", "SignOut"]);
    expect(phone.connection).toBeNull();
    expect(store.get().status).not.toBe("signed-in");
  });

  // identity/sessions: Switching tenant disconnects the phone; Leaving
  // during a call is confirmed (accepted here, so the switch ends the call).
  it("switches tenant from a call when the old tenant's unregister fails", async () => {
    rigHandlers();
    const user = userEvent.setup();
    const { router, store } = renderApp(routes, "/phone", signedIn({ memberships: [tenantA, tenantB] }));
    const phone = await connect1001(user);
    act(() => phone.delegate.onCall("in-call", "1002"));
    expect(await screen.findByText("In call with 1002")).toBeInTheDocument();
    const confirm = vi.spyOn(window, "confirm").mockReturnValue(true);
    phones.failDisconnect = true;

    await user.click(screen.getByRole("link", { name: "Switch tenant" }));
    expect(confirm).toHaveBeenCalledWith(ENDS_CALL);
    await user.click(await screen.findByRole("button", { name: /Globex/ }));
    expect(await screen.findByRole("heading", { level: 1, name: "Overview" })).toBeInTheDocument();
    expect(store.get().access?.tenantId).toBe(tenantB.tenantId);
    await waitFor(() => expect(phone.disconnects).toBe(1));
    expect(phone.connection).toBeNull();

    await act(() => router.navigate("/phone"));
    await within(await screen.findByLabelText("WEBRTC extension")).findByRole("option", { name: "3001 · Globex desk" });
    expect(screen.queryByText(/Registered as/)).not.toBeInTheDocument();
    expect(screen.queryByText(/could not/i)).not.toBeInTheDocument();
  });

  // identity/sessions: An expired session ends the phone.
  it("ends the phone when the session expires and the unregister fails", async () => {
    rigHandlers();
    const user = userEvent.setup();
    const { controller, router } = renderApp(routes, "/phone");
    const phone = await connect1001(user);
    phones.failDisconnect = true;

    await act(async () => {
      await controller.refresh();
    });
    await waitFor(() => expect(router.state.location.pathname).toBe("/sign-in"));
    await waitFor(() => expect(phone.disconnects).toBe(1));
    expect(phone.connection).toBeNull();
  });
});

// --- softphone-call-presence 1.1: the provider says when the call was
// answered, so the shell's in-call region keeps its timer across pages.

function CallProbe() {
  const phone = useSoftphone();
  return (
    <div>
      <p data-testid="call">{phone.call}</p>
      <p data-testid="remote">{phone.remote ?? "nobody"}</p>
      <p data-testid="answered">{phone.answeredAt === null ? "unanswered" : String(phone.answeredAt)}</p>
      <button type="button" onClick={() => void phone.connect({ url: "ws://x", username: "u", password: "p", domain: "d" })}>
        connect
      </button>
      <button type="button" onClick={() => void phone.disconnect()}>
        disconnect
      </button>
      <button type="button" onClick={phone.dismiss}>
        dismiss
      </button>
    </div>
  );
}

describe("softphone answeredAt", () => {
  async function connected() {
    const user = userEvent.setup();
    render(
      withSession(
        <SoftphoneProvider>
          <CallProbe />
        </SoftphoneProvider>,
      ),
    );
    await user.click(screen.getByRole("button", { name: "connect" }));
    await waitFor(() => expect(phones.instances.at(-1)?.connects).toBe(1));
    const phone = phones.instances.at(-1);
    if (!phone) throw new Error("no SIP client was created");
    return { user, phone };
  }
  const answered = () => screen.getByTestId("answered").textContent;

  it("is null while calling and set, with who, on the first in-call", async () => {
    const { phone } = await connected();
    const now = vi.spyOn(Date, "now").mockReturnValue(1_000);
    act(() => phone.delegate.onCall("calling", "1002"));
    expect(screen.getByTestId("call")).toHaveTextContent("calling");
    expect(screen.getByTestId("remote")).toHaveTextContent("1002");
    expect(answered()).toBe("unanswered");

    now.mockReturnValue(5_000);
    act(() => phone.delegate.onCall("in-call", "1002"));
    expect(screen.getByTestId("call")).toHaveTextContent("in-call");
    expect(screen.getByTestId("remote")).toHaveTextContent("1002");
    expect(answered()).toBe("5000");

    // A repeated in-call (a re-INVITE) keeps the moment it was answered.
    now.mockReturnValue(9_000);
    act(() => phone.delegate.onCall("in-call", "1002"));
    expect(answered()).toBe("5000");
  });

  it("is set when an incoming call is answered", async () => {
    const { phone } = await connected();
    vi.spyOn(Date, "now").mockReturnValue(7_000);
    act(() => phone.delegate.onCall("incoming", "1003"));
    expect(answered()).toBe("unanswered");
    act(() => phone.delegate.onCall("in-call", "1003"));
    expect(answered()).toBe("7000");
  });

  it("is cleared when the call ends, and a new call starts its own clock", async () => {
    const { phone } = await connected();
    const now = vi.spyOn(Date, "now").mockReturnValue(2_000);
    act(() => phone.delegate.onCall("in-call", "1002"));
    expect(answered()).toBe("2000");
    act(() => phone.delegate.onCall("ended", "1002"));
    expect(answered()).toBe("unanswered");

    now.mockReturnValue(8_000);
    act(() => phone.delegate.onCall("in-call", "1004"));
    expect(answered()).toBe("8000");
    act(() => phone.delegate.onCall("idle"));
    expect(answered()).toBe("unanswered");
  });

  it("is cleared by dismiss and by disconnect", async () => {
    const { user, phone } = await connected();
    vi.spyOn(Date, "now").mockReturnValue(3_000);
    act(() => phone.delegate.onCall("in-call", "1002"));
    expect(answered()).toBe("3000");
    await user.click(screen.getByRole("button", { name: "dismiss" }));
    expect(answered()).toBe("unanswered");

    act(() => phone.delegate.onCall("in-call", "1002"));
    expect(answered()).toBe("3000");
    await user.click(screen.getByRole("button", { name: "disconnect" }));
    await waitFor(() => expect(answered()).toBe("unanswered"));
    expect(screen.getByTestId("remote")).toHaveTextContent("nobody");
  });
});

// --- softphone-call-presence 1.2: the app shell carries the in-call
// region on every page but the phone page.

describe("the shell's in-call region", () => {
  it("follows a browser call onto other pages, not the phone page, and hangs it up", async () => {
    rigHandlers();
    const user = userEvent.setup();
    const { router } = renderApp(routes, "/phone");
    const phone = await connect1001(user);
    const hangup = vi.spyOn(phone as unknown as { hangup(): Promise<void> }, "hangup").mockImplementation(async () => {
      phone.delegate.onCall("ended");
    });
    act(() => phone.delegate.onCall("in-call", "1002"));
    expect(await screen.findByText("In call with 1002")).toBeInTheDocument();
    expect(screen.queryByRole("region", { name: "Browser phone call" })).not.toBeInTheDocument();

    await act(() => router.navigate("/users"));
    const region = await screen.findByRole("region", { name: "Browser phone call" });
    expect(within(region).getByText("In call with 1002")).toBeInTheDocument();
    // The top-bar entry stays as the way back and the incoming-call cue.
    expect(screen.getByRole("link", { name: "Phone: in call" })).toBeInTheDocument();

    await user.click(within(region).getByRole("button", { name: "Hang up" }));
    expect(hangup).toHaveBeenCalledTimes(1);
    expect(screen.queryByRole("region", { name: "Browser phone call" })).not.toBeInTheDocument();
  });
});

// --- softphone-call-presence 2.1: closing or reloading the page ends a
// browser call best-effort, with no prompt (OQ-2: also on bfcache).

describe("leaving the page during a call", () => {
  async function start() {
    rigHandlers();
    const user = userEvent.setup();
    const view = renderApp(routes, "/phone");
    const phone = await connect1001(user);
    const hangup = vi.spyOn(phone as unknown as { hangup(): Promise<void> }, "hangup").mockResolvedValue();
    return { phone, hangup, ...view };
  }

  it("ends the call once on pagehide, however it is persisted, and never prompts", async () => {
    const { phone, hangup } = await start();
    act(() => phone.delegate.onCall("in-call", "1002"));
    await screen.findByText("In call with 1002");
    const before = new Event("beforeunload", { cancelable: true });
    window.dispatchEvent(before);
    expect(before.defaultPrevented).toBe(false);
    const hide = new PageTransitionEvent("pagehide", { persisted: true });
    window.dispatchEvent(hide);
    expect(hangup).toHaveBeenCalledTimes(1);
    // A second event of the same leave does not hang up twice.
    window.dispatchEvent(new PageTransitionEvent("pagehide", { persisted: false }));
    expect(hangup).toHaveBeenCalledTimes(1);
  });

  it("registers no page listener while idle, and drops it when the call ends", async () => {
    const { phone, hangup } = await start();
    window.dispatchEvent(new PageTransitionEvent("pagehide"));
    expect(hangup).not.toHaveBeenCalled();
    act(() => phone.delegate.onCall("in-call", "1002"));
    await screen.findByText("In call with 1002");
    act(() => phone.delegate.onCall("ended"));
    window.dispatchEvent(new PageTransitionEvent("pagehide"));
    expect(hangup).not.toHaveBeenCalled();
  });

  it("removes its listeners on unmount", async () => {
    const { phone, hangup, unmount } = await start();
    act(() => phone.delegate.onCall("in-call", "1002"));
    await screen.findByText("In call with 1002");
    unmount();
    window.dispatchEvent(new PageTransitionEvent("pagehide"));
    expect(hangup).not.toHaveBeenCalled();
  });
});

// --- softphone-keypad-ringtone 1.2: the provider forwards digits to the
// client and keeps the digits sent for the current call.

function DigitsProbe() {
  const phone = useSoftphone();
  return (
    <div>
      <p data-testid="digits">[{phone.digits}]</p>
      <button
        type="button"
        onClick={() =>
          void phone.connect({
            url: "ws://x",
            username: "u",
            password: "p",
            domain: "d",
          })
        }
      >
        connect
      </button>
      <button type="button" onClick={() => void phone.disconnect()}>
        disconnect
      </button>
      <button type="button" onClick={phone.dismiss}>
        dismiss
      </button>
      {["5", "*", "#"].map((d) => (
        <button key={d} type="button" onClick={() => phone.sendDigits(d)}>
          send {d}
        </button>
      ))}
      <button type="button" onClick={() => screen.getByTestId("result").setAttribute("data-r", String(phone.sendDigits("x")))}>
        send x
      </button>
      <p data-testid="result" />
    </div>
  );
}

describe("softphone digits", () => {
  async function connected() {
    const user = userEvent.setup();
    render(
      withSession(
        <SoftphoneProvider>
          <DigitsProbe />
        </SoftphoneProvider>,
      ),
    );
    await user.click(screen.getByRole("button", { name: "connect" }));
    await waitFor(() => expect(phones.instances.at(-1)?.connects).toBe(1));
    const phone = phones.instances.at(-1);
    if (!phone) throw new Error("no SIP client was created");
    return { user, phone };
  }
  const digits = () => screen.getByTestId("digits").textContent;

  it("forwards each digit to the client and lists the ones sent, in order", async () => {
    const { user, phone } = await connected();
    expect(digits()).toBe("[]");
    act(() => phone.delegate.onCall("in-call", "1002"));
    await user.click(screen.getByRole("button", { name: "send 5" }));
    await user.click(screen.getByRole("button", { name: "send *" }));
    await user.click(screen.getByRole("button", { name: "send #" }));
    expect(phones.sent).toEqual(["5", "*", "#"]);
    expect(digits()).toBe("[5*#]");
  });

  it("does not list a digit the client refused, and returns false", async () => {
    const { user, phone } = await connected();
    act(() => phone.delegate.onCall("in-call", "1002"));
    phones.sendOk = false;
    await user.click(screen.getByRole("button", { name: "send 5" }));
    expect(digits()).toBe("[]");
    await user.click(screen.getByRole("button", { name: "send x" }));
    expect(screen.getByTestId("result")).toHaveAttribute("data-r", "false");
  });

  it("keeps the list across a repeated in-call and clears it when the call ends, goes idle, is dismissed or disconnected", async () => {
    const { user, phone } = await connected();
    act(() => phone.delegate.onCall("in-call", "1002"));
    await user.click(screen.getByRole("button", { name: "send 5" }));
    act(() => phone.delegate.onCall("in-call", "1002"));
    expect(digits()).toBe("[5]");
    act(() => phone.delegate.onCall("ended", "1002"));
    expect(digits()).toBe("[]");

    act(() => phone.delegate.onCall("in-call", "1003"));
    await user.click(screen.getByRole("button", { name: "send *" }));
    expect(digits()).toBe("[*]");
    act(() => phone.delegate.onCall("idle"));
    expect(digits()).toBe("[]");

    act(() => phone.delegate.onCall("in-call", "1003"));
    await user.click(screen.getByRole("button", { name: "send #" }));
    await user.click(screen.getByRole("button", { name: "dismiss" }));
    expect(digits()).toBe("[]");

    act(() => phone.delegate.onCall("in-call", "1003"));
    await user.click(screen.getByRole("button", { name: "send 5" }));
    await user.click(screen.getByRole("button", { name: "disconnect" }));
    await waitFor(() => expect(digits()).toBe("[]"));
  });

  it("returns false with no client", () => {
    let result: boolean | null = null;
    function Lone() {
      const phone = useSoftphone();
      return (
        <button type="button" onClick={() => (result = phone.sendDigits("1"))}>
          lone
        </button>
      );
    }
    render(
      withSession(
        <SoftphoneProvider>
          <Lone />
        </SoftphoneProvider>,
      ),
    );
    act(() => screen.getByRole("button", { name: "lone" }).click());
    expect(result).toBe(false);
  });
});

// --- softphone-keypad-ringtone 3.2: the provider rings while a call is
// incoming, stops on any other state and on unmount, unlocks audio on the
// first gesture only, and keeps the mute preference in localStorage.
describe("softphone ringtone", () => {
  function spy(): Ringtone & { log: string[] } {
    const log: string[] = [];
    return {
      log,
      start: () => void log.push("start"),
      stop: () => void log.push("stop"),
      unlock: () => void log.push("unlock"),
      setMuted: (m) => void log.push(`muted:${m}`),
      state: () => "ready",
    };
  }
  function Muted() {
    const phone = useSoftphone();
    return (
      <div>
        <p data-testid="muted">{String(phone.ringtoneMuted)}</p>
        <button type="button" onClick={() => phone.setRingtoneMuted(!phone.ringtoneMuted)}>
          toggle
        </button>
        <button type="button" onClick={() => void phone.connect({ url: "ws://x", username: "u", password: "p", domain: "d" })}>
          connect
        </button>
      </div>
    );
  }
  async function connected(ring: Ringtone, ui: ReactNode = <Muted />) {
    const view = render(withSession(<SoftphoneProvider ringtone={ring}>{ui}</SoftphoneProvider>));
    await userEvent.setup().click(screen.getByRole("button", { name: "connect" }));
    await waitFor(() => expect(phones.instances).toHaveLength(1));
    return { view, phone: phones.instances[0]! };
  }
  beforeEach(() => localStorage.clear());
  afterEach(() => localStorage.clear());

  it("rings on incoming and stops on every other state", async () => {
    const ring = spy();
    const { phone } = await connected(ring);
    act(() => phone.delegate.onCall("incoming", "1003"));
    expect(ring.log.filter((l) => l === "start")).toHaveLength(1);
    for (const state of ["in-call", "ended", "idle", "calling"] as const) {
      act(() => phone.delegate.onCall("idle"));
      ring.log.length = 0;
      act(() => phone.delegate.onCall("incoming", "1003"));
      expect(ring.log).toContain("start");
      act(() => phone.delegate.onCall(state, "1003"));
      expect(ring.log.at(-1)).toBe("stop");
    }
  });

  it("stops on unmount while ringing", async () => {
    const ring = spy();
    const { view, phone } = await connected(ring);
    act(() => phone.delegate.onCall("incoming", "1003"));
    ring.log.length = 0;
    view.unmount();
    expect(ring.log).toContain("stop");
  });

  it("unlocks on the first pointerdown or keydown only, then removes the listener", () => {
    const ring = spy();
    render(withSession(<SoftphoneProvider ringtone={ring}>{null}</SoftphoneProvider>));
    expect(ring.log).not.toContain("unlock");
    fireEvent.keyDown(window, { key: "a" });
    fireEvent.pointerDown(window);
    fireEvent.keyDown(window, { key: "b" });
    expect(ring.log.filter((l) => l === "unlock")).toHaveLength(1);
  });

  it("removes the gesture listener on unmount without a gesture", () => {
    const ring = spy();
    const { unmount } = render(withSession(<SoftphoneProvider ringtone={ring}>{null}</SoftphoneProvider>));
    unmount();
    fireEvent.pointerDown(window);
    expect(ring.log).not.toContain("unlock");
  });

  it("reads and writes the mute preference, applying it at once", async () => {
    localStorage.setItem("atsap.phone.ringtoneMuted", "true");
    const ring = spy();
    const user = userEvent.setup();
    render(withSession(<SoftphoneProvider ringtone={ring}><Muted /></SoftphoneProvider>));
    expect(screen.getByTestId("muted")).toHaveTextContent("true");
    expect(ring.log).toContain("muted:true");
    await user.click(screen.getByRole("button", { name: "toggle" }));
    expect(screen.getByTestId("muted")).toHaveTextContent("false");
    expect(ring.log.at(-1)).toBe("muted:false");
    expect(localStorage.getItem("atsap.phone.ringtoneMuted")).toBe("false");
  });

  it("works when storage throws: unmuted by default, the choice kept in memory", async () => {
    vi.spyOn(Storage.prototype, "getItem").mockImplementation(() => {
      throw new Error("denied");
    });
    vi.spyOn(Storage.prototype, "setItem").mockImplementation(() => {
      throw new Error("denied");
    });
    const ring = spy();
    const user = userEvent.setup();
    render(withSession(<SoftphoneProvider ringtone={ring}><Muted /></SoftphoneProvider>));
    expect(screen.getByTestId("muted")).toHaveTextContent("false");
    await user.click(screen.getByRole("button", { name: "toggle" }));
    expect(screen.getByTestId("muted")).toHaveTextContent("true");
    expect(ring.log.at(-1)).toBe("muted:true");
  });

  it("with no ringtone injected, the real one never breaks an incoming call", async () => {
    const { phone } = await connected(undefined as unknown as Ringtone);
    expect(() => act(() => phone.delegate.onCall("incoming", "1003"))).not.toThrow();
    act(() => phone.delegate.onCall("in-call", "1003"));
  });
});
