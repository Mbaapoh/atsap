import { useId, useState, type FormEvent } from "react";
import { toApiError } from "../../api/errors";
import { Alert } from "../../components/Alert";
import { Modal } from "../../components/Modal";
import { TextField } from "../../components/TextField";
import { useToast } from "../../components/Toast";
import { passwordProblem } from "../auth/adapter";
import { usePermissions } from "../auth/permissions";
import { useAddUser } from "./adapter";

const EMAIL = /^[^\s@]+@[^\s@]+$/;

// AddUserDialog adds a person to this tenant with one role. The copy never
// says whether the email already has an account elsewhere: the same
// words, and the same confirmation, apply either way (D-61). When the
// server has no mail configured, the dialog stays open and says the
// invitation was not sent and how to give the person a password instead,
// rather than confirming as if it had gone out.
export function AddUserDialog({ open, onClose }: { open: boolean; onClose: () => void }) {
  const titleId = useId();
  const roleId = useId();
  const { grantableRoles } = usePermissions();
  const { add } = useAddUser();
  const toast = useToast();
  const [email, setEmail] = useState("");
  const [name, setName] = useState("");
  const [role, setRole] = useState("AGENT");
  const [password, setPassword] = useState("");
  const [errors, setErrors] = useState<{ email?: string; name?: string; password?: string }>({});
  const [failure, setFailure] = useState<string | null>(null);
  const [busy, setBusy] = useState(false);
  // notSent is the added person's name when their invitation could not be
  // emailed; the dialog then shows what to do instead.
  const [notSent, setNotSent] = useState<string | null>(null);

  function reset() {
    setEmail("");
    setName("");
    setRole("AGENT");
    setPassword("");
    setErrors({});
    setFailure(null);
    setNotSent(null);
  }

  async function onSubmit(ev: FormEvent) {
    ev.preventDefault();
    setFailure(null);
    const found = {
      email: EMAIL.test(email.trim()) ? undefined : "Enter an email address, like name@example.com.",
      name: name.trim() ? undefined : "Enter the person's name.",
      password: password ? (passwordProblem(password) ?? undefined) : undefined,
    };
    setErrors(found);
    if (found.email || found.name || found.password) return;
    setBusy(true);
    try {
      const invitation = await add({ email: email.trim(), displayName: name.trim(), role, initialPassword: password });
      if (invitation === "not-sent") {
        setNotSent(name.trim());
        return;
      }
      toast.show(`${name.trim()} added to this tenant.`);
      reset();
      onClose();
    } catch (err) {
      const e = toApiError(err);
      if (e.kind === "exists") setErrors({ email: "This person is already a member of this tenant." });
      else if (e.kind === "invalid") setFailure("Some details are not valid. Check the email address and password.");
      else if (e.kind === "forbidden") setFailure("Your role cannot add people to this tenant.");
      else setFailure(e.message);
    } finally {
      setPassword("");
      setBusy(false);
    }
  }

  return (
    <Modal
      open={open}
      onClose={() => {
        if (busy) return;
        reset();
        onClose();
      }}
      labelledBy={titleId}
    >
      <h2 id={titleId} className="modal-title">
        Add a user
      </h2>
      {notSent !== null ? (
        <>
          <div className="modal-body">
            <Alert tone="warning" title={`${notSent} was added, but no invitation email was sent`} focusOnMount>
              <p>This installation has no mail server set up, so the invitation could not be emailed.</p>
              <p>
                To let them sign in, open the actions for {notSent} in the list, choose Reset password…, and give them the temporary
                password it shows. If they already have an AtsaPBX account, they can sign in with it.
              </p>
              <p>Next time, you can enter an initial password instead. A platform administrator can set up mail so invitations are sent.</p>
            </Alert>
          </div>
          <div className="modal-actions">
            <button
              type="button"
              className="button button-primary"
              onClick={() => {
                reset();
                onClose();
              }}
            >
              Done
            </button>
          </div>
        </>
      ) : (
      <form onSubmit={(e) => void onSubmit(e)} noValidate>
        <div className="modal-body">
          {failure ? <Alert tone="danger" title={failure} focusOnMount /> : null}
          <TextField label="Email" type="email" autoComplete="off" value={email} onChange={(e) => setEmail(e.target.value)} error={errors.email} required />
          <TextField label="Name" autoComplete="off" value={name} onChange={(e) => setName(e.target.value)} error={errors.name} required />
          <div className="field">
            <label className="field-label" htmlFor={roleId}>
              Role
            </label>
            <select id={roleId} className="input" value={role} onChange={(e) => setRole(e.target.value)}>
              {grantableRoles.map((r) => (
                <option key={r.role} value={r.role}>
                  {r.label} — {r.description}
                </option>
              ))}
            </select>
          </div>
          <TextField
            label="Initial password (optional)"
            type="password"
            autoComplete="new-password"
            hint="Leave empty to invite a new person by email. Someone who already has an account keeps their own password."
            value={password}
            onChange={(e) => setPassword(e.target.value)}
            error={errors.password}
          />
        </div>
        <div className="modal-actions">
          <button
            type="button"
            className="button"
            disabled={busy}
            onClick={() => {
              reset();
              onClose();
            }}
          >
            Cancel
          </button>
          <button type="submit" className="button button-primary" disabled={busy} aria-busy={busy || undefined}>
            Add user
          </button>
        </div>
      </form>
      )}
    </Modal>
  );
}
