# Coverage — calls-role-scoping (D-93)

Tiers: U unit, I integration (`atsapbx_test`, `-p 1`), W wire
(`telephony/rpc/handler_test.go`), E Go e2e (`api/internal/telephony/e2e`,
running app), C console component, B Playwright mocked, R real API
(`console/e2e/calls.rig.spec.ts`), A UAT. Test names are proposed;
qa-engineer fixes them at 0.1. *(new)* marks a file that does not exist.

Scenario count in `specs/telephony-core/call-lifecycle/spec.md`: 2 added
to the modified listing requirement (4 restated unchanged), 4 in the
added detail requirement.

| Scenario | Tiers | Tests |
|---|---|---|
| A placed call appears in the list (restated) | existing | existing I/E unchanged; run as an administrator |
| Another tenant's calls never appear (restated) | existing | existing I/W unchanged |
| Filters narrow the list (restated) | existing, I | existing I; I `TestListCalls_AgentFiltersApplyWithinScope` |
| No engine identifier is listed (restated) | existing | existing W/E unchanged |
| An agent lists only the calls they took part in | U, I, E, C, B, R | U `TestSeesTenantCalls` (`identity/application`), `TestCallQueries_ListNarrowsAgent` incl. an overwritten requested participant *(new `telephony/application/queries_test.go`)*; I `TestCallStore_ListCallsByParticipant` (own, colleague's, unattributed carrier, in-flight) and `TestTelephonyHandler_ListCallsByRole` through the interceptor; E `TestCalls_AgentSeesOwnCallsOnly` *(new `telephony/e2e/calls_scope_test.go`)*; C `CallsPage shows what the server returns to an agent`; B `calls.spec.ts` "an agent sees only their calls"; R `calls.rig.spec.ts` "an agent's history holds only their call" |
| A supervisor or administrator lists the tenant's calls | U, I, E, R | U role table rows `SUPERVISOR`, `TENANT_ADMIN`, `PLATFORM_ADMIN`; I `TestTelephonyHandler_ListCallsByRole` supervisor row; E same test, supervisor half; R supervisor half |
| An agent reads a call they took part in | U, I, E | U `TestCallQueries_GetOwnCall`; I `TestTelephonyHandler_GetCallByRole` own row; E `TestCalls_AgentSeesOwnCallsOnly` |
| An agent's query for a colleague's call looks like a miss | U, W, I, E | U `TestCallQueries_GetColleagueCallIsNotFound`; W `TestGetCall_NotFoundIsIdentical` (unknown, foreign, not-a-participant: same code and message, no store text; other store error is Internal); I handler row; E colleague `GetCall` is `NotFound` |
| A supervisor reads any call of the tenant | U, I, E | U role rows; I `TestTelephonyHandler_GetCallByRole` supervisor row; E supervisor half |
| The console's call history shows an agent only their calls | C, B, R, A | C `permissionsFor seesTenantCalls` and the wording on CallsPage and OverviewPage; C session bar shows a `NotFound` in words; B mocked agent session (axe clean); R rig agent walk; A UAT step |
| Reports' rule unchanged after the predicate moves (refactor guard) | U, I | existing `reporting/application/service_test.go` and `reporting/postgres/store_integration_test.go` unchanged and green |

## Gaps

- Timing indistinguishability is argued (design D3: one read, in-memory
  check) rather than measured; no timing test is proposed.
- API keys follow their principal's roles (design D6); one I row with an
  agent-role key proves it, no separate E.

**Commit note (main session).** Tasks 1.2, 1.3 and 1.4 landed together
in `eab1bd3` (its message names only 1.4): the 1.2 integration test
already exercised the 1.3 query service and the 1.4 handler signature,
so the per-task commits would not build on their own. 1.1 is `45cf3f8`.
