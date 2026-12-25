// specsBypassingFixture names the browser specs that do not take `test`
// from the shared fixture (./support/test), so they would skip the axe
// scan (console-a11y-scan, design §3). A spec must import `test` from
// support/test and from nowhere else: not from @playwright/test (named,
// aliased, default or through a namespace import), nor from a helper that
// re-exports it. Types, `expect` and `devices` may still come from
// @playwright/test.
export interface SpecSource {
  name: string;
  source: string;
}

const PLAYWRIGHT = "@playwright/test";
const FIXTURE = /(^|\/)support\/test$/;

// One import declaration: an optional `type`, an optional default binding,
// then either `{ named }` or `* as ns`, then the module.
const IMPORT =
  /import\s+(type\s+)?(?:([A-Za-z_$][\w$]*)\s*,?\s*)?(?:\{([^}]*)\}|\*\s+as\s+([A-Za-z_$][\w$]*))?\s*from\s*["']([^"']+)["']/g;

interface Import {
  typeOnly: boolean;
  defaultName?: string;
  named: string[]; // imported (not local) names of value bindings
  namespace?: string;
  from: string;
}

function parseImports(source: string): Import[] {
  return [...source.matchAll(IMPORT)].map((m) => ({
    typeOnly: Boolean(m[1]),
    defaultName: m[2],
    named: (m[3] ?? "")
      .split(",")
      .map((n) => n.trim())
      .filter((n) => n !== "" && !n.startsWith("type "))
      .map((n) => n.split(/\s+as\s+/)[0] ?? n),
    namespace: m[4],
    from: m[5] ?? "",
  }));
}

// usesNamespaceForTest reports a namespace binding used for anything but a
// member other than `test` (pw.expect is fine; pw.test, pw["test"] and
// `const { test } = pw` are not).
function usesNamespaceForTest(source: string, ns: string): boolean {
  const esc = ns.replace(/\$/g, "\\$");
  const uses = new RegExp(`(?<![\\w$.])${esc}(?![\\w$])(\\s*\\.\\s*([\\w$]+))?`, "g");
  for (const m of source.matchAll(uses)) {
    const before = source.slice(Math.max(0, (m.index ?? 0) - 4), m.index);
    if (/as\s+$/.test(before)) continue; // the import itself
    if (m[2] === undefined || m[2] === "test") return true;
  }
  return false;
}

function bypasses(source: string): boolean {
  let fromFixture = false;
  for (const imp of parseImports(source)) {
    if (imp.typeOnly) continue;
    const isPlaywright = imp.from === PLAYWRIGHT;
    const isFixture = FIXTURE.test(imp.from);
    if (isPlaywright && (imp.defaultName || imp.named.includes("default"))) return true;
    if (isPlaywright && imp.namespace && usesNamespaceForTest(source, imp.namespace)) return true;
    if (imp.named.includes("test")) {
      if (!isFixture) return true;
      fromFixture = true;
    }
  }
  return !fromFixture;
}

export function specsBypassingFixture(specs: SpecSource[]): string[] {
  return specs.filter((s) => bypasses(s.source)).map((s) => s.name);
}
