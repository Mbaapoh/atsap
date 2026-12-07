## Context

All fixes are console-only. The server already returns everything the
console needs:
- `ListFlows` carries the full `FlowConfig`, menu included. Only the
  console's `useFlows` mapping drops `menu`, `menuTimeoutSeconds`,
  `noInputExtensionId` and `invalidExtensionId`. `useFlowVersions` already
  maps them.
- `FlowsPage` keeps one page-level `failure` and renders it above the
  table, under the modal's backdrop.
- `SoftphoneProvider` sits inside the signed-in routes but never reads the
  session, so a tenant switch keeps the old registration. A sign-out only
  unmounts it if the route tree changes.
- `OutboundProtectionSection` sends `Number(field)` for every field, so
  `abc` becomes `NaN`, which is sent as 0 (unlimited).
- Routes already parse cost in units with up to six decimals
  (`parseCost`/`formatCost` in `features/telephony`).
- Playwright has three projects: `e2e` (mocked transport), `integration`
  (`*.rig.spec.ts`, the real API on the rig) and `uat`. `e2e/support/rig.ts`
  seeds users and calls.

## Goals / Non-Goals

**Goals:**
- Stop the data loss.
- Make every refusal visible where the person is looking.
- Pay the browser and rig proof debt for the six screens.

**Non-Goals:**
- Redesigning the Call flows editor. `pbx-ivr-flow-graph` replaces it
  with a tree editor; this change only makes the current one safe.
- Any server, proto or migration change.
- The DTMF keypad and the ringtone.

## Decisions

1. **One mapper for flow configs.** Both `useFlows` and `useFlowVersions`
   map the wire `FlowConfig` through a single `configFromWire` function.
   That way a field added to one read is not silently missing from the
   other, which is the root cause of R5. A component test asserts that a
   wire config with every field set round-trips unchanged through read
   and then `configWire`.
   *Alternative:* fix only the missing fields. Rejected, because it
   leaves two mappers that can drift again.

2. **Errors live with the dialog that caused them.** `FlowDialog` gets an
   `error` prop and renders an `Alert` inside `modal-body`, with
   `focusOnMount`. The page-level alert stays for actions that run with
   no dialog open (delete, holidays). Rollback runs inside the Versions
   dialog, which makes the page inert, so its refusal is shown inside that
   dialog too (task 2.2). The same pattern is used elsewhere in the
   console (`AddExtensionDialog`). Only the latest failure shows.

3. **Menu parsing is a pure function** `parseMenu(text, extensions)`. It
   returns either `{menu}` or `{error}`, naming the first bad entry. Its
   rules are digit 0–9, no repeated digit, and an extension that exists.
   This mirrors the server's validation (D-90), so the console refuses
   early and the server stays authoritative. It is unit-tested without
   rendering.

4. **Confirmations use the existing pattern.** Rollback uses
   `window.confirm`, as flow delete already does. A styled confirm dialog
   is the console's own backlog item, not this change's.

5. **Caps reuse `parseCost`/`formatCost`.** Labels lose "(micros)" and
   read "Daily spend cap", with the hint "Same units as route cost; 0
   means unlimited". There is no billing currency (D-85), so the hint
   names none. Validation runs before `save`, refuses only what
   `OutboundPolicy.Validate` refuses (negative values) plus malformed
   numbers and prefixes, and keeps 0 thresholds, overnight windows and
   equal start/end (business all day). Each field shows its own error,
   following the `RouteDialogs` pattern.

6. **Call flows is an administrator screen.** `ListFlows`,
   `ListHolidays`, `AddHoliday` and `DeleteHoliday` all require
   `flow.manage`, which only the administrator roles hold. The nav entry
   carries `adminOnly` and `NavLinks` filters on `canAdminister`. The page
   renders a "needs administrator rights" state, and does not call the
   query hooks, when `canAdminister` is false. The other nav entries are
   unchanged; filtering them is not this change's job.

7. **The softphone follows the session.** *(Amended 2026-12-07 after
   the 4.1 tests: the provider sat inside the signed-in routes, so
   `RequireSession`'s redirect and the `/select-tenant` route unmounted
   it before any effect could see the change. It now sits above the
   route tree, under the session provider, so it outlives navigation.
   `AccountPage` and the tenant switch reach it through an optional hook,
   which returns nothing outside a provider, so the auth screens still
   render alone in tests.)* `SoftphoneProvider` reads
   `useSession()` and calls `disconnect()`, which hangs up, unregisters
   and clears the stored number and password, when `status` leaves
   `signed-in` or `access.tenantId` changes. The sign-out path also
   awaits `disconnect()` before the server sign-out, so the SIP
   unregister leaves while the WebSocket is still allowed.
   *Alternative:* key the provider on the tenant id so that React
   remounts it. Rejected, because an unmount cannot await the unregister,
   and a remount would leave the old registration alive on the server
   until it expired.
   Sign out (Account) and Switch tenant check `useSoftphone().call`. When
   a call is in progress they ask with `window.confirm` (design 4), and
   declining does nothing. An expiry or withdrawal ends the call without
   asking, because nobody can be asked.

8. **Plain words come from a table.** A `features/reports/copy.ts` table
   maps directions and termination reasons to words. Anything else
   becomes "Other", with the raw value as the cell's `title`, so it is
   never hidden. Directions share Call history's wording table
   (`features/calls/copy.ts`). Call history's end reasons are out of
   scope: its list shows the server's reason and the live call bar has
   its own few phrases. Moving both onto `reasonWords` is recorded as a
   follow-up gap at archive, not done here.

9. **`returnTo` survives the redirect in `sessionStorage`.** The server
   keeps `return_to` but does not return it from `CompleteGoogleSignIn`.
   Changing that would change the API. The console stores the local path
   (it must start with `/` and not `//`) under one key before it
   redirects, then reads and deletes it on the callback. It falls back to
   `/`, and every read is wrapped in try/catch. The callback's error text
   reuses `features/auth/copy.ts`.

10. **Proof for Google stops at mocked transport.** The rig has no stub
   OIDC issuer, and adding one (a container or a fake IdP service) would
   be a new dependency, which needs the owner's approval. Google gets an
   `e2e` browser spec over mocked `Begin`/`Complete` responses: the
   redirect, the callback, the error, `returnTo`. The server half is
   already proven by the Go integration tests against a local issuer.
   Live Google remains `docs/uat/google-sign-in.md`. If the owner wants a
   rig spec, that is a follow-up change.

11. **Rig specs seed through the API.** The rig specs for Reports, Call
    flows, Outbound protection and ownership create their data through
    the public API with the seeded administrator. Reports uses the
    existing `seedCalls`. Each spec cleans up after itself and uses its
    own throwaway tenant, as the existing rig specs do.

## Risks / Trade-offs

- [The softphone disconnect races the sign-out request] → Await the
  disconnect with a short timeout (2 s), then sign out anyway. A
  registration that is left over expires on its own.
- [A console menu check that is stricter than the server could block a
  valid menu] → The rules are copied from the server validation, and a
  unit test lists the server's accepted shapes.
- [The cap units are a visible change for anyone used to micros] → The
  stored values are unchanged. Only the display divides by 1,000,000, and
  the hint states the currency.
- [Rig specs depend on a healthy rig] → They skip with `rigAvailable()`,
  as the existing rig specs do. The task's gate still requires them to
  run green on the rig.

## Migration Plan

Console only, with no data migration. Rolling back means reverting the
commits.
