import { NavLink } from "react-router";
import { usePermissions } from "../features/auth/permissions";
import { useIsAgent } from "../features/agent/adapter";
import { useOffersVoicemail } from "../features/voicemail/adapter";
import { primaryNav } from "./nav";

// NavLinks is the navigation list, shared by the desktop rail and the
// small-screen drawer so the two can never disagree.
export function NavLinks({ onNavigate }: { onNavigate?: () => void }) {
  const { canAdminister, isPlatformAdmin, readsQueues, readsPeople, readsTelephonyConfig } = usePermissions();
  const isAgent = useIsAgent();
  const offersVoicemail = useOffersVoicemail();
  const items = primaryNav.filter(
    (item) =>
      (!item.adminOnly || canAdminister) &&
      (!item.agentOnly || isAgent) &&
      (!item.queueReaders || readsQueues) &&
      (!item.peopleReaders || readsPeople) &&
      (!item.configReaders || readsTelephonyConfig) &&
      (!item.voicemail || offersVoicemail) &&
      (!item.platformOnly || isPlatformAdmin),
  );
  return (
    <>
      <ul className="nav-list">
        {items.map((item) => (
          <li key={item.path}>
            <NavLink to={item.path} end={item.path === "/"} onClick={onNavigate}>
              {item.label}
            </NavLink>
          </li>
        ))}
      </ul>
      <ul className="nav-list utility">
        <li>
          <NavLink to="/account" onClick={onNavigate}>
            Account
          </NavLink>
        </li>
      </ul>
    </>
  );
}
