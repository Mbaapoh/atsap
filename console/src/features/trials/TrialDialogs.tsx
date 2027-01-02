import { useState } from "react";
import { Alert } from "../../components/Alert";
import { ConfirmDialog } from "../../components/ConfirmDialog";
import { TextField } from "../../components/TextField";
import { useToast } from "../../components/Toast";
import { useTrialAction, type TrialAction, type TrialRow } from "./adapter";

// The Trials row actions' confirmations (CONSOLE-DESIGN: every change
// that affects a company names it and says what happens). Each dialog
// keeps the server's refusal inside it, so the administrator reads why
// and can cancel.

export type PendingAction = { row: TrialRow; kind: TrialAction["kind"] };

const dateFormat = new Intl.DateTimeFormat(undefined, { dateStyle: "medium" });

interface DialogCopy {
  title: string;
  body: string;
  confirm: string;
  destructive?: boolean;
  done: (row: TrialRow) => string;
}

const copies: Record<TrialAction["kind"], (company: string, row: TrialRow) => DialogCopy> = {
  approve: (company) => ({
        title: `Approve outbound calls for ${company}?`,
        body: "Its extensions can then call national and international numbers, within their outbound class and the company's outbound protection. Emergency numbers always work.",
        confirm: "Approve outbound calls",
        done: () => `Outbound calls approved for ${company}.`,
  }),
  extend: (company, row) => ({
        title: `Extend the trial of ${company}?`,
        body:
          row.state === "active"
            ? "The days are added to the trial's current end."
            : "The trial becomes active again, and its people can sign in and make calls. The days count from today.",
        confirm: "Extend trial",
        done: (next) => (next.endsAt ? `Trial of ${company} now ends ${dateFormat.format(next.endsAt)}.` : `Trial of ${company} extended.`),
  }),
  end: (company) => ({
        title: `End the trial of ${company} now?`,
        body: "The company is suspended: its people cannot sign in and no new calls start. Calls in progress continue, and all its data is kept. You can extend the trial later.",
        confirm: "End trial",
        destructive: true,
        done: () => `Trial of ${company} ended.`,
  }),
  convert: (company) => ({
        title: `Convert ${company} to a full account?`,
        body: "The trial's end and limits are removed and outbound calls are approved. Its people, extensions and data stay as they are. This cannot be undone here.",
        confirm: "Convert to full account",
        done: () => `${company} is now a full account.`,
  }),
};

const EXTEND_DEFAULT = "7";

// TrialActionDialog confirms one row action; Extend also asks how many
// days (1 to 30, the server's bound).
export function TrialActionDialog({ pending, onClose }: { pending: PendingAction | null; onClose: () => void }) {
  const action = useTrialAction();
  const toast = useToast();
  const [days, setDays] = useState(EXTEND_DEFAULT);
  const [daysError, setDaysError] = useState<string | null>(null);
  const [failure, setFailure] = useState<string | null>(null);
  const copy = pending ? copies[pending.kind](pending.row.company || pending.row.adminEmail, pending.row) : null;

  function close() {
    setDays(EXTEND_DEFAULT);
    setDaysError(null);
    setFailure(null);
    onClose();
  }

  async function onConfirm() {
    if (!pending || !copy) return;
    setFailure(null);
    let request: TrialAction;
    if (pending.kind === "extend") {
      const n = Number(days);
      if (!/^\d+$/.test(days.trim()) || n < 1 || n > 30) {
        setDaysError("Enter a whole number of days from 1 to 30.");
        return;
      }
      setDaysError(null);
      request = { kind: "extend", days: n };
    } else {
      request = { kind: pending.kind };
    }
    const out = await action.mutateAsync({ row: pending.row, action: request });
    if (out.ok) {
      toast.show(copy.done(out.row));
      close();
      return;
    }
    setFailure(out.message);
  }

  return (
    <ConfirmDialog
      open={pending !== null}
      title={copy?.title ?? ""}
      confirmLabel={copy?.confirm ?? ""}
      destructive={copy?.destructive}
      busy={action.isPending}
      onConfirm={() => void onConfirm()}
      onCancel={close}
    >
      {failure ? <Alert tone="danger" title={failure} focusOnMount /> : null}
      <p>{copy?.body}</p>
      {pending?.kind === "extend" ? (
        <TextField
          label="Days to add"
          hint="1 to 30 days."
          inputMode="numeric"
          value={days}
          error={daysError}
          onChange={(e) => setDays(e.target.value)}
        />
      ) : null}
    </ConfirmDialog>
  );
}
