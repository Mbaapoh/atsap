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
| An agent lists only the calls they took part in | U, I, E, C, B, R | U `TestSeesTenantCalls` (`identity/application`), `TestCallQueries_ListNarrowsAgent` incl. an overwritten requested participant *(new `telephony/application/queries_test.go`)*; I `TestCallStore_ListCallsByParticipant` (own, colleague's, unattributed carrier, in-flight) and `TestTelephonyHandler_ListCallsByRole` through the interceptor; E `TestCalls_AgentSeesOwnCallsOnly` (`telephony/e2e/calls_scope_test.go`, written and green at 1.5); C `CallsPage shows what the server returns to an agent`; B `calls.spec.ts` "an agent sees only their calls"; R `calls.rig.spec.ts` "an agent's history holds only their call" |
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

## Results (tasks 1.5, 2.1, 3.2, 4.1; 2026-12-26, deployed HEAD)

Deploy: `docker compose --env-file .env -f deploy/docker-compose.yml build app`
then `up -d --no-deps app`; schema `31|f` (not dirty); log "licensing:
entitlement in force","state":"Valid"; `/readyz` ok.

| Tier | Command | Result |
|---|---|---|
| E 1.5 | `E2E_DATABASE_URL=...atsapbx go test -tags e2e -count=1 -run TestCalls_AgentSeesOwnCallsOnly ./internal/telephony/e2e/` | `ok  	atsap-api/internal/telephony/e2e	0.394s` (agent lists own call only; colleague, unknown and carrier `GetCall` give identical 404; supervisor and admin see all) |
| R 3.2 | `ATSAPBX_RIG_REQUIRED=1 npx playwright test e2e/calls.rig.spec.ts --workers=1` | `3 passed (12.8s)` (agent who owns an extension sees only their call; admin sees both). New helper `seedParticipantCall` in `e2e/support/rig.ts` |
| Lint | `golangci-lint run --build-tags integration,e2e ./...` | `0 issues.` |
| Go U | `go test -count=1 ./...` | exit 0, 35 ok lines |
| Go I (`atsapbx_test`, `-p 1`) | `go test -tags integration -count=1 -p 1 ./...` | exit 0, 45 ok lines |
| Race | HANDOFF §6 docker recipe (`golang:1.26.12-bookworm`) | exit 0, 35 ok lines |
| Go e2e | `make rig-restore`, then `go test -tags e2e -count=1 -p 1 ./...` with `E2E_DATABASE_URL` live | exit 0, 38 ok lines (phones not running) |
| Console lint, typecheck | `npm run lint`, `npm run typecheck` | both clean |
| Console C | `npm run coverage` | `Test Files  48 passed (48)`, `Tests  765 passed (765)` |
| Console B | `npm run e2e` | `76 passed (1.4m)` |
| Console R | `npm run integration` | `50 passed (2.2m)` |
| Console UAT | `npm run uat` | `3 passed (23.7s)` |
| Quality | `mise exec -- make quality` | exit 0; govulncheck "No vulnerabilities found."; gitleaks "no leaks found"; audit "found 0 vulnerabilities" |
| Ratchet | `make coverage-ratchet` | `go.unit floors ratcheted: total 83.2%` (was 82.8); `console floors: { statements: 97.5, branches: 91.3, functions: 99, lines: 98.5 }` |
| Secrets | `make secrets` | `no leaks found` |
| Docs | `./scripts/check-docs.sh`; `openspec validate calls-role-scoping --strict`; `openspec validate --specs --strict` | `== docs checks passed ==`; `Change 'calls-role-scoping' is valid`; `Totals: 23 passed, 0 failed (23 items)` |

Docs changed: PROGRESS R3 closed, HANDOFF section 1 item and a section 2
entry, `docs/API.md` ListCalls and GetCall rows, `docs/uat/reporting.md`
steps 7-8. No product code changed; no defects found.
