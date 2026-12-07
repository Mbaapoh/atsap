import { describe, expect, it } from "vitest";
import { parseMenu } from "./menu";

// Requirement "Malformed menu entries are refused, never dropped"
// (pbx-core/call-flows, console-review-fixes task 2.1, design decision 3).
// Scenarios: "An unknown extension is named", "A duplicate digit is refused".
//
// The server (api/internal/pbx/domain/ivr.go FlowConfig.Validate) accepts a map
// whose keys are one character 0-9 and whose values are non-zero extension ids.
// The text form is the console's own: comma-separated `digit=extensionNumber`,
// whitespace around parts tolerated, blank text is an empty menu. An empty entry
// (`1=1001,,2=1002` or a trailing comma) is refused, not skipped: the spec says
// nothing typed is dropped silently.

const extensions = [
  { id: "x1", number: "1001" },
  { id: "x2", number: "1002" },
];

describe("parseMenu", () => {
  it.each([
    ["", {}],
    ["   ", {}],
    ["1=1001", { "1": "x1" }],
    ["0=1001, 9=1002", { "0": "x1", "9": "x2" }],
    [" 1 = 1001 ,2=1002 ", { "1": "x1", "2": "x2" }],
    ["1=1001, 2=1001", { "1": "x1", "2": "x1" }],
  ])("accepts the server's shapes: %j", (text, menu) => {
    expect(parseMenu(text, extensions)).toEqual({ menu });
  });

  it.each([
    ["1=1001, 2=9999", '"2=9999"', 'Menu entry "2=9999" names no extension of this tenant.'],
    ["x=1001", '"x=1001"', 'Menu entry "x=1001" must be a digit 0–9, then =, then an extension number.'],
    ["10=1001", '"10=1001"', 'Menu entry "10=1001" must be a digit 0–9, then =, then an extension number.'],
    ["1-1001", '"1-1001"', 'Menu entry "1-1001" must be a digit 0–9, then =, then an extension number.'],
    ["1=", '"1="', 'Menu entry "1=" must be a digit 0–9, then =, then an extension number.'],
    ["=1001", '"=1001"', 'Menu entry "=1001" must be a digit 0–9, then =, then an extension number.'],
    ["1=1001=1002", '"1=1001=1002"', 'Menu entry "1=1001=1002" must be a digit 0–9, then =, then an extension number.'],
    ["1=1001,,2=1002", "an empty entry", "The menu has an empty entry; remove the extra comma."],
    ["1=1001,", "an empty entry", "The menu has an empty entry; remove the extra comma."],
    ["x=1001, 2=9999", 'the first bad entry "x=1001"', 'Menu entry "x=1001" must be a digit 0–9, then =, then an extension number.'],
  ])("refuses %j naming %s", (text, _named, error) => {
    expect(parseMenu(text, extensions)).toEqual({ error });
  });

  it("refuses a repeated digit and names it", () => {
    expect(parseMenu("1=1001, 1=1002", extensions)).toEqual({ error: "Digit 1 is used more than once in the menu." });
  });

  it("names an entry whose extension was deleted since the menu was saved", () => {
    expect(parseMenu("1=1001, 2=x9", extensions, new Set(["x9"]))).toEqual({
      error: 'Menu entry "2=x9" names an extension that no longer exists; choose another.',
    });
  });
});
