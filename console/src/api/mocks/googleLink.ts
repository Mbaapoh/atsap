// Test-only MSW handlers for the Google link state and unlink contract
// (fix/account-google-link), typed by the generated AuthService
// descriptors like the sign-up and trial mocks, so a contract change
// breaks them at compile time. Each handler set keeps its own link and
// applies the contract's refusals in the server's order: no password
// first, then a wrong password, then nothing to unlink.
import { timestampFromDate } from "@bufbuild/protobuf/wkt";
import { AuthService } from "../gen/atsapbx/v1/auth_pb";
import { ConnectRefusal } from "./agent";
import { handler } from "./signup";

// The refusal texts of the contract (auth.proto comments).
export const googleLinkRefusalTexts = {
  noPassword: "set a password before unlinking Google: it is your only way to sign in",
  wrongPassword: "current password is not correct",
  notLinked: "not found",
} as const;

// The password the mocks accept as the caller's current one.
export const mockCurrentPassword = "correct horse battery";

export const mockLinkedAt = new Date("2027-01-02T09:30:00Z");

// googleLinkHandlersAs answers GetGoogleLink and UnlinkGoogle for one
// signed-in person, linked or not, with or without a password.
export function googleLinkHandlersAs(opts: { linked: boolean; email?: string; passwordSet?: boolean }) {
  let linked = opts.linked;
  const email = opts.email ?? "ana@gmail.com";
  const passwordSet = opts.passwordSet ?? true;
  return [
    handler(AuthService, AuthService.method.getGoogleLink, () =>
      linked ? { linked, email, linkedAt: timestampFromDate(mockLinkedAt), passwordSet } : { linked, passwordSet },
    ),
    handler(AuthService, AuthService.method.unlinkGoogle, (req) => {
      if (!passwordSet) return new ConnectRefusal("failed_precondition", googleLinkRefusalTexts.noPassword);
      if (req.currentPassword !== mockCurrentPassword) return new ConnectRefusal("invalid_argument", googleLinkRefusalTexts.wrongPassword);
      if (!linked) return new ConnectRefusal("not_found", googleLinkRefusalTexts.notLinked);
      linked = false;
      return {};
    }),
  ];
}

// The default: no Google account linked, and a password set.
export const googleLinkHandlers = googleLinkHandlersAs({ linked: false });
