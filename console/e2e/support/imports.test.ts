import { readdirSync, readFileSync } from "node:fs";
import { join } from "node:path";
import { describe, expect, it } from "vitest";
import { specsBypassingFixture } from "./imports";

const e2eDir = join(import.meta.dirname, "..");

describe("the browser specs' shared accessibility fixture", () => {
  it("every browser spec imports test from support/test", () => {
    const specs = readdirSync(e2eDir)
      .filter((f) => f.endsWith(".spec.ts"))
      .map((name) => ({ name, source: readFileSync(join(e2eDir, name), "utf8") }));
    expect(specs.length).toBeGreaterThan(0);
    expect(specsBypassingFixture(specs)).toEqual([]);
  });

  it("a spec importing test from @playwright/test is named", () => {
    const specs = [
      { name: "good.spec.ts", source: `import { expect, test } from "./support/test";\nimport type { Page } from "@playwright/test";\n` },
      { name: "bad.spec.ts", source: `import { expect, test, type Page } from "@playwright/test";\n` },
      { name: "aliased.rig.spec.ts", source: `import {\n  test as base,\n} from '@playwright/test';\n` },
      { name: "none.spec.ts", source: `import { mockSession } from "./support/session";\n` },
    ];
    expect(specsBypassingFixture(specs)).toEqual(["bad.spec.ts", "aliased.rig.spec.ts", "none.spec.ts"]);
  });

  it("a namespace import of @playwright/test used for test is named", () => {
    const specs = [
      { name: "ns.spec.ts", source: `import { expect, test } from "./support/test";\nimport * as pw from "@playwright/test";\npw.test("x", async () => {});\n` },
      { name: "ns-destructured.spec.ts", source: `import { test as t } from "./support/test";\nimport * as pw from "@playwright/test";\nconst { test } = pw;\n` },
      {
        name: "ns-expect.spec.ts",
        source: `import { test } from "./support/test";\nimport * as pw from "@playwright/test";\ntest("x", async () => { pw.expect(1).toBe(1); });\n`,
      },
      { name: "ns-type.spec.ts", source: `import { test } from "./support/test";\nimport type * as pw from "@playwright/test";\n` },
    ];
    expect(specsBypassingFixture(specs)).toEqual(["ns.spec.ts", "ns-destructured.spec.ts"]);
  });

  it("an aliased or default import of test from @playwright/test is named", () => {
    const specs = [
      { name: "alias.spec.ts", source: `import { test } from "./support/test";\nimport { test as base } from "@playwright/test";\n` },
      { name: "default.spec.ts", source: `import { test } from "./support/test";\nimport base from "@playwright/test";\n` },
      { name: "default-named.spec.ts", source: `import { test } from "./support/test";\nimport { default as base } from "@playwright/test";\n` },
    ];
    expect(specsBypassingFixture(specs)).toEqual(["alias.spec.ts", "default.spec.ts", "default-named.spec.ts"]);
  });

  it("a spec importing test from any module other than support/test is named", () => {
    const specs = [
      { name: "helper.spec.ts", source: `import { expect } from "./support/test";\nimport { test } from "./support/helpers";\n` },
      { name: "both.spec.ts", source: `import { expect, test as fixtureTest } from "./support/test";\nimport { test } from "./support/helpers";\n` },
      { name: "pkg.spec.ts", source: `import { test } from "@some/pkg";\n` },
    ];
    expect(specsBypassingFixture(specs)).toEqual(["helper.spec.ts", "both.spec.ts", "pkg.spec.ts"]);
  });

  it("types, expect and devices from @playwright/test are allowed when test comes from support/test", () => {
    const specs = [
      {
        name: "ok.spec.ts",
        source: `import { expect, test } from "../support/test";\nimport { devices, expect as pwExpect, type Page } from "@playwright/test";\nimport type { APIRequestContext } from "@playwright/test";\n`,
      },
      { name: "ok-alias.spec.ts", source: `import { test as it } from "./support/test";\nimport { expect } from "@playwright/test";\n` },
    ];
    expect(specsBypassingFixture(specs)).toEqual([]);
  });
});
