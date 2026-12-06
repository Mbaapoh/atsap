import { useEffect, useRef, useState, type FormEvent } from "react";
import { Alert } from "../../components/Alert";
import { TextField } from "../../components/TextField";
import { useToast } from "../../components/Toast";
import { usePermissions } from "../auth/permissions";
import { useOutboundPolicy, useOutboundPolicyChanges, type OutboundPolicyInput } from "./adapter";
import { formatCost, parseCost } from "./routing";

function clock(minute: number): string {
  return `${String(Math.floor(minute / 60)).padStart(2, "0")}:${String(minute % 60).padStart(2, "0")}`;
}

function field(form: FormData, name: string): string {
  const value = form.get(name);
  return typeof value === "string" ? value : "";
}

function minutes(value: string): number {
  const [h, m] = value.split(":").map(Number);
  return (h || 0) * 60 + (m || 0);
}

// BLOCKED_PREFIX matches the server's ValidateBlockedPrefix: digits with
// an optional leading "+".
const BLOCKED_PREFIX = /^\+?\d{1,32}$/;
const INT32_MAX = 2_147_483_647;

type Field = "daily" | "monthly" | "prefixes" | "threshold" | "window";
type FieldErrors = Partial<Record<Field, string>>;

// count reads a whole number of 0 or more; empty means fallback. The
// wire field is int32, so larger values cannot be sent.
function count(text: string, fallback: number): number | null {
  const t = text.trim();
  if (t === "") return fallback;
  if (!/^\d+$/.test(t)) return null;
  const n = Number(t);
  return n <= INT32_MAX ? n : null;
}

// readPolicy validates the form the way OutboundPolicy.Validate does
// (nothing negative, prefixes are digits with an optional +) plus
// malformed numbers. 0 thresholds, overnight and equal hours are valid.
function readPolicy(form: FormData): { input: OutboundPolicyInput | null; errors: FieldErrors } {
  const errors: FieldErrors = {};
  const capError = "Enter 0 or more, like 5.25 (up to 6 decimals); 0 means unlimited.";
  const daily = parseCost(field(form, "daily"));
  if (daily === null) errors.daily = capError;
  const monthly = parseCost(field(form, "monthly"));
  if (monthly === null) errors.monthly = capError;
  const prefixes = field(form, "prefixes").split(",").map((s) => s.trim()).filter(Boolean);
  const bad = prefixes.filter((x) => !BLOCKED_PREFIX.test(x));
  if (bad.length) errors.prefixes = `Not a prefix: ${bad.join(", ")}. Use digits with an optional leading +, like +1900.`;
  const threshold = count(field(form, "threshold"), 0);
  if (threshold === null) errors.threshold = "Use a whole number, 0 or more; 0 turns anomaly detection off.";
  const window = count(field(form, "window"), 600);
  if (window === null) errors.window = "Use a whole number of seconds, 0 or more.";
  if (daily === null || monthly === null || threshold === null || window === null || bad.length) return { input: null, errors };
  return {
    input: {
      dailySpendCapMicros: daily,
      monthlySpendCapMicros: monthly,
      blockedPrefixes: prefixes,
      anomalyCallThreshold: threshold,
      anomalyWindowSeconds: window,
      businessStartMinute: minutes(field(form, "start") || "08:00"),
      businessEndMinute: minutes(field(form, "end") || "18:00"),
    },
    errors,
  };
}

const CAP_HINT = "Same units as route cost; 0 means unlimited";

