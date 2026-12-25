# Tasks — IVR flow graph

Shift-left cadence (D-93, `docs/TESTING.md` §8). Each task is one
commit, pushed after its gates pass:
1. `qa-engineer` writes the task's tests and shows them failing;
2. `implementer` makes them pass and runs the fast tiers;
3. `code-reviewer` approves;
4. the main session ticks, commits and pushes.

The **slice gate** after each section runs full integration on
`atsapbx_test`, that slice's e2e and its browser specs. The test plan is
`coverage.md`.

Tiers: U is Go unit, I is Go integration (on `atsapbx_test`), W is the
RPC/wire layer, E is Go e2e on the rig, C is console component (vitest),
B is browser (Playwright `e2e`, mocked transport), R is browser on the rig
(Playwright `*.rig.spec.ts`, the real API) and A is UAT.

## 0. Test plan

- [x] 0.1 `coverage.md`: every delta-spec scenario mapped to tiers (U/I/W/E/C/B/R/A) and named tests; gaps with reasons (qa-engineer)

## 1. Slice: the graph runs today's flows unchanged (no behaviour change)

- [x] 1.1 Domain: `Destination` value type and kind registry; revision graph types; graph validation of structure (D1, D2, D6 structural rules: missing entry, unreachable node, dead end including a schedule with no closed branch, missing node reference, input-free cycle, depth) — U
- [x] 1.2 Domain: pure interpreter `Step` for schedule/menu/play/goto/hangup with today's semantics (D3) — U
- [x] 1.3 Domain: v1 → v2 conversion on read, a test per v1 shape proving identical routing (D5) — U
- [x] 1.4 Migration 0026 (`schema_version`, `graph`) and store read/write of v2; v1 rows load as v2 — I
- [x] 1.5 Telephony IVR session steps the interpreter over ARI, replacing the D-90 path. No IVR e2e exists today; the D-90 path is guarded by the unit tests `TestCallArrived_IVRDigitRoutesToDestination`, `TestCallArrived_IVRInvalidDigitUsesFallback`, `TestCallArrived_IVRNoInputTimeoutUsesFallback`, `TestCallArrived_IVRInvalidWithoutFallbackHangsUp`, `TestCallArrived_IVRPromptFailureTerminates`, `TestIVRDigit_UnknownChannelIsIgnored` (`api/internal/telephony/application/service_test.go`) and `TestEventLoop_ChannelDtmfReceivedRoutesToSink` (`telephony/acl/eventloop_test.go`), and the integration test `TestFlowStore_VersionsKeepMenuTimeoutAndFallbacks` (`pbx/postgres/flow_store_integration_test.go`); all stay green unchanged in meaning. The session pins the revision for the call (scenario "A call in progress keeps the revision it started on", D3) and ends an unroutable step with a stated reason (scenario "A branch that cannot be routed at call time ends the call with a reason"); skips a repeated Answer on an already-answered channel (goto into a flow); accepts that an empty closed branch now hangs up `ivr_unroutable` instead of the router refusing it (D3 as built) — U (media fake), I
- [x] 1.6 Carrier ingress attributes a flow's number (defect G7, found by the 1.7 e2e): a new migration replaces `carrier_ingress_match` so the dialled number matches `inbound_numbers` or `ivr_flows` of the trunk's tenant, with an `ingress_lookup_ivr_flows` SELECT policy in the 0016 pattern (D-77, D-101); a number that is a flow in one tenant and an inbound number in another behind the same address stays refused — I (`TestIngressStore_AttributesAFlowNumber`)
- [x] 1.7 Slice-1 gate: full Go I on `atsapbx_test`; E inbound carrier call through a converted v1 flow (new, the first IVR e2e); lint, unit, race (§6 container) — E

## 2. Slice: schedules in a time zone (weekends closed)

- [x] 2.1 Domain: `Schedule` with IANA zone, weekday ranges, cross-midnight, local-date holidays, override states — U including DST cases
- [x] 2.2 Migration: `ivr_schedules` with RLS, `tenants.time_zone`; schedule CRUD and audited override in the application (scenario "Schedules are isolated per tenant": RLS proven on `ivr_schedules`) — I From the 2.1 review: a constructor that restores a stored override and its end time with validation; `ActiveOverride(now)` so an expired "until next" override is never reported (AC-10.9); unit tests for the zero `Schedule` and for `closed_until_next` set inside a range that crossed midnight from the previous day. `FlowCalendar` evaluates real schedule ids through the store here (its `IsHoliday` takes an instant; holidays are local dates).
- [x] 2.3 API: schedule and override RPCs, tenant time zone; proto/OpenAPI/TS; `docs/API.md` — W
- [x] 2.4 Console: tenant time zone and Schedules screen with override — C, B, R
- [x] 2.5 Slice-2 gate: E a call on an uncovered weekday takes the closed branch (clock-independent); full I on `atsapbx_test`; lint, unit, race; console C/B/R green — E

