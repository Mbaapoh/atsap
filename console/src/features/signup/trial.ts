import { errorDetail } from "../../api/errors";
import { useSession } from "../auth/adapter";
import type { MembershipTrial } from "../auth/session";
import { TRIAL_TRUNK_REASON, TRIAL_TRUNK_TEXT, trialExtensionLimitText } from "./copy";

// useActiveTrial returns the current tenant's trial while it is active,
// or null for an ordinary tenant (specs/identity/trial-tenants).
export function useActiveTrial(): MembershipTrial | null {
  const session = useSession();
  const trial = session.memberships.find((m) => m.tenantId === session.access?.tenantId)?.trial;
  return trial && trial.state === "active" ? trial : null;
}

// TrialRefusal is a trial-limit refusal in console words: the extension
// limit or the trunk approval (self-signup-google 2.5). Its message is
// fixed console copy, never the server's.
export class TrialRefusal extends Error {
  constructor(message: string) {
    super(message);
    this.name = "TrialRefusal";
  }
}

// trialRefusal recognises the server's fixed trial refusals in a failed
// call, by their exact text, and returns them as console copy, or null.
export function trialRefusal(err: unknown): TrialRefusal | null {
  const detail = errorDetail(err);
  if (detail.kind !== "conflict") return null;
  const limit = trialExtensionLimitText(detail.rawMessage);
  if (limit) return new TrialRefusal(limit);
  if (detail.rawMessage === TRIAL_TRUNK_TEXT) return new TrialRefusal(TRIAL_TRUNK_REASON);
  return null;
}
