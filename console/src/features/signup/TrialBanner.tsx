import { useLocation } from "react-router";
import { Alert } from "../../components/Alert";
import { useSession } from "../auth/adapter";
import { TRIAL_OUTBOUND_BANNER, trialBannerText, trialDaysLeft } from "./copy";

// TrialBanner tells the members of a signed-up trial tenant how long the
// trial has left (specs/identity/trial-tenants). The end comes from the
// membership the server sent, so it is as fresh as the last refresh.
export function TrialBanner({ now = () => new Date() }: { now?: () => Date }) {
  const session = useSession();
  const current = session.memberships.find((m) => m.tenantId === session.access?.tenantId);
  const trial = current?.trial;
  if (!trial || trial.state !== "active" || !trial.endsAt) return null;
  return (
    <p className="trial-banner" role="status">
      <span>{trialBannerText(trialDaysLeft(trial.endsAt, now()))}</span>
      {trial.outboundApproved ? null : (
        <>
          {" · "}
          <span className="trial-banner-note">{TRIAL_OUTBOUND_BANNER}</span>
        </>
      )}
    </p>
  );
}

// SignUpNotice shows a message the sign-up callback passed in the
// navigation state, such as "You already have an account, so we signed
// you in". It lives in history state only: a reload keeps it, a new
// navigation drops it.
export function SignUpNotice() {
  const location = useLocation();
  const state: unknown = location.state;
  const notice = state !== null && typeof state === "object" && "notice" in state && typeof state.notice === "string" ? state.notice : null;
  if (!notice) return null;
  return <Alert tone="info" title={notice} />;
}
