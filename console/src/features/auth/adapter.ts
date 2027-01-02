import { timestampDate, type Timestamp } from "@bufbuild/protobuf/wkt";
import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { createContext, useContext, useSyncExternalStore } from "react";
import { useApiClients, type ApiClients } from "../../api/ApiProvider";
import { ApiError, callApi, toApiError } from "../../api/errors";
import { asSignUpError, SignUpRefusedError } from "../signup/refusal";
import { codePoints } from "../../components/text";
import {
  SignInMethod,
  SignUpOutcome,
  SignUpRefusalReason,
  TrialState,
  type AccessToken,
  type Membership as WireMembership,
  type RefreshSessionResponse,
  type SignInResponse,
} from "../../api/gen/atsapbx/v1/auth_pb";
import {
  statusFor,
  type AccessGrant,
  type Membership,
  type MembershipTrial,
  type SessionState,
  type SessionStore,
} from "./session";

// The auth feature adapter: the only code that calls AuthService. It keeps
// the in-memory session current and is the one place a refresh happens
// (HLD-19 §4).

// SignInMethodView is how an email signs in, as the console shows it.
export type SignInMethodView = { kind: "password" } | { kind: "sso"; providerName: string };

// PASSWORD_MIN and PASSWORD_MAX mirror the server's bounds so the form can
// say what is wrong before sending; the server still decides.
export const PASSWORD_MIN = 8;
export const PASSWORD_MAX = 64;

// passwordProblem returns why a new password would be refused, or null.
export function passwordProblem(password: string): string | null {
  const n = codePoints(password);
  if (n < PASSWORD_MIN) return `Use at least ${PASSWORD_MIN} characters.`;
  if (n > PASSWORD_MAX) return `Use no more than ${PASSWORD_MAX} characters.`;
  return null;
}

function dateOrNull(ts: Timestamp | undefined): Date | null {
  return ts ? timestampDate(ts) : null;
}

const trialStates: Partial<Record<TrialState, MembershipTrial["state"]>> = {
  [TrialState.ACTIVE]: "active",
  [TrialState.EXPIRED]: "expired",
  [TrialState.PURGE_DUE]: "purge-due",
  [TrialState.CONVERTED]: "converted",
};

function toMembership(m: WireMembership): Membership {
  const out: Membership = { tenantId: m.tenantId, tenantName: m.tenantName, principalId: m.principalId, roles: [...m.roles] };
  const state = trialStates[m.trialState];
  if (m.trial && state) {
    out.trial = { state, endsAt: dateOrNull(m.trialEndsAt), outboundApproved: m.trialOutboundApproved };
  }
  return out;
}

// SignInOptionsView is what the sign-in page may offer before an email
// is typed: Google, and self sign-up with its current terms.
export interface SignInOptionsView {
  googleEnabled: boolean;
  signUp: { enabled: boolean; termsUrl: string; termsVersion: string };
}

const noOptions: SignInOptionsView = { googleEnabled: false, signUp: { enabled: false, termsUrl: "", termsVersion: "" } };

// SignUpOutcomeView is what a Google callback did, when it finished a
// sign-up: a new company, or an existing account signed in.
export type SignUpOutcomeView = "tenant-created" | "existing-account" | null;

function toGrant(a: AccessToken | undefined): AccessGrant | null {
  if (!a || !a.token) return null;
  return { token: a.token, expiresAt: dateOrNull(a.expiresAt), tenantId: a.tenantId, principalId: a.principalId };
}

function toState(res: SignInResponse | RefreshSessionResponse): SessionState {
  const access = toGrant(res.access);
  const memberships = res.memberships.map(toMembership);
  return {
    status: statusFor(access, memberships),
    access,
    memberships,
    passwordChangeRequired: res.passwordChangeRequired,
    sessionExpiresAt: dateOrNull(res.sessionExpiresAt),
    endedReason: null,
    operatorContact: "",
  };
}

// withRefreshLock serializes refreshes across this browser's tabs. They
// share one cookie: two tabs refreshing with the same secret at once would
// look like a replay and end the session (D-62). Where the Web Locks API
// is missing, the call runs unguarded.
async function withRefreshLock<T>(run: () => Promise<T>): Promise<T> {
  const locks = (globalThis.navigator as Navigator | undefined)?.locks;
  if (!locks) return run();
  return locks.request("atsapbx-session-refresh", run);
}

// FRESH_MARGIN_MS is how close to expiry a token is renewed before a call
// that must not be retried.
const FRESH_MARGIN_MS = 60_000;

export interface SessionControllerOptions {
  // onScopeChange runs whenever the person or Tenant behind the token
  // changes (sign-in, Tenant switch, sign-out, session end), so no
  // server state from one scope is shown in another.
  onScopeChange?: () => void;
}

