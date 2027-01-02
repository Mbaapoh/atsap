import { screen, waitFor } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { http, HttpResponse } from "msw";
import { afterEach, describe, expect, it, vi } from "vitest";
import { routes } from "../../app/routes";
import {
  BEGIN_GOOGLE_LINK_URL,
  BEGIN_GOOGLE_SIGN_IN_URL,
  COMPLETE_GOOGLE_LINK_URL,
  COMPLETE_GOOGLE_SIGN_IN_URL,
  SIGN_IN_OPTIONS_URL,
  server,
} from "../../test/msw";
import { renderApp, signedIn, tenantA } from "../../test/session";
import { WRONG_CREDENTIALS } from "./copy";
import { initialSession } from "./session";

const signedOut = { ...initialSession, status: "signed-out" as const };

describe("Google callback", () => {
  it("explains an incomplete callback", async () => {
    renderApp(routes, "/auth/google", signedOut);
    expect(await screen.findByText(/incomplete/)).toBeInTheDocument();
  });

  it("explains a cancelled consent screen", async () => {
    renderApp(routes, "/auth/google?error=access_denied", signedOut);
    expect(await screen.findByText("Google sign-in was cancelled.")).toBeInTheDocument();
  });

  it("explains another provider error", async () => {
    renderApp(routes, "/auth/google?error=server_error", signedOut);
    expect(await screen.findByText("Google could not complete the sign-in.")).toBeInTheDocument();
  });

  it("refuses an unlinked account like a wrong password", async () => {
    server.use(http.post(COMPLETE_GOOGLE_SIGN_IN_URL, () =>
      HttpResponse.json({ code: "unauthenticated", message: "no" }, { status: 401 })));
    renderApp(routes, "/auth/google?code=c&state=s", signedOut);
    expect(await screen.findByText("The email or password is not correct.")).toBeInTheDocument();
  });

  it("explains a failed link in a signed-in browser", async () => {
    server.use(http.post(COMPLETE_GOOGLE_LINK_URL, () =>
      HttpResponse.json({ code: "already_exists", message: "this Google account is already linked" }, { status: 409 })));
    renderApp(routes, "/auth/google?code=c&state=s", signedIn());
    expect(await screen.findByRole("alert")).toHaveTextContent("That already exists.");
  });
});

describe("Google entry points", () => {
  it("offers Google on the password step too", async () => {
    let begun: unknown;
    server.use(
      http.post(SIGN_IN_OPTIONS_URL, () => HttpResponse.json({ googleEnabled: true })),
      http.post(BEGIN_GOOGLE_SIGN_IN_URL, async ({ request }) => {
        begun = await request.json();
        return HttpResponse.json({ redirectUrl: "https://accounts.google.test/a" });
      }),
      http.post("http://localhost:3000/atsapbx.v1.AuthService/DiscoverSignIn", () => HttpResponse.json({ method: "SIGN_IN_METHOD_PASSWORD" })),
    );
    const user = userEvent.setup();
    renderApp(routes, "/sign-in", signedOut);
    await user.type(screen.getByLabelText("Email"), "ana@example.com");
    await user.click(screen.getByRole("button", { name: "Continue" }));
    await screen.findByLabelText("Password");
    await user.click(screen.getByRole("button", { name: "Continue with Google" }));
    await waitFor(() => expect(begun).toEqual({ returnTo: "/" }));
  });

  it("accepts an invitation with Google", async () => {
    window.history.replaceState(null, "", "/invite#welcome-secret");
    let begun: unknown;
    server.use(
      http.post(SIGN_IN_OPTIONS_URL, () => HttpResponse.json({ googleEnabled: true })),
      http.post(BEGIN_GOOGLE_SIGN_IN_URL, async ({ request }) => {
        begun = await request.json();
        return HttpResponse.json({ redirectUrl: "https://accounts.google.test/invite" });
      }),
    );
    const user = userEvent.setup();
    renderApp(routes, "/invite", signedOut);
    await user.click(await screen.findByRole("button", { name: "Accept with Google instead" }));
    await waitFor(() => expect(begun).toEqual({ returnTo: "/", inviteSecret: "welcome-secret" }));
  });

  it("reports a wrong password when linking", async () => {
    server.use(http.post(BEGIN_GOOGLE_LINK_URL, () => HttpResponse.json({ code: "unauthenticated", message: "no" }, { status: 401 })));
    const user = userEvent.setup();
    renderApp(routes, "/account", signedIn());
    await user.type(await screen.findByLabelText("Your password"), "wrong-password");
    await user.click(screen.getByRole("button", { name: "Link Google account" }));
    expect(await screen.findByText("That password is not correct.")).toBeInTheDocument();
  });
});

