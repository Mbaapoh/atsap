import { describe, expect, it } from "vitest";
import { directionWords, reasonWords } from "./copy";

// reporting/call-records: "Call records are shown in plain words".
// The values are exactly what the server writes: directions are the
// telephony domain's strings (api/internal/telephony/domain/types.go),
// and reasons are every string passed to Call.Terminate
// (telephony/application service.go, ivr.go, domain/transitions.go;
// pbx/application placement.go). The wording follows Call history
// (directions from features/calls/copy.ts; reasons are this table's own).

describe("Directions read as words", () => {
  it.each([
    ["INBOUND", "Inbound"],
    ["OUTBOUND", "Outbound"],
    ["INTERNAL", "Internal"],
  ])("reads %s as %s", (value, text) => {
    expect(directionWords(value)).toEqual({ text });
  });
});

describe("End reasons read as words", () => {
  it.each([
    ["normal clearing", "Hung up"],
    ["caller_no_answer", "Caller did not answer"],
    ["api_hangup", "Ended from the console"],
    ["destination unreachable", "Could not be reached"],
    ["call setup did not complete", "Setup did not complete"],
    ["ivr_prompt_failed", "Menu could not play"],
    ["ivr_invalid_input", "Invalid menu choice"],
    ["ivr_no_input", "No menu choice"],
    ["capacity verdict rejected the call", "Refused: no capacity"],
    ["compliance verdict rejected the call", "Refused: compliance"],
    ["capacity and compliance verdicts both rejected the call", "Refused: capacity and compliance"],
    ["inbound call refused: destination not found", "Refused: number not found"],
    ["inbound call refused: no capacity", "Refused: no capacity"],
    ["inbound call refused: compliance rejected the call", "Refused: compliance"],
    ["inbound call refused: destination unreachable", "Refused: could not be reached"],
    ["inbound call refused", "Refused"],
  ])("reads %s as %s", (value, text) => {
    expect(reasonWords(value)).toEqual({ text });
  });
});

describe("An unknown value is still visible", () => {
  it("reads an unknown value as Other", () => {
    expect(reasonWords("carrier_said_no")).toEqual({ text: "Other", title: "carrier_said_no" });
    expect(directionWords("CALL_DIRECTION_OUTBOUND")).toEqual({ text: "Other", title: "CALL_DIRECTION_OUTBOUND" });
  });
});
