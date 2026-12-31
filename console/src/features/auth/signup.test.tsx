import { screen, waitFor, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { http, HttpResponse } from "msw";
import { afterEach, describe, expect, it } from "vitest";
import { SignUpRefusalReason, SignUpRefusalSchema } from "../../api/gen/atsapbx/v1/auth_pb";
import { signUpHandlersAs, signUpRefusal } from "../../api/mocks/signup";
import { errorDetail } from "../../api/testing";
import { routes } from "../../app/routes";
import { COMPLETE_GOOGLE_SIGN_IN_URL, server } from "../../test/msw";
import { renderApp, signedIn, tenantA, TEST_BASE } from "../../test/session";
import { SIGNUP_EXISTING_NOTICE, SIGNUP_FAILED, trialBannerText, trialDaysLeft } from "../signup/copy";
import { initialSession } from "./session";

// self-signup-google task 1.5 (C tier): the sign-up page, the callback
// outcomes and refusal texts, the trial banner, and Settings → Sign-up.

const signedOut = { ...initialSession, status: "signed-out" as const };
const BEGIN_SIGN_UP_URL = `${TEST_BASE}/atsapbx.v1.AuthService/BeginGoogleSignUp`;
const SIGNUP_KEY = "atsapbx.google.signUp";
const signUpOn = http.post(`${TEST_BASE}/atsapbx.v1.AuthService/GetSignInOptions`, () =>
  HttpResponse.json({ googleEnabled: true, signupEnabled: true, signupTermsUrl: "https://example.cm/terms", signupTermsVersion: "2026-12" }));

// server.use takes the first matching handler, so each override comes
// before the sign-up handler set it replaces.
afterEach(() => sessionStorage.clear());

function refuse(code: string, status: number, reason: SignUpRefusalReason, extra: Record<string, unknown> = {}) {
  const d = errorDetail(SignUpRefusalSchema, { reason, ...extra });
  return HttpResponse.json({ code, message: "server text never shown", details: [d] }, { status });
}

describe("Sign up with Google", () => {
  it("hides Sign up with Google when sign-up is off", async () => {
    server.use(...signUpHandlersAs({ enabled: false, platformAdmin: false }));
    renderApp(routes, "/sign-in", signedOut);
    expect(await screen.findByRole("button", { name: "Continue with Google" })).toBeInTheDocument();
    expect(screen.queryByRole("link", { name: "Sign up with Google" })).not.toBeInTheDocument();
  });

  it("offers Sign up with Google when sign-up is on", async () => {
    server.use(...signUpHandlersAs({ enabled: true, platformAdmin: false }));
    renderApp(routes, "/sign-in", signedOut);
    expect(await screen.findByRole("link", { name: "Sign up with Google" })).toHaveAttribute("href", "/signup");
  });

  it("explains a direct visit while sign-up is off", async () => {
    server.use(...signUpHandlersAs({ enabled: false, platformAdmin: false }));
    renderApp(routes, "/signup", signedOut);
    expect(await screen.findByText("Sign-up is not available")).toBeInTheDocument();
  });

  it("keeps the button disabled until the terms are ticked", async () => {
    server.use(...signUpHandlersAs({ enabled: true, platformAdmin: false }));
    const user = userEvent.setup();
    renderApp(routes, "/signup", signedOut);
    const button = await screen.findByRole("button", { name: "Sign up with Google" });
    expect(screen.getByRole("link", { name: "terms of service" })).toHaveAttribute("href", "https://example.cm/terms");
    await user.type(screen.getByLabelText("Company name"), "Acme Dental");
    expect(button).toBeDisabled();
    await user.click(screen.getByRole("checkbox"));
    expect(button).toBeEnabled();
  });

  it("shows the company-name error in the form", async () => {
    server.use(...signUpHandlersAs({ enabled: true, platformAdmin: false }));
    const user = userEvent.setup();
    renderApp(routes, "/signup", signedOut);
    await user.click(await screen.findByRole("checkbox"));
    await user.click(screen.getByRole("button", { name: "Sign up with Google" }));
    expect(await screen.findByText("Enter your company name (up to 100 characters)")).toBeInTheDocument();
  });

  it("sends the trimmed name and current terms, and marks the sign-up", async () => {
    let begun: unknown;
    server.use(
      http.post(BEGIN_SIGN_UP_URL, async ({ request }) => {
        begun = await request.json();
        return HttpResponse.json({ redirectUrl: "https://accounts.google.test/a" });
      }),
      signUpOn,
    );
    const user = userEvent.setup();
    renderApp(routes, "/signup", signedOut);
    await user.type(await screen.findByLabelText("Company name"), "  Acme Dental ");
    await user.click(screen.getByRole("checkbox"));
    await user.click(screen.getByRole("button", { name: "Sign up with Google" }));
    await waitFor(() => expect(begun).toEqual({ companyName: "Acme Dental", termsVersion: "2026-12", returnTo: "/" }));
    expect(sessionStorage.getItem(SIGNUP_KEY)).toBe("1");
  });

  it("shows 'Too many sign-up attempts' with the retry time", async () => {
    server.use(
      http.post(BEGIN_SIGN_UP_URL, () => refuse("resource_exhausted", 429, SignUpRefusalReason.THROTTLED, { retryAfterSeconds: 600 })),
      signUpOn,
    );
    const user = userEvent.setup();
    renderApp(routes, "/signup", signedOut);
    await user.type(await screen.findByLabelText("Company name"), "Acme");
    await user.click(screen.getByRole("checkbox"));
    await user.click(screen.getByRole("button", { name: "Sign up with Google" }));
    expect(await screen.findByRole("alert")).toHaveTextContent("Too many sign-up attempts. Try again later. Try again in 10 minutes.");
  });

  it("puts a server name refusal on the field", async () => {
    server.use(
      http.post(BEGIN_SIGN_UP_URL, () => refuse("invalid_argument", 400, SignUpRefusalReason.COMPANY_NAME)),
      signUpOn,
    );
    const user = userEvent.setup();
    renderApp(routes, "/signup", signedOut);
    await user.type(await screen.findByLabelText("Company name"), "Acme");
    await user.click(screen.getByRole("checkbox"));
    await user.click(screen.getByRole("button", { name: "Sign up with Google" }));
    expect(await screen.findByText("Enter your company name (up to 100 characters)")).toBeInTheDocument();
    expect(screen.queryByRole("alert")).not.toBeInTheDocument();
  });

  it("explains a sign-up start that fails without a reason", async () => {
    server.use(
      http.post(BEGIN_SIGN_UP_URL, () => HttpResponse.json({ code: "internal", message: "x" }, { status: 500 })),
      signUpOn,
    );
    const user = userEvent.setup();
    renderApp(routes, "/signup", signedOut);
    await user.type(await screen.findByLabelText("Company name"), "Acme");
    await user.click(screen.getByRole("checkbox"));
    await user.click(screen.getByRole("button", { name: "Sign up with Google" }));
    expect(await screen.findByRole("alert")).toHaveTextContent("Something went wrong");
  });

  it("sends a signed-in person to the console", async () => {
    const { router } = renderApp(routes, "/signup", signedIn());
    await waitFor(() => expect(router.state.location.pathname).toBe("/"));
  });

  it("shows 'Sign-up is closed right now'", async () => {
    server.use(
      http.post(BEGIN_SIGN_UP_URL, () => signUpRefusalResponse(SignUpRefusalReason.CLOSED)),
      signUpOn,
    );
    const user = userEvent.setup();
    renderApp(routes, "/signup", signedOut);
    await user.type(await screen.findByLabelText("Company name"), "Acme");
    await user.click(screen.getByRole("checkbox"));
    await user.click(screen.getByRole("button", { name: "Sign up with Google" }));
    expect(await screen.findByRole("alert")).toHaveTextContent("Sign-up is closed right now");
  });
});

function signUpRefusalResponse(reason: SignUpRefusalReason) {
  const r = signUpRefusal("failed_precondition", reason as Exclude<SignUpRefusalReason, SignUpRefusalReason.UNSPECIFIED>);
  return HttpResponse.json({ code: r.code, message: r.message, details: r.details }, { status: 400 });
}

describe("sign-up callback", () => {
  const trialEnd = new Date(Date.now() + 14 * 86_400_000);
  const created = {
    access: { token: "t", tenantId: "33333333-3333-4333-8333-333333333333", principalId: "p", expiresAt: "2030-01-01T00:00:00Z" },
    memberships: [{
      tenantId: "33333333-3333-4333-8333-333333333333", tenantName: "Acme Dental", principalId: "p", roles: ["TENANT_ADMIN"],
      trial: true, trialEndsAt: trialEnd.toISOString(), trialState: "TRIAL_STATE_ACTIVE",
    }],
    signupOutcome: "SIGN_UP_OUTCOME_TENANT_CREATED",
  };

  it("opens the new company with the trial banner", async () => {
    sessionStorage.setItem(SIGNUP_KEY, "1");
    server.use(http.post(COMPLETE_GOOGLE_SIGN_IN_URL, () => HttpResponse.json(created)));
    const { router } = renderApp(routes, "/auth/google?code=c&state=s", signedOut);
    await waitFor(() => expect(router.state.location.pathname).toBe("/"));
    expect(await screen.findByText("Trial: 14 days left")).toBeInTheDocument();
    expect(sessionStorage.getItem(SIGNUP_KEY)).toBeNull();
  });

  it("tells a linked person they were signed in", async () => {
    server.use(http.post(COMPLETE_GOOGLE_SIGN_IN_URL, () => HttpResponse.json({
      access: { token: "t", tenantId: tenantA.tenantId, principalId: tenantA.principalId, expiresAt: "2030-01-01T00:00:00Z" },
      memberships: [tenantA],
      signupOutcome: "SIGN_UP_OUTCOME_EXISTING_ACCOUNT_SIGNED_IN",
    })));
    renderApp(routes, "/auth/google?code=c&state=s", signedOut);
    expect(await screen.findByText(SIGNUP_EXISTING_NOTICE)).toBeInTheDocument();
    expect(screen.queryByText(/Trial:/)).not.toBeInTheDocument();
  });

  it("tells an existing email to sign in and link", async () => {
    server.use(http.post(COMPLETE_GOOGLE_SIGN_IN_URL, () => refuse("failed_precondition", 400, SignUpRefusalReason.EMAIL_EXISTS)));
    renderApp(routes, "/auth/google?code=c&state=s", signedOut);
    const alert = await screen.findByRole("alert");
    expect(alert).toHaveTextContent("An account with this email already exists. Sign in, then link Google from Account");
    expect(within(alert).getByRole("link", { name: "Back to sign in" })).toBeInTheDocument();
  });

  it("shows the temporary-email refusal", async () => {
    server.use(http.post(COMPLETE_GOOGLE_SIGN_IN_URL, () => refuse("failed_precondition", 400, SignUpRefusalReason.DOMAIN_BLOCKED)));
    renderApp(routes, "/auth/google?code=c&state=s", signedOut);
    expect(await screen.findByRole("alert")).toHaveTextContent("Use a work or personal email that isn't temporary");
  });

  it("shows 'We couldn't create your company' on an internal error", async () => {
    sessionStorage.setItem(SIGNUP_KEY, "1");
    server.use(http.post(COMPLETE_GOOGLE_SIGN_IN_URL, () => HttpResponse.json({ code: "internal", message: "x" }, { status: 500 })));
    renderApp(routes, "/auth/google?code=c&state=s", signedOut);
    expect(await screen.findByRole("alert")).toHaveTextContent(SIGNUP_FAILED);
  });

  it("keeps the sign-in wording for an internal error that was not a sign-up", async () => {
    server.use(http.post(COMPLETE_GOOGLE_SIGN_IN_URL, () => HttpResponse.json({ code: "internal", message: "x" }, { status: 500 })));
    renderApp(routes, "/auth/google?code=c&state=s", signedOut);
    const alert = await screen.findByRole("alert");
    expect(alert).not.toHaveTextContent(SIGNUP_FAILED);
  });
});

describe("trial banner", () => {
  it("shows 'Trial: 5 days left'", async () => {
    const endsAt = new Date(Date.now() + 5 * 86_400_000 - 60_000);
    renderApp(routes, "/", signedIn({ memberships: [{ ...tenantA, trial: { state: "active", endsAt, outboundApproved: false } }] }));
    expect(await screen.findByText("Trial: 5 days left")).toBeInTheDocument();
  });

  it("adds 'Outbound calls need approval' only while unapproved (self-signup-google 2.5)", async () => {
    const endsAt = new Date(Date.now() + 5 * 86_400_000 - 60_000);
    const { unmount } = renderApp(routes, "/", signedIn({ memberships: [{ ...tenantA, trial: { state: "active", endsAt, outboundApproved: false } }] }));
    expect(await screen.findByText("Trial: 5 days left")).toBeInTheDocument();
    expect(screen.getByText("Outbound calls need approval")).toBeInTheDocument();
    unmount();

    renderApp(routes, "/", signedIn({ memberships: [{ ...tenantA, trial: { state: "active", endsAt, outboundApproved: true } }] }));
    expect(await screen.findByText("Trial: 5 days left")).toBeInTheDocument();
    expect(screen.queryByText("Outbound calls need approval")).not.toBeInTheDocument();
  });

  it("is absent for an ordinary tenant and after conversion", async () => {
    renderApp(routes, "/", signedIn({ memberships: [{ ...tenantA, trial: { state: "converted", endsAt: new Date(), outboundApproved: true } }] }));
    await screen.findByRole("heading", { level: 1 });
    expect(screen.queryByText(/Trial:/)).not.toBeInTheDocument();
  });

  it("counts whole days, rounding up, never below zero", () => {
    const now = new Date("2026-12-30T12:00:00Z");
    expect(trialDaysLeft(new Date("2026-12-31T11:00:00Z"), now)).toBe(1);
    expect(trialDaysLeft(new Date("2026-12-29T00:00:00Z"), now)).toBe(0);
    expect(trialBannerText(1)).toBe("Trial: 1 day left");
  });
});

describe("Settings → Sign-up", () => {
  const platformAdmin = signedIn({ memberships: [{ ...tenantA, roles: ["PLATFORM_ADMIN"] }] });

  it("does not show Settings → Sign-up to a tenant administrator", async () => {
    let asked = false;
    server.use(http.post(`${TEST_BASE}/atsapbx.v1.IdentityService/GetSignUpSettings`, () => {
      asked = true;
      return HttpResponse.json({});
    }));
    renderApp(routes, "/settings/signup", signedIn());
    expect(await screen.findByText("Only a platform administrator can manage sign-up.")).toBeInTheDocument();
    expect(screen.queryByRole("link", { name: "Sign-up settings" })).not.toBeInTheDocument();
    expect(asked).toBe(false);
  });

  it("lets a platform administrator turn sign-up on", async () => {
    server.use(...signUpHandlersAs({ enabled: false, platformAdmin: true }));
    const user = userEvent.setup();
    renderApp(routes, "/settings/signup", platformAdmin);
    expect(await screen.findByRole("link", { name: "Sign-up settings" })).toBeInTheDocument();
    await user.click(await screen.findByRole("checkbox", { name: /Offer "Sign up with/ }));
    await user.click(screen.getByRole("button", { name: "Save" }));
    expect(await screen.findByRole("alert")).toHaveTextContent("Add the terms URL and version before turning sign-up on.");
    await user.type(screen.getByLabelText("Terms of service URL"), "https://example.cm/terms");
    await user.type(screen.getByLabelText("Terms version"), "2026-12");
    await user.click(screen.getByRole("button", { name: "Save" }));
    expect(await screen.findByText("Sign-up settings saved.")).toBeInTheDocument();
  });

  it("saves every edited field", async () => {
    let sent: Record<string, unknown> | undefined;
    server.use(
      http.post(`${TEST_BASE}/atsapbx.v1.IdentityService/UpdateSignUpSettings`, async ({ request }) => {
        const body = (await request.json()) as { settings: Record<string, unknown>; etag: string };
        sent = body.settings;
        return HttpResponse.json({ settings: body.settings, etag: "2" });
      }),
      ...signUpHandlersAs({ enabled: false, platformAdmin: true }),
    );
    const user = userEvent.setup();
    renderApp(routes, "/settings/signup", platformAdmin);
    const replace = async (label: string, value: string) => {
      const field = await screen.findByLabelText(label);
      await user.clear(field);
      await user.type(field, value);
    };
    await replace("Contact for ended trials", "sales@example.cm");
    await replace("Residency zone", "AF");
    await replace("Trial length (days)", "30");
    await replace("Extensions per trial", "10");
    await replace("Concurrent calls per trial", "3");
    await replace("Allowed email domains", "partner.example");
    await replace("Unblocked email domains", "mailinator.com");
    await user.click(screen.getByRole("button", { name: "Save" }));
    expect(await screen.findByText("Sign-up settings saved.")).toBeInTheDocument();
    expect(sent).toMatchObject({
      operatorContact: "sales@example.cm", residencyZone: "AF", trialDays: 30, trialMaxExtensions: 10,
      trialMaxConcurrentCalls: 3, allowedDomains: ["partner.example"], unblockedDomains: ["mailinator.com"],
    });
  });

  it("explains a save the server refuses", async () => {
    server.use(
      http.post(`${TEST_BASE}/atsapbx.v1.IdentityService/UpdateSignUpSettings`, () =>
        HttpResponse.json({ code: "invalid_argument", message: "x" }, { status: 400 })),
      ...signUpHandlersAs({ enabled: false, platformAdmin: true }),
    );
    const user = userEvent.setup();
    renderApp(routes, "/settings/signup", platformAdmin);
    await user.click(await screen.findByRole("button", { name: "Save" }));
    expect(await screen.findByRole("alert")).toHaveTextContent("The server refused some values. Check them and try again.");
  });

  it("explains settings that cannot be loaded", async () => {
    server.use(http.post(`${TEST_BASE}/atsapbx.v1.IdentityService/GetSignUpSettings`, () =>
      HttpResponse.json({ code: "internal", message: "x" }, { status: 500 })));
    renderApp(routes, "/settings/signup", platformAdmin);
    expect(await screen.findByRole("alert")).toHaveTextContent("Something went wrong");
  });

  it("refuses a pattern that is not a domain before saving", async () => {
    server.use(...signUpHandlersAs({ enabled: false, platformAdmin: true }));
    const user = userEvent.setup();
    renderApp(routes, "/settings/signup", platformAdmin);
    await user.type(await screen.findByLabelText("Blocked email domains"), "*.spam.example");
    await user.click(screen.getByRole("button", { name: "Save" }));
    expect(await screen.findByRole("alert")).toHaveTextContent('"*.spam.example" is not a domain.');
  });

  it("reloads when someone else changed the settings", async () => {
    server.use(
      http.post(`${TEST_BASE}/atsapbx.v1.IdentityService/UpdateSignUpSettings`, () =>
        HttpResponse.json({ code: "aborted", message: "stale" }, { status: 409 })),
      ...signUpHandlersAs({ enabled: false, platformAdmin: true }),
    );
    const user = userEvent.setup();
    renderApp(routes, "/settings/signup", platformAdmin);
    await user.click(await screen.findByRole("button", { name: "Save" }));
    expect(await screen.findByRole("alert")).toHaveTextContent("Someone else changed these settings. Reload to see them.");
  });
});