describe("Google failure paths", () => {
  it("hides the button when the options call fails", async () => {
    server.use(http.post(SIGN_IN_OPTIONS_URL, () => HttpResponse.json({}, { status: 500 })));
    renderApp(routes, "/sign-in", signedOut);
    await screen.findByRole("heading", { level: 1, name: "Sign in" });
    await waitFor(() => expect(screen.queryByRole("button", { name: "Continue with Google" })).not.toBeInTheDocument());
  });

  it("explains a callback with a code but no state", async () => {
    renderApp(routes, "/auth/google?code=c", signedOut);
    expect(await screen.findByText(/incomplete/)).toBeInTheDocument();
  });

  it("shows a non-password link failure", async () => {
    server.use(http.post(BEGIN_GOOGLE_LINK_URL, () =>
      HttpResponse.json({ code: "permission_denied", message: "no" }, { status: 403 })));
    const user = userEvent.setup();
    renderApp(routes, "/account", signedIn());
    await user.type(await screen.findByLabelText("Your password"), "a-password");
    await user.click(screen.getByRole("button", { name: "Link Google account" }));
    expect(await screen.findByRole("alert")).toHaveTextContent("You do not have permission to do this.");
  });
});

describe("Google entry failure", () => {
  it("reports a Google redirect that cannot be started", async () => {
    server.use(
      http.post(SIGN_IN_OPTIONS_URL, () => HttpResponse.json({ googleEnabled: true })),
      http.post(BEGIN_GOOGLE_SIGN_IN_URL, () => HttpResponse.json({}, { status: 503 })),
    );
    const user = userEvent.setup();
    renderApp(routes, "/sign-in", signedOut);
    await user.click(await screen.findByRole("button", { name: "Continue with Google" }));
    expect(await screen.findByRole("alert")).toHaveTextContent("The server could not be reached. Try again shortly.");
  });

  it("reports a callback with a state but no code", async () => {
    renderApp(routes, "/auth/google?state=s", signedOut);
    expect(await screen.findByText(/incomplete/)).toBeInTheDocument();
  });
});

// console-review-fixes task 5.3 (identity/authentication: "The start page
// is restored"; "A non-local return path is ignored"; "A refused Google
// sign-in reads like the console"; design decision 9). The return path
// survives the trip to Google in sessionStorage under RETURN_TO_KEY.
const RETURN_TO_KEY = "atsapbx.google.returnTo";
const LIST_CALL_RECORDS_URL = "http://localhost:3000/atsapbx.v1.ReportingService/ListCallRecords";

const completed = {
  access: { token: "google-token", tenantId: tenantA.tenantId, principalId: tenantA.principalId, expiresAt: "2030-01-01T00:00:00Z" },
  memberships: [tenantA],
};

// startGoogleFrom opens path signed out, is sent to sign in, and presses
// "Continue with Google". It returns the BeginGoogleSignIn body.
async function startGoogleFrom(path: string): Promise<{ begun: () => unknown }> {
  let begun: unknown;
  server.use(
    http.post(SIGN_IN_OPTIONS_URL, () => HttpResponse.json({ googleEnabled: true })),
    http.post(BEGIN_GOOGLE_SIGN_IN_URL, async ({ request }) => {
      begun = await request.json();
      return HttpResponse.json({ redirectUrl: "https://accounts.google.test/o" });
    }),
  );
  const user = userEvent.setup();
  const view = renderApp(routes, path, signedOut);
  await screen.findByRole("heading", { level: 1, name: "Sign in" });
  await user.click(await screen.findByRole("button", { name: "Continue with Google" }));
  await waitFor(() => expect(begun).toBeDefined());
  // Starting the redirect never surfaces an error, even when storage
  // throws while the return path is remembered.
  await new Promise((r) => setTimeout(r, 0));
  expect(screen.queryByRole("alert")).not.toBeInTheDocument();
  view.unmount();
  return { begun: () => begun };
}

