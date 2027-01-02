// The Trials screen's words (self-signup-google task 3.5). The server's
// refusal texts are fixed by the 3.0c contract (identity.proto); the
// console recognises them in rawMessage and shows its own copy, never the
// raw message.

import type { TrialRow, TrialStateView } from "./adapter";

export const trialStateLabels: Record<TrialStateView, string> = {
  active: "Active",
  expired: "Ended",
  "purge-due": "Purge due",
  converted: "Converted",
};

// The server's contract texts and what the console says for each.
const refusals: [server: string, console: string][] = [
  ["Extend by 1 to 30 days", "Extend by 1 to 30 days."],
  ["This trial has been converted", "This company is no longer a trial, so it cannot be changed here."],
  ["This trial has already ended", "This trial has already ended."],
  ["Extend this trial before approving outbound calls", "Extend this trial before approving outbound calls: it is due for purge."],
  ["No trial for this tenant", "This trial no longer exists. The list has been reloaded."],
];

export const TRIAL_STALE = "Someone else changed this trial. The list has been reloaded: check it, then try again.";
export const TRIAL_FORBIDDEN = "Only a platform administrator can manage trials.";
export const TRIAL_FAILED = "The trial was not changed. Try again.";

// refusalText is the console's text for a refused trial action.
export function refusalText(raw: string): string | null {
  for (const [server, text] of refusals) if (raw === server) return text;
  return null;
}

const DAY_MS = 86_400_000;

// endText says when the trial ends or ended, in whole days, for the Ends
// column; a converted trial has no end.
export function endText(row: TrialRow, now: Date): string {
  if (row.state === "converted" || !row.endsAt) return "No end";
  const days = Math.ceil((row.endsAt.getTime() - now.getTime()) / DAY_MS);
  if (row.state === "active") {
    if (days <= 0) return "Ends today";
    return days === 1 ? "1 day left" : `${days} days left`;
  }
  const ago = Math.max(0, Math.floor((now.getTime() - (row.expiredAt ?? row.endsAt).getTime()) / DAY_MS));
  if (ago === 0) return "Ended today";
  return ago === 1 ? "Ended 1 day ago" : `Ended ${ago} days ago`;
}

// extensionsText is "used of limit", or the count alone once converted.
export function extensionsText(row: TrialRow): string {
  if (row.maxExtensions > 0) return `${row.extensionsUsed} of ${row.maxExtensions}`;
  return `${row.extensionsUsed}, no trial limit`;
}

export function purgeDueText(count: number): string {
  return count === 1
    ? "1 trial is due for purge. Extend it, convert it, or offboard the company."
    : `${count} trials are due for purge. Extend them, convert them, or offboard the companies.`;
}
