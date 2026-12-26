import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { act, fireEvent, render, screen, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { http, HttpResponse } from "msw";
import { afterEach, describe, expect, it, vi } from "vitest";
import { ApiProvider } from "../../api/ApiProvider";
import { createApiClients } from "../../api/clients";
import { createApiTransport } from "../../api/transport";
import { ToastProvider } from "../../components/Toast";
import { createMemoryRouter, Outlet, RouterProvider } from "react-router";
import { AccountPage } from "../auth/AccountPage";
import { RequireSession } from "../auth/RequireSession";
import { SessionContext, SessionController } from "../auth/adapter";
import { SessionStore } from "../auth/session";
import { REGISTRAR_URL, server } from "../../test/msw";
import { signedIn, tenantA, TEST_BASE } from "../../test/session";
import { SoftphoneProvider } from "./SoftphoneProvider";
import { PhonePage } from "./PhonePage";
import type { Ringtone } from "./ringtone";
import type { CallState, RegistrationState, Softphone, SoftphoneConnection } from "./client";

class FakeSoftphone implements Softphone {
  delegate: Softphone["delegate"] = { onRegistration() {}, onCall() {} };
  connected: SoftphoneConnection | null = null;
  failConnect = false;
  calls: string[] = [];
  answered = 0;
  rejected = 0;
  hung = 0;
  muted: boolean | null = null;
  digits: string[] = [];
  sendOk = true;

  async connect(c: SoftphoneConnection) {
    if (this.failConnect) throw new Error("refused");
    this.connected = c;
    this.delegate.onRegistration("registered");
  }
  async disconnect() {
    this.connected = null;
    this.delegate.onRegistration("idle");
  }
  async call(destination: string) {
    this.calls.push(destination);
    this.delegate.onCall("calling", destination);
  }
  async answer() {
    this.answered++;
    this.delegate.onCall("in-call", "1002");
  }
  async reject() {
    this.rejected++;
    this.delegate.onCall("idle");
  }
  async hangup() {
    this.hung++;
    this.delegate.onCall("ended");
  }
  mute(m: boolean) {
    this.muted = m;
  }
  sendDigits(digits: string) {
    if (!this.sendOk) return false;
    this.digits.push(digits);
    return true;
  }
  registration(state: RegistrationState, error?: string) {
    this.delegate.onRegistration(state, error);
  }
  incoming(from: string) {
    this.delegate.onCall("incoming", from);
  }
  callState(state: CallState, remote?: string) {
    this.delegate.onCall(state, remote);
  }
}

function renderPhone(client: Softphone, roles = ["TENANT_ADMIN"], ringtone?: Ringtone) {
  const state = signedIn({ memberships: [{ ...tenantA, roles }] });
  const store = new SessionStore(state);
  const queryClient = new QueryClient({ defaultOptions: { queries: { retry: false } } });
  let controller: SessionController | undefined;
  const clients = createApiClients(
    createApiTransport({ baseUrl: TEST_BASE, accessToken: store.accessToken, refresh: () => controller?.refresh() ?? Promise.resolve(false) }),
  );
  controller = new SessionController(clients.auth, store, { onScopeChange: () => queryClient.clear() });
  return render(
    <QueryClientProvider client={queryClient}>
      <ApiProvider clients={clients}>
        <SessionContext.Provider value={controller}>
          <ToastProvider>
            <SoftphoneProvider client={client} ringtone={ringtone}>
              <PhonePage />
            </SoftphoneProvider>
          </ToastProvider>
        </SessionContext.Provider>
      </ApiProvider>
    </QueryClientProvider>,
  );
}

const webrtc = { extensionId: "e-1001", number: "1001", displayName: "Reception", deviceType: "DEVICE_TYPE_WEBRTC", authUsername: "e_1001", registration: "REGISTRATION_STATUS_REGISTERED" };
const sip = { extensionId: "e-2001", number: "2001", displayName: "Desk", deviceType: "DEVICE_TYPE_SIP", authUsername: "e_2001", registration: "REGISTRATION_STATUS_REGISTERED" };
const webrtc2 = { ...webrtc, extensionId: "e-1002", number: "1002", displayName: "Desk phone", authUsername: "e_1002" };

function extensions(list: object[]) {
  return http.post("http://localhost:3000/atsapbx.v1.PbxService/ListExtensions", () => HttpResponse.json({ extensions: list }));
}

describe("browser phone", () => {
  it("connects a WEBRTC extension and walks connect, dial, in-call, mute, hangup", async () => {
    const fake = new FakeSoftphone();
    server.use(extensions([webrtc, webrtc2, sip]));
    const user = userEvent.setup();
    renderPhone(fake);
    // Only the WEBRTC extensions are offered.
    const select = await screen.findByLabelText("WEBRTC extension");
    await within(select).findByRole("option", { name: "1001 · Reception" });
    expect(within(select).getAllByRole("option").map((o) => o.textContent)).toEqual(["1001 · Reception", "1002 · Desk phone"]);
    await user.selectOptions(select, "e-1002");
    expect(select).toHaveValue("e-1002");
    await user.selectOptions(select, "e-1001");
    const connect = screen.getByRole("button", { name: "Connect" });
    expect(connect).toBeDisabled();
    await user.type(screen.getByLabelText("SIP password"), "secret");
    await user.click(connect);
    expect(await screen.findByText("Registered as 1001")).toBeInTheDocument();
    expect(fake.connected).toMatchObject({ url: "ws://localhost:8088/ws", username: "e_1001", password: "secret", number: "1001" });

    await user.type(screen.getByLabelText("Number to call"), "1002");
    await user.click(screen.getByRole("button", { name: "Call" }));
    expect(fake.calls).toEqual(["1002"]);
    fake.callState("in-call", "1002");
    expect(await screen.findByText("In call with 1002 · Desk phone")).toBeInTheDocument();
    await user.click(screen.getByRole("button", { name: "Mute" }));
    expect(fake.muted).toBe(true);
    await user.click(screen.getByRole("button", { name: "Hang up" }));
    expect(fake.hung).toBe(1);
    expect(await screen.findByText("Call ended")).toBeInTheDocument();
  });

  it("answers and rejects an incoming call", async () => {
    const fake = new FakeSoftphone();
    server.use(extensions([webrtc]));
    const user = userEvent.setup();
    renderPhone(fake);
    await user.type(await screen.findByLabelText("SIP password"), "secret");
    await user.click(screen.getByRole("button", { name: "Connect" }));
    await screen.findByText("Registered as 1001");

    fake.incoming("1002");
    expect(await screen.findByText("Incoming call from 1002")).toBeInTheDocument();
    await user.click(screen.getByRole("button", { name: "Answer" }));
    expect(fake.answered).toBe(1);
    expect(await screen.findByText("In call with 1002")).toBeInTheDocument();

    fake.callState("incoming", "1003");
    await user.click(await screen.findByRole("button", { name: "Reject" }));
    expect(fake.rejected).toBe(1);
  });

  it("explains no WEBRTC extension and a missing signalling URL", async () => {
    const fake = new FakeSoftphone();
    server.use(extensions([sip]));
    renderPhone(fake);
    expect(await screen.findByText("No WEBRTC extension yet")).toBeInTheDocument();
    expect(screen.getByRole("button", { name: "Connect" })).toBeDisabled();
  });

  it("shows the Connect form without a signalling URL", async () => {
    const fake = new FakeSoftphone();
    server.use(
      extensions([webrtc]),
      http.post(REGISTRAR_URL, () => HttpResponse.json({ configured: true, host: "localhost", port: 5060, transport: "udp" })),
    );
    const view = renderPhone(fake);
    expect(await screen.findByText("Browser calling is not configured")).toBeInTheDocument();
    expect(screen.getByRole("button", { name: "Connect" })).toBeDisabled();
    await userEvent.setup().type(screen.getByLabelText("SIP password"), "secret");
    fireEvent.submit(view.container.querySelector("form")!);
    expect(await screen.findByText("Browser calling is not configured by the installer.")).toBeInTheDocument();
  });

  it("shows a failed connection in console words", async () => {
    const fake = new FakeSoftphone();
    fake.failConnect = true;
    server.use(extensions([webrtc]));
    const user = userEvent.setup();
    renderPhone(fake);
    await user.type(await screen.findByLabelText("SIP password"), "secret");
    await user.click(screen.getByRole("button", { name: "Connect" }));
    expect(await screen.findByText("The browser phone could not connect. Check the extension password and signalling address.")).toBeInTheDocument();
  });

  it("shows connecting, ended and an unknown remote without an engine id", async () => {
    const fake = new FakeSoftphone();
    server.use(extensions([webrtc]));
    const user = userEvent.setup();
    renderPhone(fake);
    await user.type(await screen.findByLabelText("SIP password"), "secret");
    await user.click(screen.getByRole("button", { name: "Connect" }));
    await screen.findByText("Registered as 1001");

    fake.registration("connecting");
    expect(await screen.findByText("Connecting the browser phone…")).toBeInTheDocument();
    fake.registration("registered");
    await screen.findByText("Registered as 1001");

    fake.incoming("e_not_an_extension");
    expect(await screen.findByText("Incoming call from Unknown caller")).toBeInTheDocument();
    expect(document.body.textContent).not.toContain("e_not_an_extension");
    fake.incoming("1001");
    expect(await screen.findByText("Incoming call from 1001 · Reception")).toBeInTheDocument();
    await user.click(screen.getByRole("button", { name: "Reject" }));

    fake.callState("ended", "1002");
    expect(await screen.findByText("Call ended")).toBeInTheDocument();
    await user.click(screen.getByRole("button", { name: "Dismiss" }));
    expect(screen.getByLabelText("Number to call")).toBeInTheDocument();
  });

  it("does not send a non-number from the browser phone", async () => {
    const fake = new FakeSoftphone();
    server.use(extensions([webrtc]));
    const user = userEvent.setup();
    renderPhone(fake);
    await user.type(await screen.findByLabelText("SIP password"), "secret");
    await user.click(screen.getByRole("button", { name: "Connect" }));
    await screen.findByText("Registered as 1001");
    await user.type(screen.getByLabelText("Number to call"), "not digits");
    await user.click(screen.getByRole("button", { name: "Call" }));
    expect(await screen.findByText("Use digits with an optional leading +, like 1002.")).toBeInTheDocument();
    expect(fake.calls).toEqual([]);
  });

  it("says a role without call permission cannot use the browser phone", async () => {
    const fake = new FakeSoftphone();
    renderPhone(fake, ["AGENT"]);
    expect(await screen.findByText("Your role cannot use the browser phone")).toBeInTheDocument();
  });

  it("validates the password, the URL and the chosen extension", async () => {
    const fake = new FakeSoftphone();
    server.use(extensions([webrtc]));
    const view = renderPhone(fake);
    const select = await screen.findByLabelText("WEBRTC extension");
    await within(select).findByRole("option", { name: "1001 · Reception" });
    const form = view.container.querySelector("form")!;
    fireEvent.submit(form);
    expect(await screen.findByText("Enter the extension's SIP password. It is shown once when the extension is created or rotated.")).toBeInTheDocument();

    server.use(extensions([]));
    view.unmount();
    const empty = renderPhone(fake);
    await screen.findByText("No WEBRTC extension yet");
    fireEvent.submit(empty.container.querySelector("form")!);
    expect(await screen.findByText("Choose a WEBRTC extension.")).toBeInTheDocument();
  });

  it("disconnects the browser phone", async () => {
    const fake = new FakeSoftphone();
    server.use(extensions([webrtc]));
    const user = userEvent.setup();
    renderPhone(fake);
    await user.type(await screen.findByLabelText("SIP password"), "secret");
    await user.click(screen.getByRole("button", { name: "Connect" }));
    await screen.findByText("Registered as 1001");
    await user.click(screen.getByRole("button", { name: "Disconnect" }));
    expect(await screen.findByLabelText("SIP password")).toBeInTheDocument();
  });
});

it("passes the installation's TURN servers to the browser", async () => {
  const fake = new FakeSoftphone();
  server.use(
    extensions([webrtc]),
    http.post(REGISTRAR_URL, () => HttpResponse.json({
      configured: true, host: "localhost", port: 5060, transport: "udp", webrtcUrl: "ws://localhost:8088/ws",
      iceServers: [{ urls: ["turn:turn.example:3478"], username: "browser", credential: "secret" }],
    })),
  );
  const user = userEvent.setup();
  renderPhone(fake);
  await user.type(await screen.findByLabelText("SIP password"), "secret");
  await user.click(screen.getByRole("button", { name: "Connect" }));
  await screen.findByText("Registered as 1001");
  expect(fake.connected?.iceServers).toEqual([
    { urls: "turn:turn.example:3478", username: "browser", credential: "secret" },
  ]);
});

it("maps several TURN URLs and leaves empty credentials unset", async () => {
  const fake = new FakeSoftphone();
  server.use(
    extensions([webrtc]),
    http.post(REGISTRAR_URL, () => HttpResponse.json({
      configured: true, host: "localhost", port: 5060, transport: "udp", webrtcUrl: "ws://localhost:8088/ws",
      iceServers: [{ urls: ["turn:one.example:3478", "turns:two.example:5349"], username: "", credential: "" }],
    })),
  );
  const user = userEvent.setup();
  renderPhone(fake);
  await user.type(await screen.findByLabelText("SIP password"), "secret");
  await user.click(screen.getByRole("button", { name: "Connect" }));
  await screen.findByText("Registered as 1001");
  expect(fake.connected?.iceServers).toEqual([{ urls: ["turn:one.example:3478", "turns:two.example:5349"] }]);
});

// identity/sessions "Signing out unregisters the phone" (console-review-fixes
// 4.1). The provider here sits above the router, so it outlives the
// sign-out: only following the session can disconnect it, not an unmount.
it("shows a disconnected phone with no extension to the next person", async () => {
  const fake = new FakeSoftphone();
  server.use(
    extensions([webrtc]),
    http.post(`${TEST_BASE}/atsapbx.v1.AuthService/SignOut`, () => HttpResponse.json({})),
  );
  const store = new SessionStore(signedIn());
  const queryClient = new QueryClient({ defaultOptions: { queries: { retry: false } } });
  let controller: SessionController | undefined;
  const clients = createApiClients(
    createApiTransport({ baseUrl: TEST_BASE, accessToken: store.accessToken, refresh: () => controller?.refresh() ?? Promise.resolve(false) }),
  );
  controller = new SessionController(clients.auth, store, { onScopeChange: () => queryClient.clear() });
  const router = createMemoryRouter(
    [
      { path: "/sign-in", element: <p>Sign-in page</p> },
      {
        element: (
          <RequireSession>
            <Outlet />
          </RequireSession>
        ),
        children: [
          { path: "phone", element: <PhonePage /> },
          { path: "account", element: <AccountPage /> },
        ],
      },
    ],
    { initialEntries: ["/phone"] },
  );
  render(
    <QueryClientProvider client={queryClient}>
      <ApiProvider clients={clients}>
        <SessionContext.Provider value={controller}>
          <ToastProvider>
            <SoftphoneProvider client={fake}>
              <RouterProvider router={router} />
            </SoftphoneProvider>
          </ToastProvider>
        </SessionContext.Provider>
      </ApiProvider>
    </QueryClientProvider>,
  );
  const user = userEvent.setup();
  await user.type(await screen.findByLabelText("SIP password"), "secret");
  await user.click(screen.getByRole("button", { name: "Connect" }));
  expect(await screen.findByText("Registered as 1001")).toBeInTheDocument();

  await act(() => router.navigate("/account"));
  await user.click(await screen.findByRole("button", { name: "Sign out" }));
  expect(await screen.findByText("Sign-in page")).toBeInTheDocument();
  // The client forgot the connection, password included.
  expect(fake.connected).toBeNull();

  // The next person signs in in the same browser.
  act(() => store.set(signedIn()));
  await act(() => router.navigate("/phone"));
  expect(await screen.findByRole("button", { name: "Connect" })).toBeInTheDocument();
  expect(screen.getByLabelText("SIP password")).toHaveValue("");
  expect(screen.queryByText(/Registered as/)).not.toBeInTheDocument();
});

describe("keypad", () => {
  async function registered(fake: FakeSoftphone) {
    server.use(extensions([webrtc]));
    const user = userEvent.setup();
    renderPhone(fake);
    await user.type(await screen.findByLabelText("SIP password"), "secret");
    await user.click(screen.getByRole("button", { name: "Connect" }));
    await screen.findByText("Registered as 1001");
    return user;
  }
  const keypad = () => screen.queryByRole("group", { name: "Keypad" });

  it("is shown only while a call is established", async () => {
    const fake = new FakeSoftphone();
    await registered(fake);
    expect(keypad()).toBeNull();
    fake.callState("calling", "1002");
    await screen.findByText(/Calling 1002/);
    expect(keypad()).toBeNull();
    fake.callState("in-call", "1002");
    const group = await screen.findByRole("group", { name: "Keypad" });
    // Not inside a live region: the readout must not be announced per key.
    expect(group.closest("[role=status],[aria-live]")).toBeNull();
    fake.callState("ended", "1002");
    await screen.findByText("Call ended");
    expect(keypad()).toBeNull();
    fake.callState("incoming", "1003");
    await screen.findByText("Incoming call from 1003");
    expect(keypad()).toBeNull();
    fake.callState("idle");
    await screen.findByLabelText("Number to call");
    expect(keypad()).toBeNull();
  });

  it("a press and keys typed in the group send digits, and the readout shows them", async () => {
    const fake = new FakeSoftphone();
    const user = await registered(fake);
    fake.callState("in-call", "1002");
    await user.click(await screen.findByRole("button", { name: "5" }));
    expect(fake.digits).toEqual(["5"]);
    const readout = () => document.getElementById(screen.getByRole("group", { name: "Keypad" }).getAttribute("aria-describedby") ?? "");
    expect(readout()).toHaveTextContent("5");
    screen.getByRole("button", { name: "7" }).focus();
    await user.keyboard("7*#");
    expect(fake.digits).toEqual(["5", "7", "*", "#"]);
    expect(readout()).toHaveTextContent("57*#");
  });

  it("the readout clears when the call ends and a new call starts empty", async () => {
    const fake = new FakeSoftphone();
    const user = await registered(fake);
    fake.callState("in-call", "1002");
    await user.click(await screen.findByRole("button", { name: "1" }));
    await user.click(screen.getByRole("button", { name: "2" }));
    const readout = () => document.getElementById(screen.getByRole("group", { name: "Keypad" }).getAttribute("aria-describedby") ?? "");
    expect(readout()).toHaveTextContent("12");
    fake.callState("ended", "1002");
    await screen.findByText("Call ended");
    fake.callState("in-call", "1003");
    await screen.findByRole("group", { name: "Keypad" });
    expect(readout()).not.toHaveTextContent("12");
  });
});

describe("mute ringtone", () => {
  const KEY = "atsap.phone.ringtoneMuted";
  function spy() {
    const log: string[] = [];
    const ring: Ringtone = {
      start: () => void log.push("start"),
      stop: () => void log.push("stop"),
      unlock: () => void log.push("unlock"),
      setMuted: (m) => void log.push(`muted:${m}`),
      state: () => "ready",
    };
    return { log, ring };
  }
  async function registered(ring: Ringtone) {
    server.use(extensions([webrtc]));
    const user = userEvent.setup();
    renderPhone(new FakeSoftphone(), ["TENANT_ADMIN"], ring);
    await user.type(await screen.findByLabelText("SIP password"), "secret");
    await user.click(screen.getByRole("button", { name: "Connect" }));
    await screen.findByText("Registered as 1001");
    return user;
  }
  afterEach(() => localStorage.clear());

  it("is a labelled checkbox, unchecked by default, that mutes and remembers", async () => {
    localStorage.clear();
    const { ring, log } = spy();
    const user = await registered(ring);
    const box = screen.getByRole("checkbox", { name: "Mute ringtone" });
    expect(box).not.toBeChecked();
    await user.click(box);
    expect(box).toBeChecked();
    expect(log.at(-1)).toBe("muted:true");
    expect(localStorage.getItem(KEY)).toBe("true");
    await user.click(box);
    expect(box).not.toBeChecked();
    expect(localStorage.getItem(KEY)).toBe("false");
  });

  it("is checked after a reload that finds the preference stored", async () => {
    localStorage.setItem(KEY, "true");
    await registered(spy().ring);
    expect(screen.getByRole("checkbox", { name: "Mute ringtone" })).toBeChecked();
  });

  it("still works when storage throws", async () => {
    vi.spyOn(Storage.prototype, "getItem").mockImplementation(() => {
      throw new Error("denied");
    });
    vi.spyOn(Storage.prototype, "setItem").mockImplementation(() => {
      throw new Error("denied");
    });
    const user = await registered(spy().ring);
    const box = screen.getByRole("checkbox", { name: "Mute ringtone" });
    expect(box).not.toBeChecked();
    await user.click(box);
    expect(box).toBeChecked();
  });
});