export class SessionController {
  private inflight: Promise<boolean> | null = null;
  private restoring: Promise<void> | null = null;

  constructor(
    private readonly auth: ApiClients["auth"],
    readonly store: SessionStore,
    private readonly options: SessionControllerOptions = {},
  ) {}

  private scopeChanged(): void {
    this.options.onScopeChange?.();
  }

  // endedTrial ends the session in memory as "trial-ended", keeping the
  // operator's contact for the "Your trial has ended" page, when err is
  // the server's TRIAL_ENDED refusal (self-signup-google design D4), and
  // reports whether it was.
  private endedTrial(err: unknown): boolean {
    const refused = err instanceof SignUpRefusedError ? err : asSignUpError(err);
    if (!(refused instanceof SignUpRefusedError) || refused.reason !== SignUpRefusalReason.TRIAL_ENDED) return false;
    this.scopeChanged();
    this.store.clear("trial-ended", refused.operatorContact);
    return true;
  }

  // restore tries the refresh cookie once on load.
  restore(): Promise<void> {
    this.restoring ??= (async () => {
      try {
        const res = await withRefreshLock(() => this.auth.refreshSession({}));
        this.store.set(toState(res));
      } catch (raw) {
        if (this.endedTrial(raw)) return;
        const err = toApiError(raw);
        this.store.clear(err.kind === "unavailable" ? "unavailable" : null);
      }
    })();
    return this.restoring;
  }

  async discover(email: string): Promise<SignInMethodView> {
    const res = await callApi(() => this.auth.discoverSignIn({ email }));
    return res.method === SignInMethod.SSO
      ? { kind: "sso", providerName: res.providerDisplayName }
      : { kind: "password" };
  }

  // googleEnabled is installation-wide and independent of an email, so
  // the Google button is shown before one is typed (D-67).
  async googleEnabled(): Promise<boolean> {
    return (await this.signInOptions()).googleEnabled;
  }

  // signInOptions never fails: an unreachable server offers neither.
  async signInOptions(): Promise<SignInOptionsView> {
    try {
      const res = await callApi(() => this.auth.getSignInOptions({}));
      return {
        googleEnabled: res.googleEnabled,
        signUp: { enabled: res.signupEnabled, termsUrl: res.signupTermsUrl, termsVersion: res.signupTermsVersion },
      };
    } catch {
      return noOptions;
    }
  }

  // googleSignUpURL starts "Sign up with Google". A refusal is a
  // SignUpRefusedError; anything else an ApiError.
  async googleSignUpURL(companyName: string, termsVersion: string, returnTo = "/"): Promise<string> {
    try {
      return (await this.auth.beginGoogleSignUp({ companyName, termsVersion, returnTo })).redirectUrl;
    } catch (err) {
      throw asSignUpError(err);
    }
  }

  async googleSignInURL(returnTo: string, inviteSecret = ""): Promise<string> {
    const res = await callApi(() => this.auth.beginGoogleSignIn({ returnTo, inviteSecret }));
    return res.redirectUrl;
  }

  // completeGoogle adopts the session the server started at the callback.
  // A sign-up refusal is a SignUpRefusedError; anything else an ApiError.
  async completeGoogle(state: string, code: string): Promise<SignUpOutcomeView> {
    let res: SignInResponse;
    try {
      res = await this.auth.completeGoogleSignIn({ state, code });
    } catch (err) {
      const refused = asSignUpError(err);
      this.endedTrial(refused);
      throw refused;
    }
    this.scopeChanged();
    this.store.set(toState(res));
    switch (res.signupOutcome) {
      case SignUpOutcome.TENANT_CREATED:
        return "tenant-created";
      case SignUpOutcome.EXISTING_ACCOUNT_SIGNED_IN:
        return "existing-account";
      case SignUpOutcome.UNSPECIFIED:
      default:
        return null;
    }
  }

  async googleLinkURL(currentPassword: string, returnTo = "/account"): Promise<string> {
    const res = await callApi(() => this.auth.beginGoogleLink({ currentPassword, returnTo }));
    return res.redirectUrl;
  }

  async completeGoogleLink(state: string, code: string): Promise<string> {
    return (await callApi(() => this.auth.completeGoogleLink({ state, code }))).email;
  }

  // signIn starts a session. A member of an ended trial is not refused as
  // unknown: the session ends as "trial-ended" with the contact.
  async signIn(email: string, password: string): Promise<void> {
    let res: SignInResponse;
    try {
      res = await this.auth.signIn({ email, password });
    } catch (err) {
      if (this.endedTrial(err)) return;
      throw toApiError(err);
    }
    this.scopeChanged();
    this.store.set(toState(res));
  }

