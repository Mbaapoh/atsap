import { errorDetail, findErrorDetails } from "./errors";
import { NumberTakenSchema } from "./gen/atsapbx/v1/pbx_pb";

// NumberTaken is a create refused because the number is already used in
// the caller's own tenant (flow-number-refusal design D3). usedBy is what
// holds it. The server's message is never shown; the wording is ours.
export class NumberTaken extends Error {
  readonly number: string;
  readonly usedBy: "flow" | "inbound_number" | "other";

  constructor(number: string, usedBy: NumberTaken["usedBy"]) {
    super("the number is already used");
    this.name = "NumberTaken";
    this.number = number;
    this.usedBy = usedBy;
  }

  // fieldText is the console copy shown on the Number field.
  get fieldText(): string {
    if (this.usedBy === "flow") return "That number is already used by a call flow.";
    if (this.usedBy === "inbound_number") return "That number is already used by an inbound number.";
    return "That number is already in use.";
  }
}

// numberTaken reads the NumberTaken detail of an ALREADY_EXISTS failure;
// null when the server sent none (an older server), so the caller keeps
// its generic text.
export function numberTaken(err: unknown): NumberTaken | null {
  if (errorDetail(err).kind !== "exists") return null;
  const [detail] = findErrorDetails(err, NumberTakenSchema);
  if (!detail) return null;
  const kind = detail.usedByKind;
  return new NumberTaken(detail.number, kind === "flow" || kind === "inbound_number" ? kind : "other");
}
