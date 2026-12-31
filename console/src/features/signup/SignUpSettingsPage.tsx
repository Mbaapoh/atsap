import { useState, type FormEvent } from "react";
import { Alert } from "../../components/Alert";
import { PageHeader } from "../../components/PageHeader";
import { TextAreaField } from "../../components/TextAreaField";
import { TextField } from "../../components/TextField";
import { usePermissions } from "../auth/permissions";
import { formProblem, useSaveSignUpSettings, useSignUpSettings, type LoadedSettings, type SignUpSettingsForm } from "./adapter";

// SignUpSettingsPage is Settings → Sign-up (D-111): platform
// administrators only. Everyone else is told the page is not theirs and
// the settings are never requested.
export function SignUpSettingsPage() {
  const { isPlatformAdmin } = usePermissions();
  if (!isPlatformAdmin) {
    return (
      <>
        <PageHeader title="Sign-up settings" />
        <Alert tone="warning" title="Only a platform administrator can manage sign-up." />
      </>
    );
  }
  return <SettingsForm />;
}

type NumberKey = {
  [K in keyof SignUpSettingsForm]: SignUpSettingsForm[K] extends number ? K : never;
}[keyof SignUpSettingsForm];

const numbers: [NumberKey, string, string][] = [
  ["trialDays", "Trial length (days)", "1 to 90"],
  ["trialMaxExtensions", "Extensions per trial", "1 to 50"],
  ["trialMaxConcurrentCalls", "Concurrent calls per trial", "1 to 20"],
  ["perAddressBeginsPerHour", "Sign-up starts per address per hour", "At least 1"],
  ["perAddressTrialsPerDay", "New trials per address per day", "At least 1"],
  ["globalTrialsPerHour", "New trials per hour, whole installation", "At least 1"],
  ["globalTrialsPerDay", "New trials per day, whole installation", "At least 1"],
];

function SettingsForm() {
  const query = useSignUpSettings();
  const save = useSaveSignUpSettings();
  // edited is the administrator's unsaved version; until they change
  // something the form shows what the server sent.
  const [edited, setDraft] = useState<LoadedSettings | null>(null);
  const [problem, setProblem] = useState<string | null>(null);
  const [saved, setSaved] = useState(false);
  const draft = edited ?? query.data ?? null;

  if (query.isError) return <Alert tone="danger" title={query.error.message} />;
  if (!draft) return <p role="status">Loading sign-up settings…</p>;
  const f = draft.form;
  const set = <K extends keyof SignUpSettingsForm>(k: K, v: SignUpSettingsForm[K]) => {
    setSaved(false);
    setDraft({ ...draft, form: { ...f, [k]: v } });
  };
  const current = draft;

  async function onSubmit(e: FormEvent) {
    e.preventDefault();
    const p = formProblem(current.form);
    setProblem(p);
    if (p) return;
    const out = await save.mutateAsync(current);
    if (out.ok) {
      setDraft(out.loaded);
      setSaved(true);
      return;
    }
    setProblem(out.message);
    if (out.stale) {
      setDraft(null);
      await query.refetch();
    }
  }

  return (
    <>
      <PageHeader title="Sign-up settings" description="Let visitors create a trial company with their Google account." />
      {problem ? <Alert tone="danger" title={problem} focusOnMount /> : null}
      {saved ? <Alert tone="success" title="Sign-up settings saved." /> : null}
      <form onSubmit={(e) => void onSubmit(e)} noValidate className="settings-form">
        <div className="field">
          <label>
            <input type="checkbox" checked={f.enabled} onChange={(e) => set("enabled", e.target.checked)} /> Offer "Sign up with
            Google" on the sign-in page
          </label>
        </div>
        <TextField label="Terms of service URL" type="url" value={f.termsUrl} onChange={(e) => set("termsUrl", e.target.value)} />
        <TextField
          label="Terms version"
          hint="Change it when the terms change: visitors must accept the current version."
          value={f.termsVersion}
          onChange={(e) => set("termsVersion", e.target.value)}
        />
        <TextField
          label="Contact for ended trials"
          value={f.operatorContact}
          onChange={(e) => set("operatorContact", e.target.value)}
        />
        <TextField label="Residency zone" value={f.residencyZone} onChange={(e) => set("residencyZone", e.target.value)} />
        {numbers.map(([key, label, hint]) => (
          <TextField
            key={key}
            label={label}
            hint={hint}
            type="number"
            inputMode="numeric"
            value={String(f[key])}
            onChange={(e) => set(key, Number.parseInt(e.target.value, 10))}
          />
        ))}
        <TextAreaField
          label="Allowed email domains"
          hint="One per line. When any are listed, only these domains may sign up."
          value={f.allowedDomains}
          onChange={(e) => set("allowedDomains", e.target.value)}
        />
        <TextAreaField
          label="Blocked email domains"
          hint="One per line, added to the built-in list of temporary-email services."
          value={f.blockedDomains}
          onChange={(e) => set("blockedDomains", e.target.value)}
        />
        <TextAreaField
          label="Unblocked email domains"
          hint="One per line, removed from the built-in list."
          value={f.unblockedDomains}
          onChange={(e) => set("unblockedDomains", e.target.value)}
        />
        <div className="form-actions">
          <button type="submit" className="button button-primary" disabled={save.isPending}>
            Save
          </button>
        </div>
      </form>
    </>
  );
}