// OutboundProtectionSection is the fraud guard (D-85, AC-08.1/08.2):
// spend caps, blocked prefixes, anomaly detection and the suspend/resume
// state. Emergency calls are never blocked by any of it.
export function OutboundProtectionSection() {
  const policy = useOutboundPolicy();
  const { canAdminister } = usePermissions();
  const { save, resume } = useOutboundPolicyChanges();
  const toast = useToast();
  const [busy, setBusy] = useState(false);
  const [failure, setFailure] = useState<string | null>(null);
  const [errors, setErrors] = useState<FieldErrors>({});
  const formRef = useRef<HTMLFormElement>(null);
  const p = policy.data;

  // A refused save moves focus to the first invalid field, so the refusal
  // is announced (CONSOLE-DESIGN "Forms": focus the first invalid field).
  useEffect(() => {
    if (Object.keys(errors).length === 0) return;
    formRef.current?.querySelector<HTMLInputElement>('[aria-invalid="true"]')?.focus();
  }, [errors]);

  async function onSave(ev: FormEvent<HTMLFormElement>) {
    ev.preventDefault();
    if (!p) return;
    const { input, errors: found } = readPolicy(new FormData(ev.currentTarget));
    setErrors(found);
    setFailure(null);
    if (!input) return;
    setBusy(true);
    try {
      await save(input);
      toast.show("Outbound protection saved.");
    } catch (err) {
      setFailure(err instanceof Error ? err.message : "Outbound protection could not be saved.");
    } finally {
      setBusy(false);
    }
  }

  async function onResume() {
    setBusy(true);
    setFailure(null);
    try {
      await resume();
      toast.show("Outbound calling resumed.");
    } catch (err) {
      setFailure(err instanceof Error ? err.message : "Outbound calling could not be resumed.");
    } finally {
      setBusy(false);
    }
  }

  return (
    <section aria-labelledby="outbound-protection-title" className="overview-section">
      <div className="section-header">
        <h2 id="outbound-protection-title">Outbound protection</h2>
        {canAdminister && p?.suspended ? (
          <button type="button" className="button button-primary" onClick={() => void onResume()} disabled={busy}>
            Resume outbound calling
          </button>
        ) : null}
      </div>
      {policy.isPending ? <p role="status">Loading outbound protection…</p> : null}
      {policy.isError ? (
        <Alert tone="danger" title="Outbound protection could not be loaded">
          <p>{policy.error.kind === "forbidden" ? "Your role cannot see this setting." : policy.error.message}</p>
        </Alert>
      ) : null}
      {failure ? <Alert tone="danger" title={failure} focusOnMount /> : null}
      {p?.suspended ? (
        <Alert tone="danger" title="Outbound calling is suspended">
          <p>{p.suspendedReason || "An administrator suspended outbound calling."} Emergency numbers still work; calls in progress are unaffected.</p>
        </Alert>
      ) : null}
      {p ? (
        <form ref={formRef} onSubmit={(e) => void onSave(e)}>
          <p className="field-hint">
            Anomaly detection suspends outbound when this many international calls happen inside the window outside
            business hours; 0 disables it. Times are UTC.
          </p>
          <div className="field-grid">
            <TextField label="Daily spend cap" name="daily" inputMode="decimal" autoComplete="off" hint={CAP_HINT} defaultValue={formatCost(p.dailySpendCapMicros)} error={errors.daily} disabled={!canAdminister} />
            <TextField label="Monthly spend cap" name="monthly" inputMode="decimal" autoComplete="off" hint={CAP_HINT} defaultValue={formatCost(p.monthlySpendCapMicros)} error={errors.monthly} disabled={!canAdminister} />
            <TextField label="Blocked prefixes" name="prefixes" autoComplete="off" spellCheck={false} defaultValue={p.blockedPrefixes.join(", ")} hint="Comma-separated, optional +; e.g. +1900, +239" error={errors.prefixes} disabled={!canAdminister} />
            <TextField label="Fraud calls before suspension" name="threshold" inputMode="numeric" autoComplete="off" defaultValue={String(p.anomalyCallThreshold)} error={errors.threshold} disabled={!canAdminister} />
            <TextField label="Fraud window (seconds)" name="window" inputMode="numeric" autoComplete="off" defaultValue={String(p.anomalyWindowSeconds)} error={errors.window} disabled={!canAdminister} />
            <TextField label="Business hours start (UTC)" name="start" type="time" defaultValue={clock(p.businessStartMinute)} disabled={!canAdminister} />
            <TextField label="Business hours end (UTC)" name="end" type="time" defaultValue={clock(p.businessEndMinute)} disabled={!canAdminister} />
          </div>
          {canAdminister ? (
            <div className="form-actions">
              <button type="submit" className="button button-primary" disabled={busy}>
                Save outbound protection
              </button>
            </div>
          ) : null}
        </form>
      ) : null}
    </section>
  );
}