  // chooseTenant issues an access token for one of the person's
  // memberships. Switching Tenant is the same call.
  async chooseTenant(tenantId: string): Promise<void> {
    const res = await callApi(() => withRefreshLock(() => this.auth.refreshSession({ tenantId })));
    this.scopeChanged();
    this.store.set(toState(res));
  }

  // refresh renews the access token for the current Tenant after the
  // server refused it. Concurrent callers share one attempt; a failure
  // ends the session in memory and the route guard returns to sign-in.
  refresh = (): Promise<boolean> => {
    this.inflight ??= (async () => {
      try {
        const res = await withRefreshLock(() => this.auth.refreshSession({}));
        this.store.set(toState(res));
        return this.store.get().status === "signed-in";
      } catch (err) {
        if (this.endedTrial(err)) return false;
        this.scopeChanged();
        this.store.clear("expired");
        return false;
      } finally {
        this.inflight = null;
      }
    })();
    return this.inflight;
  };

  // signOut ends the session on the server, then forgets it here whether
  // or not the server could be reached: the person asked to leave.
  async signOut(): Promise<void> {
    try {
      await callApi(() => this.auth.signOut({}));
    } finally {
      this.scopeChanged();
      this.store.clear("signed-out");
    }
  }

  // ensureFresh renews a token that expires within FRESH_MARGIN_MS, for
  // calls whose refusal cannot be told apart from an expired token.
  private async ensureFresh(): Promise<void> {
    const expiresAt = this.store.get().access?.expiresAt;
    if (expiresAt && expiresAt.getTime() - Date.now() < FRESH_MARGIN_MS) {
      await this.refresh();
    }
  }

  // changePassword checks the current password and sets the new one. The
  // server ends every other session of the person; this one continues,
  // and is renewed so a must-change token becomes a normal one.
  async changePassword(currentPassword: string, newPassword: string): Promise<void> {
    await this.ensureFresh();
    await callApi(() => this.auth.changePassword({ currentPassword, newPassword }));
    const res = await callApi(() => withRefreshLock(() => this.auth.refreshSession({})));
    this.store.set(toState(res));
  }

  async requestPasswordReset(email: string): Promise<void> {
    await callApi(() => this.auth.requestPasswordReset({ email }));
  }

  async completePasswordReset(secret: string, newPassword: string): Promise<void> {
    await callApi(() => this.auth.completePasswordReset({ secret, newPassword }));
  }
}

export const SessionContext = createContext<SessionController | null>(null);

export function useSessionController(): SessionController {
  const controller = useContext(SessionContext);
  if (!controller) throw new Error("useSessionController must be used inside SessionContext");
  return controller;
}

export function useSession(): SessionState {
  const { store } = useSessionController();
  return useSyncExternalStore(store.subscribe, store.get, store.get);
}

// --- the signed-in person's Google link (Account page) -----------------

// GoogleLinkView is the signed-in person's own Google link, as the
// Account page shows it. passwordSet false means Google is their only way
// to sign in, so the server refuses to unlink it.
export type GoogleLinkView =
  | { linked: false; passwordSet: boolean }
  | { linked: true; email: string; linkedAt: Date | null; passwordSet: boolean };

// googleLinkKeys are keyed by the person's principal, so a tenant switch
// or another sign-in in the same tab never shows a stale link.
export const googleLinkKeys = {
  state: (principalId: string) => ["account", "google-link", principalId] as const,
};

// useGoogleLink reads the caller's own link. Not while a must-change
// password holds the session: that token may only change the password.
export function useGoogleLink() {
  const { auth } = useApiClients();
  const session = useSession();
  const principalId = session.access?.principalId ?? "";
  return useQuery<GoogleLinkView, ApiError>({
    queryKey: googleLinkKeys.state(principalId),
    queryFn: () =>
      callApi(async () => {
        const res = await auth.getGoogleLink({});
        return res.linked
          ? { linked: true, email: res.email, linkedAt: res.linkedAt ? timestampDate(res.linkedAt) : null, passwordSet: res.passwordSet }
          : { linked: false, passwordSet: res.passwordSet };
      }),
    enabled: principalId !== "" && !session.passwordChangeRequired,
  });
}

// useUnlinkGoogle removes the link after the current password. The
// password is a mutation variable, so the mutation is never cached
// (gcTime 0) and the state is refetched rather than assumed.
export function useUnlinkGoogle() {
  const { auth } = useApiClients();
  const queryClient = useQueryClient();
  const principalId = useSession().access?.principalId ?? "";
  return useMutation<void, ApiError, string>({
    mutationFn: (currentPassword) =>
      callApi(async () => {
        await auth.unlinkGoogle({ currentPassword });
      }),
    gcTime: 0,
    onSettled: () => queryClient.invalidateQueries({ queryKey: googleLinkKeys.state(principalId) }),
  });
}
