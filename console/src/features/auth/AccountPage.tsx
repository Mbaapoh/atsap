import { useState } from "react";
import { useSearchParams } from "react-router";
import { toApiError } from "../../api/errors";
import { Alert } from "../../components/Alert";
import { PageHeader } from "../../components/PageHeader";
import { TextField } from "../../components/TextField";
import { callInProgress, useOptionalSoftphone } from "../softphone/SoftphoneProvider";
import { useSession, useSessionController } from "./adapter";
import { ChangePasswordForm } from "./ChangePasswordForm";

// DISCONNECT_WAIT bounds how long Sign out waits for the browser phone to
// unregister before signing out anyway (design 7).
const DISCONNECT_WAIT = 2000;

// AccountPage: change password and sign out (CONSOLE-DESIGN "Routes").
// With a must-change password it is the only page the console shows.
export function AccountPage() {
  const session = useSession();
  const controller = useSessionController();
  const phone = useOptionalSoftphone();
  const [busy, setBusy] = useState(false);
  const [params] = useSearchParams();
  const [linkPassword, setLinkPassword] = useState("");
  const [linkFailure, setLinkFailure] = useState<string | null>(null);
  const [linking, setLinking] = useState(false);

  async function onLinkGoogle() {
    setLinkFailure(null);
    setLinking(true);
    try {
      window.location.assign(await controller.googleLinkURL(linkPassword));
    } catch (err) {
      setLinkFailure(toApiError(err).kind === "unauthenticated" ? "That password is not correct." : toApiError(err).message);
      setLinking(false);
    }
  }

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
      <section aria-labelledby="google-title" className="account-section">
        <h2 id="google-title">Google sign-in</h2>
        {params.get("google") === "linked" ? (
          <Alert tone="success" title="Google account linked">
            <p>You can now sign in with that Google account.</p>
          </Alert>
        ) : null}
        {linkFailure ? <Alert tone="danger" title={linkFailure} /> : null}
        <p>Link a Google account to sign in with it later. Re-enter your password to confirm it is you.</p>
        <div className="field">
          <TextField label="Your password" type="password" autoComplete="current-password" value={linkPassword} onChange={(e) => setLinkPassword(e.target.value)} />
        </div>
        <div className="form-actions">
          <button type="button" className="button" disabled={linking || linkPassword === ""} onClick={() => void onLinkGoogle()}>
            Link Google account
          </button>
        </div>
      </section>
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