// finishGoogle renders the callback Google sends the browser back to,
// with a sign-in the platform accepts.
function finishGoogle() {
  server.use(
    http.post(COMPLETE_GOOGLE_SIGN_IN_URL, () => HttpResponse.json(completed)),
    http.post(LIST_CALL_RECORDS_URL, () => HttpResponse.json({})),
  );
  return renderApp(routes, "/auth/google?code=c&state=s", signedOut);
}

describe("Google return path", () => {
  afterEach(() => {
    vi.restoreAllMocks();
  });

  it("returns to the stored local path after the callback", async () => {
    const { begun } = await startGoogleFrom("/reports");
    expect(begun()).toEqual({ returnTo: "/reports" });

    const { router } = finishGoogle();
    await waitFor(() => expect(router.state.location.pathname).toBe("/reports"));
    // Read once and deleted: a later sign-in does not reuse it.
    expect(Object.values(sessionStorage)).not.toContain("/reports");
  });

  it("falls back to / for //evil, a backslash or tab trick, and an absolute URL", async () => {
    for (const stored of ["//evil.example", "/\\evil.example", "/\t/evil.example", "https://evil.example/reports"]) {
      sessionStorage.setItem(RETURN_TO_KEY, stored);
      const { router, unmount } = finishGoogle();
      await waitFor(() => expect(router.state.location.pathname).toBe("/"));
      expect(router.state.location.search).toBe("");
      expect(sessionStorage.getItem(RETURN_TO_KEY)).toBeNull();
      unmount();
    }
  });

  it("falls back to / when sessionStorage throws", async () => {
    const refuse = () => {
      throw new DOMException("storage is disabled", "SecurityError");
    };
    vi.spyOn(Storage.prototype, "setItem").mockImplementation(refuse);
    vi.spyOn(Storage.prototype, "getItem").mockImplementation(refuse);
    vi.spyOn(Storage.prototype, "removeItem").mockImplementation(refuse);

    // Storage that throws never stops starting the sign-in: the redirect
    // URL is still asked for. (jsdom's window.location.assign cannot be
    // spied on; e2e/google.spec.ts follows the redirect itself.)...
    const { begun } = await startGoogleFrom("/reports");
    expect(begun()).toEqual({ returnTo: "/reports" });

    // ...nor the sign-in itself: the person lands on the Overview.
    const { router } = finishGoogle();
    await waitFor(() => expect(router.state.location.pathname).toBe("/"));
    expect(screen.queryByRole("alert")).not.toBeInTheDocument();
  });

  it("uses the console's sign-in wording for a callback error", async () => {
    sessionStorage.setItem(RETURN_TO_KEY, "/reports");
    server.use(http.post(COMPLETE_GOOGLE_SIGN_IN_URL, () =>
      HttpResponse.json({ code: "unauthenticated", message: "no linked person" }, { status: 401 })));
    const { router } = renderApp(routes, "/auth/google?code=c&state=s", signedOut);
    const alert = await screen.findByRole("alert");
    expect(alert).toHaveTextContent(WRONG_CREDENTIALS);
    expect(alert).not.toHaveTextContent("no linked person");
    expect(screen.getByRole("link", { name: "Back to sign in" })).toHaveAttribute("href", "/sign-in");
    expect(router.state.location.pathname).toBe("/auth/google");
    // Read once on this exit too.
    expect(sessionStorage.getItem(RETURN_TO_KEY)).toBeNull();
  });

  it.each([
    ["a cancelled consent screen", "/auth/google?error=access_denied&state=s", "Google sign-in was cancelled."],
    ["another provider error", "/auth/google?error=server_error&state=s", "Google could not complete the sign-in."],
    ["an incomplete link", "/auth/google?state=s", /incomplete/],
  ])("forgets the stored path after %s", async (_name, path, text) => {
    sessionStorage.setItem(RETURN_TO_KEY, "/reports");
    renderApp(routes, path, signedOut);
    expect(await screen.findByText(text)).toBeInTheDocument();
    await waitFor(() => expect(sessionStorage.getItem(RETURN_TO_KEY)).toBeNull());
  });

  it("forgets the stored path after linking in a signed-in browser", async () => {
    sessionStorage.setItem(RETURN_TO_KEY, "/reports");
    server.use(http.post(COMPLETE_GOOGLE_LINK_URL, () => HttpResponse.json({})));
    const { router } = renderApp(routes, "/auth/google?code=c&state=s", signedIn());
    await waitFor(() => expect(router.state.location.pathname).toBe("/account"));
    expect(sessionStorage.getItem(RETURN_TO_KEY)).toBeNull();
  });
});
