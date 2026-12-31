import { describe, expect, it } from "vitest";
import { mailboxLabel, parseVoicemailRef, voicemailRef } from "../voicemail/adapter";
import { validateGraph, type MenuDraft } from "./graph";

// Requirement "Malformed menu entries are refused, never dropped"
// (pbx-core/call-flows, pbx-ivr-flow-graph task 3.4; replaces menu.test.ts
// "parseMenu"). Scenarios: "A duplicate digit is refused", "An unknown
// extension is named" and "Star and hash are accepted keys".
//
// validateGraph checks the tree editor's menus before anything is sent. A
// menu's options are a list, not a map, so a repeated key is still there
// to be named. Each option has a key, the destination kind picked in its
// "Then" picker, and the value of that kind: the typed extension number,
// the flow id, the E.164 number, or the step id. The first problem is
// returned, naming the menu step and the key, with the field to mark
// (key, then or value) and the option's index; null means nothing is wrong.

const extensions = [
  { id: "x1", number: "1001" },
  { id: "x2", number: "1002" },
];

const menu = (options: MenuDraft["options"], step = "main"): MenuDraft => ({ step, options });

describe("validateGraph", () => {
  it("accepts star and hash keys", () => {
    expect(
      validateGraph(
        [menu([
          { key: "1", kind: "extension", value: "1001" },
          { key: "*", kind: "step", value: "sub" },
          { key: "#", kind: "hangup", value: "" },
        ])],
        extensions,
      ),
    ).toBeNull();
  });

  it("accepts every in-scope destination kind", () => {
    expect(
      validateGraph(
        [menu([
          { key: "0", kind: "extension", value: "1002" },
          { key: "1", kind: "flow", value: "f2" },
          { key: "2", kind: "external", value: "+237699000000" },
          { key: "3", kind: "hangup", value: "" },
          { key: "4", kind: "menu", value: "sub" },
          { key: "5", kind: "play", value: "sorry" },
          { key: "6", kind: "schedule", value: "hours" },
          { key: "7", kind: "voicemail", value: voicemailRef("mb-1") },
          { key: "8", kind: "voicemail_main", value: "" },
        ])],
        extensions,
      ),
    ).toBeNull();
    expect(validateGraph([menu([{ key: "7", kind: "voicemail", value: "not-json" }])], extensions)).toEqual({
      step: "main", option: 0, field: "value", message: "Step main, key 7: choose a mailbox.",
    });
    expect(parseVoicemailRef("{}")).toBe("");
    expect(mailboxLabel({ number: "1001", name: "Ana Ndip" })).toBe("1001 · Ana Ndip");
    expect(mailboxLabel({ number: "1001", name: "" })).toBe("1001");
  });

  it("names the menu and key for a duplicate, an out-of-range key and a missing destination", () => {
    expect(
      validateGraph([menu([
        { key: "1", kind: "extension", value: "1001" },
        { key: "1", kind: "extension", value: "1002" },
      ])], extensions),
    ).toEqual({ step: "main", option: 1, field: "key", message: "Step main: key 1 is used more than once." });

    expect(
      validateGraph([menu([{ key: "A", kind: "hangup", value: "" }])], extensions),
    ).toEqual({ step: "main", option: 0, field: "key", message: 'Step main: key "A" must be 0–9, * or #.' });

    expect(
      validateGraph([menu([{ key: "12", kind: "hangup", value: "" }])], extensions),
    ).toEqual({ step: "main", option: 0, field: "key", message: 'Step main: key "12" must be 0–9, * or #.' });

    expect(
      validateGraph([menu([{ key: "", kind: "hangup", value: "" }])], extensions),
    ).toEqual({ step: "main", option: 0, field: "key", message: "Step main: option 1 needs a key." });

    expect(
      validateGraph([menu([
        { key: "1", kind: "extension", value: "1001" },
        { key: "3", kind: "", value: "" },
      ])], extensions),
    ).toEqual({ step: "main", option: 1, field: "then", message: "Step main, key 3: choose where the call goes." });
  });

  it("names the menu and key of an extension that is not one of the tenant's", () => {
    expect(
      validateGraph([menu([
        { key: "1", kind: "extension", value: "1001" },
        { key: "2", kind: "extension", value: "9999" },
      ])], extensions),
    ).toEqual({ step: "main", option: 1, field: "value", message: "Step main, key 2: 9999 is not an extension of this tenant." });

    expect(
      validateGraph([menu([{ key: "2", kind: "extension", value: "" }])], extensions),
    ).toEqual({ step: "main", option: 0, field: "value", message: "Step main, key 2: choose an extension." });
  });

  it("names an option whose extension has since been deleted", () => {
    expect(
      validateGraph([menu([{ key: "2", kind: "extension", value: "x9" }])], extensions, new Set(["x9"])),
    ).toEqual({ step: "main", option: 0, field: "value", message: "Step main, key 2: that extension no longer exists; choose another." });
  });

  it("checks every menu, second level included, and names the one at fault", () => {
    expect(
      validateGraph(
        [
          menu([{ key: "1", kind: "menu", value: "sub" }], "main"),
          menu([
            { key: "*", kind: "hangup", value: "" },
            { key: "*", kind: "extension", value: "1001" },
          ], "sub"),
        ],
        extensions,
      ),
    ).toEqual({ step: "sub", option: 1, field: "key", message: "Step sub: key * is used more than once." });
  });

  it("allows the same key in two different menus", () => {
    expect(
      validateGraph(
        [
          menu([{ key: "1", kind: "menu", value: "sub" }], "main"),
          menu([{ key: "1", kind: "extension", value: "1002" }], "sub"),
        ],
        extensions,
      ),
    ).toBeNull();
  });
});
