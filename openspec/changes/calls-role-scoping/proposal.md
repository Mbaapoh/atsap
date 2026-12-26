# Proposal — calls-role-scoping

## Why

`ListCalls` and `GetCall` (TelephonyService) authenticate the caller and
refuse a body tenant that is not the token's, but check no role: any
member of a tenant reads every call of that tenant. The gap was recorded,
not widened, by console-apis-phase-a (design D5, coverage G2) and is open
in `docs/PROGRESS.md` (Medium, R3) and `docs/HANDOFF.md` §1 item 5.

D-88 already settled who may see which calls for Reports, and D-92 kept
that rule ("agent-scoped reads that a filter cannot widen"). The living
spec `reporting/call-records` states it as "Agents see only their own
records". The operational call history is the same data with the same
audience, so it should obey the same rule. This change applies that rule;
it adds no role, action or semantics.

## What changes

1. **One rule, one definition.** The D-88 predicate ("a membership
   holding `TENANT_ADMIN`, `PLATFORM_ADMIN` or `SUPERVISOR` sees the
   tenant; anyone else is narrowed to calls where their principal is a
   participant") moves from `reporting/application.scopeFilter` to one
   exported identity helper, so Reports and the call history cannot drift.
   Reports' behaviour is unchanged.
2. **`ListCalls` is scoped in telephony's application layer.** A narrowed
   caller gets only calls with a participant whose `principal_id` is
   theirs. No request field can widen it. Filters still apply on top.
3. **`GetCall` is scoped the same way.** A narrowed caller asking for a
   call they were not on gets the same `NotFound`, with the same fixed
   message, as for a call that does not exist or belongs to another
   tenant (identity/access-control: "indistinguishable from absent"). The
   handler stops echoing store error text.
4. **The console follows the server.** Call history, the Overview's
   recent calls and the dialler's recent destinations show an agent only
   their own calls, because the server returns only those. No console
   role check is added to decide visibility; an agent's empty history says
   so in words.

## Non-goals

- No new role, action or permission (`call.read` stays as it is; it is
  not made a gate here, D-88 does not gate on it).
- In-flight calls stay in the call history (D-88's "terminated only" is a
  property of Reports' records, not of the role rule). See design D4 and
  owner question Q1, decided in D-104 (2026-12-26).
- No change to `TerminateCall`/`PlaceCall` authorization, to Reports'
  output, or to the CDR ledger (D-92).

## Impact

- `api/internal/identity/application` (helper), `api/internal/reporting/application`
  (uses the helper), `api/internal/telephony/{application,ports,postgres,rpc}`,
  `api/cmd/atsap-api/main.go` (wiring).
- Console: `features/calls`, `features/overview` copy and tests only.
- Spec: `telephony-core/call-lifecycle` (one modified, one added
  requirement).
- Docs at change end: `docs/API.md` (TelephonyService rows note the
  scoping), PROGRESS gap R3 closed, HANDOFF §1 item 5 removed.
- No dependency, no migration (`call_participants.principal_id` exists
  since D-88), no security trade-off: the change only narrows access.
