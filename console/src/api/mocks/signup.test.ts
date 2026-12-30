import { Code, ConnectError } from "@connectrpc/connect";
import { describe, expect, expectTypeOf, it } from "vitest";
import { server } from "../../test/msw";
import { createApiClients } from "../clients";
import { SignUpRefusalReason, SignUpRefusalSchema, type SignUpRefusal } from "../gen/atsapbx/v1/auth_pb";
import type { SignUpSettings } from "../gen/atsapbx/v1/identity_pb";
import { createApiTransport } from "../transport";
import { defaultSignUpSettings, signUpHandlersAs, signUpRedirectUrl, signUpRefusalTexts, signUpTerms } from "./signup";

// The sign-up mocks answer the generated clients exactly as the 1.2c
// contract says, so the sign-up page and Settings → Sign-up can be built
// on them before task 1.4.
const clients = () => createApiClients(createApiTransport({ baseUrl: "http://localhost:3000" }));

const fail = (p: Promise<unknown>) =>
  p.then(
    () => undefined,
    (e: unknown) => e,
  );

function refusalOf(err: unknown): SignUpRefusal | undefined {
  if (!(err instanceof ConnectError)) return undefined;
  const d = err.findDetails(SignUpRefusalSchema);
  return d[0];
}

describe("sign-up contract mocks", () => {
  it("are typed by the generated messages", () => {
    expectTypeOf(defaultSignUpSettings).toEqualTypeOf<SignUpSettings>();
    expect(defaultSignUpSettings.enabled).toBe(false);
    expect(defaultSignUpSettings.trialDays).toBe(14);
  });

  it("offer sign-up with the terms only when it is on", async () => {
    server.use(...signUpHandlersAs({ enabled: false, platformAdmin: false }));
    const off = await clients().auth.getSignInOptions({});
    expect(off.signupEnabled).toBe(false);
    expect(off.signupTermsUrl).toBe("");

    server.use(...signUpHandlersAs({ enabled: true, platformAdmin: false }));
    const on = await clients().auth.getSignInOptions({});
    expect(on.signupEnabled).toBe(true);
    expect(on.signupTermsUrl).toBe(signUpTerms.url);
    expect(on.signupTermsVersion).toBe(signUpTerms.version);
  });

  it("refuse BeginGoogleSignUp with a SignUpRefusal detail and the spec's text", async () => {
    server.use(...signUpHandlersAs({ enabled: false, platformAdmin: false }));
    let err = await fail(clients().auth.beginGoogleSignUp({ companyName: "Acme", termsVersion: signUpTerms.version, returnTo: "/" }));
    expect(err instanceof ConnectError && err.code).toBe(Code.FailedPrecondition);
    expect(refusalOf(err)?.reason).toBe(SignUpRefusalReason.UNAVAILABLE);
    expect(err instanceof ConnectError && err.rawMessage).toBe(signUpRefusalTexts[SignUpRefusalReason.UNAVAILABLE]);

    server.use(...signUpHandlersAs({ enabled: true, platformAdmin: false }));
    err = await fail(clients().auth.beginGoogleSignUp({ companyName: "   ", termsVersion: signUpTerms.version, returnTo: "/" }));
    expect(refusalOf(err)?.reason).toBe(SignUpRefusalReason.COMPANY_NAME);
    err = await fail(clients().auth.beginGoogleSignUp({ companyName: "x".repeat(101), termsVersion: signUpTerms.version, returnTo: "/" }));
    expect(refusalOf(err)?.reason).toBe(SignUpRefusalReason.COMPANY_NAME);
    err = await fail(clients().auth.beginGoogleSignUp({ companyName: "Acme", termsVersion: "old", returnTo: "/" }));
    expect(refusalOf(err)?.reason).toBe(SignUpRefusalReason.TERMS);

    const ok = await clients().auth.beginGoogleSignUp({ companyName: " Acme Dental ", termsVersion: signUpTerms.version, returnTo: "/" });
    expect(ok.redirectUrl).toBe(signUpRedirectUrl);
  });

  it("give every refusal reason a console text", () => {
    const reasons = Object.values(SignUpRefusalReason).filter((v) => typeof v === "number" && v !== SignUpRefusalReason.UNSPECIFIED);
    expect(Object.keys(signUpRefusalTexts).map(Number).toSorted((a, b) => a - b)).toEqual(reasons.toSorted((a, b) => a - b));
    for (const text of Object.values(signUpRefusalTexts)) expect(text).toBeTruthy();
  });

  it("serve settings to platform administrators only, with an etag", async () => {
    server.use(...signUpHandlersAs({ enabled: false, platformAdmin: false }));
    const denied = await fail(clients().identity.getSignUpSettings({}));
    expect(denied instanceof ConnectError && denied.code).toBe(Code.PermissionDenied);

    server.use(...signUpHandlersAs({ enabled: false, platformAdmin: true }));
    const got = await clients().identity.getSignUpSettings({});
    expect(got.settings?.enabled).toBe(false);
    const next = { ...got.settings!, enabled: true, termsUrl: signUpTerms.url, termsVersion: signUpTerms.version };
    const saved = await clients().identity.updateSignUpSettings({ settings: next, etag: got.etag });
    expect(saved.settings?.enabled).toBe(true);
    expect(saved.etag).not.toBe(got.etag);

    const stale = await fail(clients().identity.updateSignUpSettings({ settings: next, etag: got.etag }));
    expect(stale instanceof ConnectError && stale.code).toBe(Code.Aborted);
    const noTerms = await fail(
      clients().identity.updateSignUpSettings({ settings: { ...next, termsUrl: "" }, etag: saved.etag }),
    );
    expect(noTerms instanceof ConnectError && noTerms.code).toBe(Code.InvalidArgument);
  });
});
