import { useEffect, useState, type FormEvent } from "react";
import { Link, Navigate } from "react-router";
import { toApiError } from "../../api/errors";
import { Alert } from "../../components/Alert";
import { TextField } from "../../components/TextField";
import { useSession, useSessionController, type SignInOptionsView } from "../auth/adapter";
import { AuthLayout } from "../auth/AuthLayout";
import { rememberGoogleReturn, rememberSignUp } from "../auth/googleReturn";
import { COMPANY_NAME_MAX, signUpRefusalTexts } from "./copy";
import { SignUpRefusedError } from "./refusal";
import { SignUpRefusalReason } from "../../api/gen/atsapbx/v1/auth_pb";

// SignUpPage starts "Sign up with Google" (D-111, design D10): the
// company name and the current terms, then Google. Nothing is created
// until Google answers; the callback finishes it.
export function SignUpPage() {
  const session = useSession();
  const controller = useSessionController();
  const [options, setOptions] = useState<SignInOptionsView | null>(null);
  const [company, setCompany] = useState("");
  const [accepted, setAccepted] = useState(false);
  const [nameError, setNameError] = useState<string | null>(null);
  const [failure, setFailure] = useState<string | null>(null);
  const [busy, setBusy] = useState(false);

  useEffect(() => {
    let live = true;
    void controller.signInOptions().then((o) => {
      if (live) setOptions(o);
    });
    return () => {
      live = false;
    };
  }, [controller]);

  if (session.status === "signed-in" || session.status === "choosing-tenant") return <Navigate to="/" replace />;
  if (options === null) {
    return (
      <AuthLayout title="Sign up">
        <p role="status">Loading…</p>
      </AuthLayout>
    );
  }
  if (!options.signUp.enabled) {
    return (
      <AuthLayout title="Sign up">
        <Alert tone="info" title={signUpRefusalTexts[SignUpRefusalReason.UNAVAILABLE]} focusOnMount>
          <p>
            <Link to="/sign-in">Back to sign in</Link>
          </p>
        </Alert>
      </AuthLayout>
    );
  }
  const terms = options.signUp;

  async function onSubmit(e: FormEvent) {
    e.preventDefault();
    setFailure(null);
    const name = company.trim();
    if (name === "" || Array.from(name).length > COMPANY_NAME_MAX) {
      setNameError(signUpRefusalTexts[SignUpRefusalReason.COMPANY_NAME]);
      return;
    }
    setNameError(null);
    setBusy(true);
    try {
      const url = await controller.googleSignUpURL(name, terms.termsVersion, "/");
      rememberGoogleReturn("/");
      rememberSignUp();
      window.location.assign(url);
    } catch (err) {
      setBusy(false);
      if (err instanceof SignUpRefusedError) {
        if (err.reason === SignUpRefusalReason.COMPANY_NAME) setNameError(err.text);
        else setFailure(err.text);
        return;
      }
      setFailure(toApiError(err).message);
    }
  }

  return (
    <AuthLayout title="Sign up">
      {failure ? <Alert tone="danger" title={failure} focusOnMount /> : null}
      <p>Create a company and try AtsaPBX free. You'll sign in with Google.</p>
      <form onSubmit={(e) => void onSubmit(e)} noValidate>
        <TextField
          label="Company name"
          name="organization"
          autoComplete="organization"
          value={company}
          onChange={(e) => setCompany(e.target.value)}
          error={nameError}
          maxLength={COMPANY_NAME_MAX}
          required
        />
        <div className="field">
          <label>
            <input type="checkbox" checked={accepted} onChange={(e) => setAccepted(e.target.checked)} /> I accept the{" "}
            <a href={terms.termsUrl} target="_blank" rel="noreferrer noopener">
              terms of service
            </a>
          </label>
        </div>
        <div className="form-actions">
          <button type="submit" className="button button-primary" disabled={busy || !accepted}>
            Sign up with Google
          </button>
        </div>
      </form>
      <p className="auth-footer">
        Already have an account? <Link to="/sign-in">Sign in</Link>
      </p>
    </AuthLayout>
  );
}
