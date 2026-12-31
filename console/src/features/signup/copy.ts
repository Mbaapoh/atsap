import { SignUpRefusalReason } from "../../api/gen/atsapbx/v1/auth_pb";

// The console's fixed sign-up texts (specs/identity/self-signup). The
// server's own message is never shown: the refusal's reason picks the text.

// RefusalReason is every reason a refusal can carry.
export type RefusalReason = Exclude<SignUpRefusalReason, SignUpRefusalReason.UNSPECIFIED>;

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

export const SIGNUP_FAILED = "We couldn't create your company. Try again.";
export const SIGNUP_EXISTING_NOTICE = "You already have an account, so we signed you in";
export const COMPANY_NAME_MAX = 100;

// retryText says when a throttled visitor may try again, in whole minutes.
export function retryText(seconds: number): string {
  const minutes = Math.max(1, Math.ceil(seconds / 60));
  return minutes === 1 ? "Try again in 1 minute." : `Try again in ${minutes} minutes.`;
}

// trialDaysLeft counts whole days to the trial's end, rounding up, never
// below zero.
export function trialDaysLeft(endsAt: Date, now: Date): number {
  return Math.max(0, Math.ceil((endsAt.getTime() - now.getTime()) / 86_400_000));
}

export function trialBannerText(days: number): string {
  return days === 1 ? "Trial: 1 day left" : `Trial: ${days} days left`;
}

// Trial refusals (self-signup-google 2.5). The server sends these exact
// texts as failed preconditions (pbx/rpc); the console recognises them in
// rawMessage and shows its own copy, never the raw message.
export const TRIAL_OUTBOUND_TEXT = "Outbound calls need approval during your trial";
export const TRIAL_TRUNK_TEXT = "Carrier trunks need approval during your trial";
export const TRIAL_OUTBOUND_BANNER = "Outbound calls need approval";
export const TRIAL_TRUNK_REASON = "Carrier trunks need approval during your trial. Ask your platform administrator to approve outbound calling.";

const TRIAL_EXTENSIONS = /^Your trial allows (\d+) extensions?$/;

// trialExtensionLimitText returns the console's text for a trial's
// extension limit when raw is that refusal, or null.
export function trialExtensionLimitText(raw: string): string | null {
  const m = TRIAL_EXTENSIONS.exec(raw);
  if (!m) return null;
  const n = Number(m[1]);
  return n === 1 ? "Your trial allows 1 extension" : `Your trial allows ${n} extensions`;
}
