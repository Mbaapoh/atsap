import { describe, expect, it } from "vitest";
import { applyExclusions, assertUnexpired, type A11yExclusion, type A11yViolation } from "./a11y-exclusions";

const entry = (over: Partial<A11yExclusion> = {}): A11yExclusion => ({
  rule: "color-contrast",
  reason: "the token decision is out of scope",
  owner: "design-tokens",
  expires: "2027-01-31",
  ...over,
});

const violation = (id: string, targets: string[]): A11yViolation => ({
  id,
  impact: "serious",
  help: id,
  helpUrl: `https://dequeuniversity.com/rules/axe/4.14/${id}`,
  nodes: targets.map((t) => ({ target: [t] })),
});

describe("the accessibility exclusion list", () => {
  it("an expired entry fails and names its rule, owner and expiry", () => {
    const expired = entry({ rule: "label", owner: "console-a11y-scan 1.3", expires: "2026-12-01" });
    expect(() => assertUnexpired([expired], new Date("2026-12-25T00:00:00Z"))).toThrow(
      /label.*console-a11y-scan 1\.3.*2026-12-01/s,
    );
  });

  it("an entry is valid through its expiry day", () => {
    expect(() => assertUnexpired([entry({ expires: "2026-12-25" })], new Date("2026-12-25T23:00:00Z"))).not.toThrow();
  });

  it("an entry without a valid ISO expiry is rejected", () => {
    expect(() => assertUnexpired([entry({ expires: "soon" })], new Date())).toThrow(/expiry/);
  });

  it("an unexpired entry is applied", () => {
    const remaining = applyExclusions(
      [violation("color-contrast", [".pill"]), violation("label", ["#name"])],
      [entry({ rule: "color-contrast" })],
      "shell.spec.ts",
    );
    expect(remaining.map((v) => v.id)).toEqual(["label"]);
  });

  it("an entry with a selector removes only the matching elements", () => {
    const remaining = applyExclusions(
      [violation("label", ["#name", "#email"])],
      [entry({ rule: "label", selector: "#name" })],
      "users.spec.ts",
    );
    expect(remaining).toHaveLength(1);
    expect(remaining[0]!.nodes.map((n) => n.target)).toEqual([["#email"]]);
  });

  it("an entry scoped to a spec applies only in that spec", () => {
    const v = [violation("label", ["#name"])];
    const scoped = [entry({ rule: "label", spec: "users.spec.ts" })];
    expect(applyExclusions(v, scoped, "users.spec.ts")).toEqual([]);
    expect(applyExclusions(v, scoped, "trunks.spec.ts")).toHaveLength(1);
  });
});