## 3. Slice: typed destinations and multi-level menus

- [x] 3.1 Application: publish/activate validation across aggregates (extensions, flows, outbound policy, schedules; depth ≤ 5 across flow hops; menu timeout 1–60 s and retries 0–5 per design D1; names the node), refusing through publish the structural cases from 1.1 (scenarios "An unreachable node is refused", "A dead end is refused", "A cycle without caller input is refused", "A closed flow with no destination refuses" (now a publish-time dead-end refusal)) and another tenant's flow, schedule or extension as not found (scenario "A reference to another tenant's object is refused as not found", D6) — U, I
- [x] 3.2 Telephony routing to `flow`, `external` and `hangup` destinations; `external` placed through the placement path so the outbound class and fraud guard are re-checked at dial time (scenario "An external destination refused at dial time ends the call with a stated reason", D9); a `flow` hop pins the entered flow's active revision for the call ("A call in progress keeps the revision it started on") — U, I Also wire PlaybackFinished from the ARI event loop to the session, so a v2 `play` node moves on (1.5 as built: a play node otherwise waits until hangup; converted v1 rows have none).
- [x] 3.3 API: graph/destination messages on publish/get; v1 fields deprecated and translated; graph-only publishes need placeholders for, or a migration relaxing, the NOT NULL v1 columns (D5 as built) — W Once graph publishes exist, switch the interim fixtures that write v2 rows directly (`TestResolveInbound_StoredScheduleAnsweredAtCallTime`, `publishGraph` in `schedules_integration_test.go`, `activateScheduleGraph` in `e2e/ivr_test.go`) to publish through the API. Also switch the 3.1 helper `publishCandidate` (flows_integration_test.go, which activates through rollback) to `PublishFlow`; refusals now read `invalid input: node "<id>": <cause>`, which the wire test must expect.
- [x] 3.4 Console: Call flows tree editor (menu → option → node, destination picker by kind, validation errors per node; republish unchanged keeps the whole graph) — C, B, R (`flows.rig.spec.ts` republish and refusal specs moved to the graph), **slice gate: E carrier call through a two-level flow; full I** From the 3.3 review: W tests for "set graph or config, not both" and "graph is required"; an empty graph on CreateFlow gets a graph refusal, not "invalid extension"; once the console sends `graph`, stop sending `config`.
- [x] 3.5 Slice-3 gate: deploy HEAD to the rig, full I on `atsapbx_test`, full Go e2e incl. an inbound call through a two-level graph flow, console C/B/R (axe), race — E. May run together with the slice-4 gate (4.3) on the same build, ticking both from one recorded run.

## 4. Slice: menu behaviour

- [x] 4.1 Re-prompt with retries, then fallback; `ivr_no_input`/`ivr_invalid_input` — U, I
- [x] 4.2 Direct dial and `*`/`#` keys (D8), console fields — U, C, B, **slice gate: E where DTMF can be driven, else recorded gap; full I** From the 4.1 review: a session test where a PlaybackFinished arrives between re-prompts and the attempts count is unchanged.
- [x] 4.3 Slice-4 gate: E a carrier call reaches an extension by direct dial through a menu, plus the 4.1/4.2 behaviour on the rig; run together with 3.5 on one build. From the 4.2 review: an application-level test that pinning a flow skips `ListNumbers` when no menu allows direct dial — E

## 5. Slice: integrity

- [x] 5.1 `DeleteExtension` refuses while an active revision targets it, naming flows; console shows the refusal (scenario "Deleting an extension a flow uses") — I, W, C, R
- [x] 5.2 `DeleteFlow` and the schedule delete refuse while another flow's active revision enters the flow, or any active revision uses the schedule, naming the referring flows (D7); console shows the refusal (scenarios "Deleting a flow another flow enters", "Deleting a schedule a flow uses") — I, W, C, R, **slice gate: full I**

## 6. Change end

- [ ] 6.1 Full Go e2e, `make console-check`, phone UATs (owner consent), `docs/uat/ivr-menu.md` extended and run with a real handset, `make quality`, `make coverage-ratchet` (qa-engineer)
- [ ] 6.2 Docs: LLD-03 §3.2.1 marked implemented, PROGRESS, HANDOFF, `make docs`, `openspec validate --specs --strict` (docs-steward); then `/opsx:archive`
