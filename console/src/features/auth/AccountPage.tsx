import { useState } from "react";
import { Alert } from "../../components/Alert";
import { PageHeader } from "../../components/PageHeader";
import { callInProgress, useOptionalSoftphone } from "../softphone/SoftphoneProvider";
import { useSession, useSessionController } from "./adapter";
import { ChangePasswordForm } from "./ChangePasswordForm";
import { GoogleSignInSection } from "./GoogleSignInSection";

// DISCONNECT_WAIT bounds how long Sign out waits for the browser phone to
// unregister before signing out anyway (design 7).
const DISCONNECT_WAIT = 2000;

// AccountPage: change password, Google sign-in and sign out (CONSOLE-DESIGN "Routes").
// With a must-change password it is the only page the console shows.
export function AccountPage() {
  const session = useSession();
  const controller = useSessionController();
  const phone = useOptionalSoftphone();
  const [busy, setBusy] = useState(false);

  // onSignOut ends the browser phone first, so its unregister leaves while
  // the session still allows the WebSocket, then signs out even if the
  // unregister has not finished within DISCONNECT_WAIT.
  async function onSignOut() {
    if (phone && callInProgress(phone.call) && !window.confirm("Signing out will end your call. Sign out anyway?")) return;
    setBusy(true);
    if (phone) {
      let timer: ReturnType<typeof setTimeout> | undefined;
      await Promise.race([
        phone.disconnect().catch(() => undefined),
        new Promise<void>((resolve) => {
          timer = setTimeout(resolve, DISCONNECT_WAIT);
        }),
      ]);
      clearTimeout(timer);
    }
    await controller.signOut().catch(() => undefined);
  }

  return (
    <section className="page" aria-labelledby="page-title">
      <PageHeader title="Account" />
      {session.passwordChangeRequired ? (
        <Alert tone="warning" title="Change your password to continue">
          <p>Your password was set by an administrator. Choose your own before using the console.</p>
        </Alert>
      ) : null}
      <ChangePasswordForm />
      <GoogleSignInSection />
      <section aria-labelledby="sign-out-title" className="account-section">
        <h2 id="sign-out-title">Sign out</h2>
        <p>Ends this session. Sessions in other browsers stay signed in.</p>
        <div className="form-actions">
          <button
            type="button"
            className="button"
            disabled={busy}
            onClick={() => void onSignOut()}
          >
            Sign out
          </button>
        </div>
      </section>
    </section>
  );
}
