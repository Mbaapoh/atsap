# Tasks — calls-role-scoping

Shift-left cadence (D-93, `docs/TESTING.md` §8): one task is one commit,
tests written red first by `qa-engineer`, then `implementer`, then
`code-reviewer`. Tiers: U unit, I integration (**`atsapbx_test` only**),
W wire (handler tests), E Go e2e against the running app, C console
component, B Playwright mocked, R real API (rig), A UAT. Test plan:
`coverage.md`. No task needs the owner's phones.

## 0. Test plan

- [ ] 0.1 `coverage.md` and `acceptance.md` reviewed against the final delta spec; every scenario mapped to tiers and named tests; owner question Q1 (design) answered or the recommended reading recorded (qa-engineer, product-owner)

## 1. Slice: the rule, server side

- [ ] 1.1 Identity: `identityapp.SeesTenantCalls(tc)` (true for `TENANT_ADMIN`, `PLATFORM_ADMIN`, `SUPERVISOR`); reporting's `scopeFilter` uses it, behaviour unchanged — U (role table incl. no roles and unknown role), existing reporting U/I green
- [ ] 1.2 Store: `CallFilter.Participant`; `CallStore.ListCalls` narrows by `call_participants.principal_id` as a bound parameter; `CallStore.GetCall` returns `ports.ErrCallNotFound` for no rows — I (`atsapbx_test`: own call, colleague's call, unattributed carrier call, filters within scope)
- [ ] 1.3 Application: `telephony/application.CallQueries` (`ListCalls`, `GetCall`) applies D1 from the context; a narrowed caller's requested participant is overwritten; not-a-participant `GetCall` is `ErrCallNotFound`; no principal is an error — U (fake store)
- [ ] 1.4 Handler: `TelephonyHandler` calls `CallQueries` (wired in `main.go`); `GetCall` answers `NotFound` "call not found" for unknown, foreign and not-a-participant ids, `Internal` for other store errors, no store text — W (identical bodies), I (handler through the real interceptor with agent, supervisor and admin tokens on `atsapbx_test`)
- [ ] 1.5 E: on the running app's public ConnectRPC path, an agent token lists only its own call and gets `NotFound` for a colleague's `GetCall`; a supervisor sees both — E (`telephony/e2e`, `E2E_DATABASE_URL`)

## 2. Slice gate

- [ ] 2.1 Full Go I on `atsapbx_test`, full Go e2e, race, `mise exec -- make lint`, `mise exec -- make quality`

## 3. Slice: the console follows the server

- [ ] 3.1 Copy: `permissionsFor` gains `seesTenantCalls` (words only); Call history and Overview recent calls read "Calls you took part in" and the agent empty state; the session bar shows a `NotFound` in words — C (agent vs supervisor session; the list shows exactly what the mock server returns), B (mocked agent session: own call only, wording, axe clean)
- [ ] 3.2 R: on the rig, sign in as an agent who owns an extension with one call and see only that call in Call history; a supervisor sees the tenant — R (`calls.rig.spec.ts`)

## 4. Change end

- [ ] 4.1 Full Go I, Go e2e, `make console-check`, console B and R, `make quality`, `make coverage-ratchet`, SCA, secrets; `docs/uat/reporting.md` (or a calls UAT step) gains the agent call-history walk; `docs/API.md` TelephonyService rows note the scoping; PROGRESS gap R3 closed and HANDOFF §1 item 5 removed; `make docs`; `openspec validate --specs --strict` — A
