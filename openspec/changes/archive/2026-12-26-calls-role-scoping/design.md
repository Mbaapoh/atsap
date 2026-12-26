# Design — calls-role-scoping

D-88 (role rule for call reads), D-92 (rule kept), D-20/D-31 (contexts,
scaled-down DDD) and identity/access-control ("indistinguishable from
absent") stand. Nothing here re-opens them.

## Facts found

- `reporting/application.scopeFilter` is the D-88 rule as built: a
  `TenantContext` whose `Roles` include `TENANT_ADMIN`, `PLATFORM_ADMIN`
  or `SUPERVISOR` keeps the tenant; otherwise `filter.PrincipalID` is
  forced to the caller's `PrincipalID`, overriding any requested value.
  The store turns it into `EXISTS (call_participants cp WHERE
  cp.call_id = calls.id AND cp.principal_id = $n)`.
- `call_participants.principal_id` is filled at call creation from the
  extension owner (D-88). A carrier caller and an external destination
  have none.
- `telephony/rpc.TelephonyHandler` reads `CallStore.GetCall` and
  `CallLister.ListCalls` directly; there is no telephony query service.
  `GetCall` maps every store error to `NotFound` and wraps the store's
  error text into the message (`call not found: query call: no rows…`).
- telephony may depend on identity's tenant context (HLD 04 §10.1 table:
  "`identity` (tenant context, passive)"); pbx already reads
  `identityapp.TenantContextFrom`. No lint or archtest rule forbids it.
- Console readers: `features/calls/adapter.ts` (`useCallHistory`,
  `useCallSnapshot` → `getCall`, `useRecentDestinations`),
  `features/overview/adapter.ts` (recent calls, "has a completed call").
  `AGENT` holds only `call.read`, so an agent cannot place a call and
  never owns a call session bar.

## D1. One predicate, owned by identity

Add `identityapp.SeesTenantCalls(tc *ports.TenantContext) bool` (true for
the three roles above) next to `TenantContextFrom`. Reporting's
`scopeFilter` calls it (refactor, behaviour unchanged, its existing tests
are the guard). Telephony calls it too. Identity owns roles, so the role
names live with it; neither consumer imports the other (reporting is
Tier 1, telephony Tier 0). Rejected: copying the role list into
telephony (two lists drift); importing reporting from telephony
(forbidden direction).

## D2. Authorization sits in a telephony query service

`telephony/application.CallQueries` (new, small) holds `ListCalls(ctx,
tenantID, filter, page)` and `GetCall(ctx, tenantID, id)`:

- reads the `TenantContext` from `ctx`; none, or a zero principal, is an
  error (`Unauthenticated` at the handler), as in reporting;
- `ListCalls`: when `!SeesTenantCalls`, sets
  `filter.Participant = &tc.PrincipalID`, overwriting anything;
- `GetCall`: loads the call; when `!SeesTenantCalls` and no participant's
  `PrincipalID` equals the caller's, returns a new sentinel
  `ports.ErrCallNotFound` (also returned by the store for no rows).

The handler keeps validation and wire mapping and calls `CallQueries`
instead of the stores. `CallFilter` gains `Participant
*shareddomain.PrincipalID`; `CallStore.ListCalls` adds the same `EXISTS`
clause reporting uses, as a bound parameter. The RPC request gains no
field, so nothing on the wire can name a participant. Rejected: checking
in the handler (authorization is application logic, D-31); filtering the
page after the query (wrong page sizes, and it would read other people's
rows).

## D3. A call you may not see does not exist

`GetCall` answers `NotFound` with the fixed message `call not found` for:
an unknown id, another tenant's id (RLS returns no row) and a call the
narrowed caller was not on. The store's error text is no longer echoed. A
store failure that is not "no rows" becomes `Internal` ("call lookup
failed"), the sibling `ListCalls` pattern. The not-a-participant check is
in memory after one read, so its timing matches a found call, and the
other two cases already return before it; no measurable difference is
claimed beyond that.

## D4. What the rule covers

Only the role rule is applied. The call history keeps showing in-flight
calls to whoever may see them (an agent sees their own ringing or active
call). D-88's "terminated calls only" defines a record, not an audience,
so it is not copied. Owner question Q1 confirms this reading.

## D5. Console: the server decides

No console code decides which calls an agent may see. The adapters stay
as they are; the console tests prove that what the server returns is what
is shown. Copy: when the signed-in membership cannot see the tenant
(`permissionsFor` gains `seesTenantCalls`, mirroring D1, used for words
only), Call history's subtitle reads "Calls you took part in" and the
empty state "You have not taken part in any calls yet". Overview's recent
calls take the same subtitle. The call session's `GetCall` keeps working: only
holders of `call.place` (administrators) open a session, and they see the
tenant; agents cannot place calls. Task 3.1 still checks the session bar
shows a `NotFound` in words, not a raw code. Hidden or reworded UI is UX only.

## D6. API keys

An API key acts as its principal with that principal's roles, so the
same rule applies: a key whose principal is neither administrator nor
supervisor lists only calls that principal took part in (usually none).
This is D-88's behaviour for Reports today; recorded, not changed.

## Owner questions

- **Q1 (DECIDED, D-104, 2026-12-26: yes, in-flight calls stay; Reports stays terminated-only).** Should the agent-scoped call history still include in-flight
  calls (recommended: yes, D4; Reports remains terminated-only), or
  become terminated-only like Reports?
- No other ambiguity: D-88 names the audience ("a membership without an
  administrator or supervisor role") and the built rule names the roles.

## Proof

- U: `SeesTenantCalls` table; `CallQueries` with a fake store (narrowing
  overwrites a requested participant; admin/supervisor/platform keep the
  tenant; not-a-participant `GetCall` is `ErrCallNotFound`).
- I (`atsapbx_test`): `CallStore.ListCalls` participant filter; the
  handler through the real interceptor with agent/supervisor tokens.
- W: handler maps not-a-participant, unknown and foreign ids to identical
  `NotFound` bodies; no store text in the message.
- E: the running app's public ConnectRPC path with an agent API key /
  token (`telephony/e2e`).
- C/B/R: console shows what the server returns; R signs in as an agent
  on the rig and sees only their call.
