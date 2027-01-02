import { useRef, useState, type FormEvent } from "react";
import { Link, useSearchParams } from "react-router";
import { toApiError, type ApiError } from "../../api/errors";
import { Alert } from "../../components/Alert";
import { TextField } from "../../components/TextField";
import { useToast } from "../../components/Toast";
import { useGoogleLink, useSession, useSessionController, useUnlinkGoogle } from "./adapter";
import { throttleMessage } from "./copy";
import { useThrottle } from "./useThrottle";

const linkedSince = new Intl.DateTimeFormat(undefined, { dateStyle: "long" });

export const GOOGLE_COPY = {
  wrongPassword: "That password is not correct.",
  onlyWayIn: "Google is your only way to sign in, so it cannot be unlinked yet.",
  notLinked: "No Google account is linked any more.",
  unlinked: "Google account unlinked. Sign in with your email and password from now on.",
  loadFailed: "Your Google sign-in could not be loaded",
} as const;

// A wrong confirmation password comes back as INVALID_ARGUMENT (the
// session is fine); older servers said UNAUTHENTICATED.
const isWrongPassword = (e: ApiError) => e.kind === "invalid" || e.kind === "unauthenticated";

// GoogleSignInSection is the Account page's Google part: the linked
// account and Unlink when there is one, otherwise the Link flow. Both ask
// for the current password, so a borrowed session cannot change how the
// person signs in (D-67).
export function GoogleSignInSection() {
  const mustChange = useSession().passwordChangeRequired;
  const link = useGoogleLink();
  const [params, setParams] = useSearchParams();
  const justLinked = params.get("google") === "linked";
  const headingRef = useRef<HTMLHeadingElement>(null);

  return (
    <section aria-labelledby="google-title" className="account-section">
      <h2 id="google-title" ref={headingRef} tabIndex={-1}>
        Google sign-in
      </h2>
      {mustChange ? <p>Choose your own password first, then you can link or unlink a Google account here.</p> : null}
      {justLinked && link.data?.linked !== false ? (
        <Alert tone="success" title="Google account linked">
          <p>You can now sign in with that Google account.</p>
        </Alert>
      ) : null}
      {link.isPending && link.fetchStatus !== "idle" ? <p role="status">Loading your Google sign-in…</p> : null}
      {link.isError ? (
        <Alert tone="danger" title={GOOGLE_COPY.loadFailed}>
          <p>{link.error.message}</p>
        </Alert>
      ) : null}
      {link.data?.linked ? (
        <Linked
          email={link.data.email}
          linkedAt={link.data.linkedAt}
          passwordSet={link.data.passwordSet}
          onUnlinked={() => {
            // The unlink form is gone; land on the section, not the body.
            headingRef.current?.focus();
            if (justLinked) {
              const next = new URLSearchParams(params);
              next.delete("google");
              setParams(next, { replace: true });
            }
          }}
        />
      ) : link.data ? (
        <LinkForm />
      ) : null}
    </section>
  );
}

function Linked({ email, linkedAt, passwordSet, onUnlinked }: { email: string; linkedAt: Date | null; passwordSet: boolean; onUnlinked: () => void }) {
  const unlink = useUnlinkGoogle();
  const toast = useToast();
  const throttle = useThrottle();
  const passwordRef = useRef<HTMLInputElement>(null);
  const [password, setPassword] = useState("");
  const [fieldError, setFieldError] = useState<string | null>(null);
  const [failure, setFailure] = useState<string | null>(null);

  async function onSubmit(ev: FormEvent) {
    ev.preventDefault();
    setFailure(null);
    if (password === "") {
      setFieldError("Enter your password.");
      passwordRef.current?.focus();
      return;
    }
    setFieldError(null);
    try {
      await unlink.mutateAsync(password);
      toast.show(GOOGLE_COPY.unlinked);
      onUnlinked();
    } catch (err) {
      const e = toApiError(err);
      throttle.hold(e);
      if (isWrongPassword(e)) {
        setFieldError(GOOGLE_COPY.wrongPassword);
        passwordRef.current?.focus();
      } else if (e.kind === "throttled") setFailure(throttleMessage(e));
      else if (e.kind === "conflict") setFailure(GOOGLE_COPY.onlyWayIn);
      else if (e.kind === "not-found") setFailure(GOOGLE_COPY.notLinked);
      else setFailure(e.message);
    } finally {
      setPassword("");
    }
  }

  return (
    <>
      <p>
        Linked to <strong>{email}</strong>
        {linkedAt ? ` since ${linkedSince.format(linkedAt)}` : ""}.
      </p>
      {failure ? <Alert tone="danger" title={failure} focusOnMount /> : null}
      {passwordSet ? (
        <form onSubmit={(e) => void onSubmit(e)} noValidate>
          <p>Unlink it to stop signing in with Google. Re-enter your password to confirm it is you.</p>
          <TextField
            label="Your password"
            type="password"
            autoComplete="current-password"
            value={password}
            onChange={(e) => setPassword(e.target.value)}
            error={fieldError}
            inputRef={passwordRef}
          />
          <div className="form-actions">
            <button type="submit" className="button button-danger" disabled={unlink.isPending || throttle.blocked}>
              Unlink Google account
            </button>
          </div>
        </form>
      ) : (
        <>
          <p>{GOOGLE_COPY.onlyWayIn} To unlink it, first set a password. Choosing one signs you out everywhere.</p>
          <p>
            <Link to="/forgot-password">Get an email to set a password</Link>
          </p>
        </>
      )}
    </>
  );
}

function LinkForm() {
  const controller = useSessionController();
  const [password, setPassword] = useState("");
  const [failure, setFailure] = useState<string | null>(null);
  const [linking, setLinking] = useState(false);

  async function onLink() {
    setFailure(null);
    setLinking(true);
    try {
      window.location.assign(await controller.googleLinkURL(password));
    } catch (err) {
      const e = toApiError(err);
      setFailure(isWrongPassword(e) ? GOOGLE_COPY.wrongPassword : e.message);
      setLinking(false);
    }
  }

  return (
    <>
      {failure ? <Alert tone="danger" title={failure} /> : null}
      <p>Link a Google account to sign in with it later. Re-enter your password to confirm it is you.</p>
      <TextField label="Your password" type="password" autoComplete="current-password" value={password} onChange={(e) => setPassword(e.target.value)} />
      <div className="form-actions">
        <button type="button" className="button" disabled={linking || password === ""} onClick={() => void onLink()}>
          Link Google account
        </button>
      </div>
    </>
  );
}
