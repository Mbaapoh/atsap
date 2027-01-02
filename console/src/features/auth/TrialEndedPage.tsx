import { Link } from "react-router";
import { useSession, useSessionController } from "./adapter";
import { AuthLayout } from "./AuthLayout";

// TrialEndedPage is where a person lands when they authenticated but every
// company they belong to is a trial that has ended (self-signup-google
// design D4, spec "Signing in to an ended trial explains itself"). It says
// so and who to contact; no session reaches the company. The contact is
// the one the server sent with TRIAL_ENDED, held in memory only.
export function TrialEndedPage() {
  const { operatorContact } = useSession();
  const controller = useSessionController();
  const contact = operatorContact.trim();
  const isEmail = /^[^\s@]+@[^\s@]+\.[^\s@]+$/.test(contact);
  return (
    <AuthLayout title="Your trial has ended">
      <p>Your company's trial is over, so you can't sign in and its phones can't make or take new calls. Your company's data is kept.</p>
      {contact ? (
        <p>
          To extend the trial or keep your company, contact{" "}
          {isEmail ? <a href={`mailto:${contact}`}>{contact}</a> : <strong>{contact}</strong>}.
        </p>
      ) : (
        <p>To extend the trial or keep your company, contact the company that provides this service.</p>
      )}
      <p>
        {/* Forgetting the reason lets the sign-in page show its form again. */}
        <Link to="/sign-in" onClick={() => controller.store.clear()}>
          Back to sign in
        </Link>
      </p>
    </AuthLayout>
  );
}
