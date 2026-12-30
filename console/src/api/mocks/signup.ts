// Test-only MSW handlers for the self sign-up contract (self-signup-google
// task 1.2c), typed by the generated AuthService and IdentityService
// descriptors like the agent, queue and voicemail mocks: requests are
// decoded with their generated schema and responses built with create(),
// so a contract change breaks these mocks at compile time. The console
// builds the sign-up page, the callback outcomes and Settings → Sign-up
// against them until task 1.4 lands the backend. They are stateless apart
// from the settings etag, which each handler set starts afresh.
import {
  create,
  fromJson,
  toJson,
  type DescMessage,
  type DescMethodUnary,
  type DescService,
  type JsonObject,
  type MessageInitShape,
  type MessageShape,
} from "@bufbuild/protobuf";
import { http, HttpResponse } from "msw";
import { AuthService, SignUpRefusalReason, SignUpRefusalSchema } from "../gen/atsapbx/v1/auth_pb";
import { IdentityService, SignUpSettingsSchema, type SignUpSettings } from "../gen/atsapbx/v1/identity_pb";
import { errorDetail } from "../testing";
import { ConnectRefusal } from "./agent";

const base = "http://localhost:3000";

const httpStatus: Record<ConnectRefusal["code"], number> = {
  invalid_argument: 400,
  not_found: 404,
  failed_precondition: 400,
  permission_denied: 403,
  already_exists: 409,
  aborted: 409,
  resource_exhausted: 429,
};

function handler<I extends DescMessage, O extends DescMessage>(
  service: DescService,
  method: DescMethodUnary<I, O>,
  answer: (req: MessageShape<I>) => MessageInitShape<O> | ConnectRefusal,
) {
  return http.post<never, JsonObject>(`${base}/${service.typeName}/${method.name}`, async ({ request }) => {
    const out = answer(fromJson(method.input, await request.json()));
    if (out instanceof ConnectRefusal) {
      return HttpResponse.json({ code: out.code, message: out.message, details: out.details }, { status: httpStatus[out.code] });
    }
    return HttpResponse.json(toJson(method.output, create(method.output, out)));
  });
}

// RefusalReason is every reason a refusal can carry.
export type RefusalReason = Exclude<SignUpRefusalReason, SignUpRefusalReason.UNSPECIFIED>;

// The console's fixed texts, one per refusal reason (specs/identity/self-signup).
export const signUpRefusalTexts: Record<RefusalReason, string> = {
  [SignUpRefusalReason.UNAVAILABLE]: "Sign-up is not available",
  [SignUpRefusalReason.COMPANY_NAME]: "Enter your company name (up to 100 characters)",
  [SignUpRefusalReason.TERMS]: "Accept the terms to continue",
  [SignUpRefusalReason.THROTTLED]: "Too many sign-up attempts. Try again later",
  [SignUpRefusalReason.CLOSED]: "Sign-up is closed right now",
  [SignUpRefusalReason.EMAIL_EXISTS]: "An account with this email already exists. Sign in, then link Google from Account",
  [SignUpRefusalReason.DOMAIN_BLOCKED]: "Use a work or personal email that isn't temporary",
  [SignUpRefusalReason.DOMAIN_NOT_ALLOWED]: "Sign-up isn't open to this email domain",
  [SignUpRefusalReason.ALREADY_TRIALLED]: "This email has already had a trial",
  [SignUpRefusalReason.TRIAL_ENDED]: "Your trial has ended",
};

// refusal answers with a SignUpRefusal detail, as the server will.
export function signUpRefusal(
  code: ConnectRefusal["code"],
  reason: RefusalReason,
  extra: { retryAfterSeconds?: number; operatorContact?: string } = {},
): ConnectRefusal {
  return new ConnectRefusal(code, signUpRefusalTexts[reason], [errorDetail(SignUpRefusalSchema, { reason, ...extra })]);
}

export const signUpTerms = { url: "https://example.cm/terms", version: "2026-12" } as const;
export const signUpRedirectUrl = "https://accounts.google.com/o/oauth2/v2/auth?state=mock";

export const defaultSignUpSettings: SignUpSettings = create(SignUpSettingsSchema, {
  enabled: false,
  residencyZone: "EU",
  trialDays: 14,
  trialMaxExtensions: 5,
  trialMaxConcurrentCalls: 2,
  perAddressBeginsPerHour: 10,
  perAddressTrialsPerDay: 3,
  globalTrialsPerHour: 20,
  globalTrialsPerDay: 100,
});

const denied = () => new ConnectRefusal("permission_denied", "permission denied");

// signUpHandlersAs answers the sign-up contract with sign-up on or off,
// for a platform administrator or anyone else.
export function signUpHandlersAs(opts: { enabled: boolean; platformAdmin: boolean }) {
  let settings = create(SignUpSettingsSchema, {
    ...defaultSignUpSettings,
    enabled: opts.enabled,
    termsUrl: opts.enabled ? signUpTerms.url : "",
    termsVersion: opts.enabled ? signUpTerms.version : "",
  });
  let etag = "1";
  return [
    handler(AuthService, AuthService.method.getSignInOptions, () => ({
      googleEnabled: true,
      signupEnabled: settings.enabled,
      signupTermsUrl: settings.enabled ? settings.termsUrl : "",
      signupTermsVersion: settings.enabled ? settings.termsVersion : "",
    })),
    handler(AuthService, AuthService.method.beginGoogleSignUp, (req) => {
      if (!settings.enabled) return signUpRefusal("failed_precondition", SignUpRefusalReason.UNAVAILABLE);
      const name = req.companyName.trim();
      // Code points, as the server counts runes.
      if (name === "" || Array.from(name).length > 100) return signUpRefusal("invalid_argument", SignUpRefusalReason.COMPANY_NAME);
      if (req.termsVersion !== settings.termsVersion) return signUpRefusal("invalid_argument", SignUpRefusalReason.TERMS);
      return { redirectUrl: signUpRedirectUrl };
    }),
    handler(IdentityService, IdentityService.method.getSignUpSettings, () =>
      opts.platformAdmin ? { settings, etag } : denied(),
    ),
    handler(IdentityService, IdentityService.method.updateSignUpSettings, (req) => {
      if (!opts.platformAdmin) return denied();
      if (req.etag === "") return new ConnectRefusal("invalid_argument", "etag is required");
      if (req.etag !== etag) return new ConnectRefusal("aborted", "Someone else changed these settings; reload");
      const next = req.settings ?? defaultSignUpSettings;
      if (next.enabled && (next.termsUrl === "" || next.termsVersion === "")) {
        return new ConnectRefusal("invalid_argument", "Add the terms before turning sign-up on");
      }
      if (next.trialDays < 1 || next.trialDays > 90) return new ConnectRefusal("invalid_argument", "Trial length must be 1-90 days");
      settings = next;
      etag = String(Number(etag) + 1);
      return { settings, etag };
    }),
  ];
}

// The default: sign-up off, caller not a platform administrator.
export const signUpHandlers = signUpHandlersAs({ enabled: false, platformAdmin: false });
