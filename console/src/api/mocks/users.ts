// Test-only MSW handler for ProvisionPrincipal (fix/identity-mail-secret-gaps),
// typed by the generated IdentityService descriptor like the other mocks,
// so a contract change breaks it at compile time. The response carries the
// invitation outcome the server reports: it follows the request and the
// installation's mail settings only, never whether the person already had
// an account (D-61).
import { InvitationDelivery, IdentityService } from "../gen/atsapbx/v1/identity_pb";
import { handler } from "./signup";

// provisionPrincipalHandler answers Add user as a server whose mail is
// configured (mail: true) or not.
export function provisionPrincipalHandler(opts: { mail: boolean } = { mail: true }) {
  return handler(IdentityService, IdentityService.method.provisionPrincipal, (req) => ({
    principal: { principalId: "p-new", tenantId: req.tenantId, email: req.email, displayName: req.displayName, role: req.role },
    invitation: req.password
      ? InvitationDelivery.NOT_NEEDED
      : opts.mail
        ? InvitationDelivery.EMAILED
        : InvitationDelivery.MAIL_NOT_CONFIGURED,
  }));
}

export const userHandlers = [provisionPrincipalHandler()];
