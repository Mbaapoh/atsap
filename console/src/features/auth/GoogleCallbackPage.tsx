import { useEffect, useRef, useState } from "react";
import { Link, useNavigate, useSearchParams } from "react-router";
import { toApiError } from "../../api/errors";
import { Alert } from "../../components/Alert";
import { useSession, useSessionController } from "./adapter";
import { AuthLayout } from "./AuthLayout";
import { WRONG_CREDENTIALS } from "./copy";
import { takeGoogleReturn, takeSignUp } from "./googleReturn";
import { SIGNUP_EXISTING_NOTICE, SIGNUP_FAILED } from "../signup/copy";
import { SignUpRefusedError } from "../signup/refusal";
import { SignUpRefusalReason } from "../../api/gen/atsapbx/v1/auth_pb";

// GoogleCallbackPage finishes "Sign in with Google" (D-67). Google sends
// the browser here with code and state. A signed-in person is linking an
// account; everyone else is signing in. The server decides which is valid
// from the state it issued.
export function GoogleCallbackPage() {
  const [params] = useSearchParams();
  const controller = useSessionController();
  const session = useSession();
  const navigate = useNavigate();
  const [failure, setFailure] = useState<string | null>(null);
  const started = useRef(false);
  const code = params.get("code") ?? "";
  const state = params.get("state") ?? "";
  const oauthError = params.get("error");
  const early =
    oauthError !== null
      ? oauthError === "access_denied"
        ? "Google sign-in was cancelled."
        : "Google could not complete the sign-in."
      : !code || !state
        ? "This sign-in link is incomplete. Start again from the sign-in page."
        : null;

  // The stored return path is read once on every exit — cancelled,
  // refused, incomplete or completed — so a later sign-in never reuses it.
  useEffect(() => {
    if (early !== null) {
      takeGoogleReturn();
      takeSignUp();
    }
  }, [early]);

  useEffect(() => {
    if (early !== null || started.current || session.status === "restoring") return;
    started.current = true;
    void (async () => {
      try {
        if (session.status === "signed-in") {
          await controller.completeGoogleLink(state, code);
          takeGoogleReturn();
          void navigate("/account?google=linked", { replace: true });
          return;
        }
        const signingUp = takeSignUp();
        try {
          const outcome = await controller.completeGoogle(state, code);
          // A new company opens on its overview, where the trial banner
          // shows; an existing account is told why no company was made.
          const to = takeGoogleReturn();
          void navigate(outcome === "tenant-created" ? "/" : to, {
            replace: true,
            state: outcome === "existing-account" ? { notice: SIGNUP_EXISTING_NOTICE } : undefined,
          });
        } catch (err) {
          takeGoogleReturn();
          if (err instanceof SignUpRefusedError && err.reason === SignUpRefusalReason.TRIAL_ENDED) {
            // The controller ended the session as "trial-ended" with the
            // contact; that page explains it (design D4).
            void navigate("/trial-ended", { replace: true });
            return;
          }
          if (err instanceof SignUpRefusedError) {
            setFailure(err.text);
            return;
          }
          const e = toApiError(err);
          if (e.kind === "unauthenticated") setFailure(WRONG_CREDENTIALS);
          else setFailure(signingUp && e.kind === "unknown" ? SIGNUP_FAILED : e.message);
        }
      } catch (err) {
        takeGoogleReturn();
        const e = toApiError(err);
        setFailure(e.kind === "unauthenticated" ? WRONG_CREDENTIALS : e.message);
      }
    })();
  }, [code, controller, early, navigate, session.status, state]);

  const shown = early ?? failure;
  return (
    <AuthLayout title="Google sign-in">
      {shown ? (
        <Alert tone="danger" title={shown} focusOnMount>
          <p>
            <Link to="/sign-in">Back to sign in</Link>
          </p>
        </Alert>
      ) : (
        <p role="status">Completing Google sign-in…</p>
      )}
    </AuthLayout>
  );
}
