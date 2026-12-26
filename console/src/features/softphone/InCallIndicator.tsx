import { useEffect, useState } from "react";
import { Link, useLocation } from "react-router";
import { usePermissions } from "../auth/permissions";
import { formatDuration } from "../calls/session";
import { useExtensionDirectory } from "../extensions/adapter";
import { remoteLabel } from "./remote";
import { useSoftphone } from "./SoftphoneProvider";

// InCallIndicator is the shell's region for a browser-phone call in
// progress (softphone-call-presence, design D1/D2): on every page but
// /phone, which has its own controls, it names the other party, shows how
// long the call has run, links back to the phone page and hangs up.
//
// It never takes focus. Its live status sits beside the region and is
// always mounted, so a screen reader hears the call start, the answer and
// the end (after the region has gone), but not the clock: the ticking
// time is aria-hidden and only a whole-minute duration is readable.

// coarseDuration is the call time a screen reader reads, in whole minutes.
export function coarseDuration(seconds: number): string {
  const minutes = Math.floor(seconds / 60);
  if (minutes < 1) return "Call time: under a minute";
  return `Call time: ${minutes} ${minutes === 1 ? "minute" : "minutes"}`;
}

export function InCallIndicator() {
  const phone = useSoftphone();
  const { canAdminister } = usePermissions();
  const onPhonePage = useLocation().pathname === "/phone";
  const active = (phone.call === "calling" || phone.call === "in-call") && !onPhonePage;
  const directory = useExtensionDirectory(canAdminister && active);
  const [now, setNow] = useState(() => Date.now());

  // ended is true once a call this region showed has ended, so its end is
  // announced here; a call that ended on the phone page is not.
  const [ended, setEnded] = useState(false);
  const [seen, setSeen] = useState({ active, onPhonePage });
  if (seen.active !== active || seen.onPhonePage !== onPhonePage) {
    setSeen({ active, onPhonePage });
    setEnded(seen.active && !active && !onPhonePage && phone.call === "ended");
  }

  const { answeredAt } = phone;
  const ticking = active && answeredAt !== null;
  useEffect(() => {
    if (!ticking) return undefined;
    const id = window.setInterval(() => setNow(Date.now()), 1000);
    return () => window.clearInterval(id);
  }, [ticking]);

  const who = remoteLabel(phone.remote, directory.data ?? []);
  const calling = phone.call === "calling";
  const heading = calling ? `Calling ${who}…` : `In call with ${who}`;
  const announcement = active ? heading : ended && phone.call === "ended" ? "Call ended" : "";
  const seconds = answeredAt === null ? 0 : Math.max(0, Math.floor((now - answeredAt) / 1000));

  return (
    <>
      {active ? (
        <section className="in-call" aria-label="Browser phone call">
          <span className="in-call-icon" aria-hidden="true">
            ☎
          </span>
          <div className="in-call-text">
            <strong>{heading}</strong>
            {answeredAt !== null ? (
              <span className="in-call-duration">
                <time dateTime={`PT${seconds}S`} aria-hidden="true">
                  {formatDuration(seconds)}
                </time>
                <span className="visually-hidden">{coarseDuration(seconds)}</span>
              </span>
            ) : null}
          </div>
          <div className="in-call-actions">
            <Link to="/phone" className="button">
              Return to call
            </Link>
            <button type="button" className={`button ${calling ? "button-danger-outline" : "button-danger"}`} onClick={() => void phone.hangup()}>
              {calling ? "Cancel" : "Hang up"}
            </button>
          </div>
        </section>
      ) : null}
      <div className="visually-hidden" role="status" aria-live="polite">
        {announcement}
      </div>
    </>
  );
}
