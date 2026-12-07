import { Link } from "react-router";
import { callInProgress, useOptionalSoftphone } from "../softphone/SoftphoneProvider";
import { useSession } from "./adapter";

// TenantIndicator names the Tenant every action applies to, in the top
// bar, with a way to switch when the person has more than one.
export function TenantIndicator() {
  const session = useSession();
  const phone = useOptionalSoftphone();
  const current = session.memberships.find((m) => m.tenantId === session.access?.tenantId);
  if (!current) return null;
  return (
    <span className="tenant-indicator">
      <span className="visually-hidden">Tenant: </span>
      <strong>{current.tenantName}</strong>
      {session.memberships.length > 1 ? (
        <>
          {" "}
          {/* The visible word starts the spoken name (WCAG 2.5.3). */}
          <Link
            to="/select-tenant"
            aria-label="Switch tenant"
            onClick={(e) => {
              // A browser-phone call does not cross tenants: ask, and end
              // it only if the person agrees.
              if (!phone || !callInProgress(phone.call)) return;
              if (!window.confirm("Switching tenant will end your call. Switch anyway?")) {
                e.preventDefault();
                return;
              }
              // Not awaited, unlike Sign out: the session and the SIP
              // WebSocket stay valid during a tenant switch, so the
              // unregister can finish in the background. The provider
              // detaches this client first, so its late events cannot
              // touch a phone connected in the new tenant.
              void phone.disconnect().catch(() => undefined);
            }}
          >
            Switch
          </Link>
        </>
      ) : null}
    </span>
  );
}
