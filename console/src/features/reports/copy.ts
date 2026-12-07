import { directions } from "../calls/copy";

// Words for a call record's direction and end reason
// (reporting/call-records: "Call records are shown in plain words").
// A known value reads as words; an unknown one reads as "Other" with the
// raw value kept as the cell's title, so it is still visible on hover.

export interface CellWords {
  text: string;
  title?: string;
}

function other(value: string): CellWords {
  return { text: "Other", title: value };
}

// directionWords reuses Call history's wording table.
export function directionWords(value: string): CellWords {
  const text = Object.hasOwn(directions, value) ? directions[value] : undefined;
  return text === undefined ? other(value) : { text };
}

// reasons are the strings the server passes to Call.Terminate
// (telephony/application service.go, ivr.go, domain/transitions.go;
// pbx/application placement.go).
const reasons: Record<string, string> = {
  "normal clearing": "Hung up",
  caller_no_answer: "Caller did not answer",
  api_hangup: "Ended from the console",
  "destination unreachable": "Could not be reached",
  "call setup did not complete": "Setup did not complete",
  ivr_prompt_failed: "Menu could not play",
  ivr_invalid_input: "Invalid menu choice",
  ivr_no_input: "No menu choice",
  "capacity verdict rejected the call": "Refused: no capacity",
  "compliance verdict rejected the call": "Refused: compliance",
  "capacity and compliance verdicts both rejected the call": "Refused: capacity and compliance",
  "inbound call refused: destination not found": "Refused: number not found",
  "inbound call refused: no capacity": "Refused: no capacity",
  "inbound call refused: compliance rejected the call": "Refused: compliance",
  "inbound call refused: destination unreachable": "Refused: could not be reached",
  "inbound call refused": "Refused",
};

export function reasonWords(value: string): CellWords {
  const text = Object.hasOwn(reasons, value) ? reasons[value] : undefined;
  return text === undefined ? other(value) : { text };
}
