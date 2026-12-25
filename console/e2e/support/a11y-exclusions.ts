// The one accessibility exclusion list (console-a11y-scan, design §4).
//
// An entry is rare: it is allowed only when the fix needs a change outside
// the work at hand, and the commit that adds it says why. Each entry names
// the axe rule, optionally narrows it to one element (`selector`, the
// target axe reports) and/or one spec file (`spec`, its base name), and
// carries a reason, an owner and an ISO expiry date. An entry past its
// expiry fails every browser test until it is fixed or renewed.
export interface A11yExclusion {
  rule: string;
  selector?: string;
  spec?: string;
  reason: string;
  owner: string;
  expires: string;
}

export const A11Y_EXCLUSIONS: A11yExclusion[] = [];

// The slice of an axe result the scan reports on.
export interface A11yViolation {
  id: string;
  impact?: string | null;
  help: string;
  helpUrl: string;
  nodes: { target: unknown[] }[];
}

const ISO_DATE = /^\d{4}-\d{2}-\d{2}$/;

// assertUnexpired throws when an entry's expiry is past (the entry is
// valid through its expiry day, UTC) or is not an ISO date.
export function assertUnexpired(entries: A11yExclusion[], now: Date = new Date()): void {
  const today = now.toISOString().slice(0, 10);
  const bad = entries.filter((e) => !ISO_DATE.test(e.expires) || e.expires < today);
  if (bad.length === 0) return;
  const lines = bad.map(
    (e) =>
      `  - rule "${e.rule}"${e.selector ? ` on ${e.selector}` : ""}${e.spec ? ` in ${e.spec}` : ""}, owner ${e.owner}, expiry ${e.expires}` +
      (ISO_DATE.test(e.expires) ? " (expired)" : " (not an ISO date)"),
  );
  throw new Error(`Accessibility exclusions past their expiry (e2e/support/a11y-exclusions.ts):\n${lines.join("\n")}\nFix the finding or renew the entry with its owner.`);
}

const targetText = (target: unknown[]): string => target.flat(3).map(String).join(" ");

// applyExclusions removes the excluded findings: a whole rule when the
// entry has no selector, or only the elements whose target is the selector.
export function applyExclusions<V extends A11yViolation>(violations: V[], entries: A11yExclusion[], spec: string): V[] {
  const live = entries.filter((e) => !e.spec || e.spec === spec);
  const out: V[] = [];
  for (const v of violations) {
    const rules = live.filter((e) => e.rule === v.id);
    if (rules.some((e) => !e.selector)) continue;
    const selectors = new Set(rules.map((e) => e.selector));
    const nodes = v.nodes.filter((n) => !selectors.has(targetText(n.target)));
    if (nodes.length > 0) out.push({ ...v, nodes });
  }
  return out;
}
