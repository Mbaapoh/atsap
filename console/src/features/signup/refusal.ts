import { SignUpRefusalReason, SignUpRefusalSchema } from "../../api/gen/atsapbx/v1/auth_pb";
import { findErrorDetails, toApiError } from "../../api/errors";
import { retryText, signUpRefusalTexts, type RefusalReason } from "./copy";

// SignUpRefusedError is a refused sign-up as the console shows it: the
// fixed text for its reason, never the server's message.
export class SignUpRefusedError extends Error {
  readonly reason: RefusalReason;
  readonly retryAfterSeconds: number;
  readonly operatorContact: string;

  constructor(reason: RefusalReason, retryAfterSeconds = 0, operatorContact = "") {
    super(signUpRefusalTexts[reason]);
    this.name = "SignUpRefusedError";
    this.reason = reason;
    this.retryAfterSeconds = retryAfterSeconds;
    this.operatorContact = operatorContact;
  }

  // text is the whole message to show, with the retry time or contact.
  get text(): string {
    if (this.reason === SignUpRefusalReason.THROTTLED && this.retryAfterSeconds > 0) {
      return `${this.message}. ${retryText(this.retryAfterSeconds)}`;
    }
    if (this.reason === SignUpRefusalReason.TRIAL_ENDED && this.operatorContact) {
      return `${this.message}. Contact ${this.operatorContact}.`;
    }
    return this.message;
  }
}

// asSignUpError turns a failed sign-up call into a SignUpRefusedError
// when the server attached a SignUpRefusal detail, or an ApiError.
export function asSignUpError(err: unknown): Error {
  const [detail] = findErrorDetails(err, SignUpRefusalSchema);
  if (detail && detail.reason !== SignUpRefusalReason.UNSPECIFIED && detail.reason in signUpRefusalTexts) {
    return new SignUpRefusedError(detail.reason, detail.retryAfterSeconds, detail.operatorContact);
  }
  return toApiError(err);
}
