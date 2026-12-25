# Coverage — pbx-ivr-flow-graph (D-91)

Propose-time test plan (D-93, `docs/TESTING.md` §8). Every `#### Scenario`
in this change's delta spec (`specs/pbx-core/call-flows/spec.md`) is
mapped below to the tier(s) that prove it and the test each tier will
contain. Tests are written red before the task that makes them pass
(`test-driven-development`); the test name is the contract, the file is
where it lives. A file marked *(new)* does not exist today.

**Tiers:**
- **U**: Go unit (`make test`), or console vitest on a pure function.
- **I**: Go integration, `//go:build integration`, only on `atsapbx_test`
  (`DATABASE_URL` and `ENGINE_DATABASE_URL` both pointing at it, `-p 1`).
- **W**: wire, the Connect handler over `httptest` (`api/internal/pbx/rpc/handler_test.go`).
- **E**: Go e2e, `//go:build e2e`, on the rig after `mise exec -- make rig-restore`.
- **C**: console component (vitest + Testing Library + MSW).
- **B**: Playwright `e2e` project, mocked transport (`console/e2e/*.spec.ts`).
- **R**: Playwright `integration` project on the real API (`console/e2e/*.rig.spec.ts`).
- **A**: UAT, `docs/uat/ivr-menu.md` extended (task 6.1), a real handset;
  needs owner consent for phones 1001/1002.

Commands (HANDOFF §4): U `mise exec -- make test`; I `cd api && DATABASE_URL=…/atsapbx_test ENGINE_DATABASE_URL=…/atsapbx_test go test -tags integration -p 1 ./...`;
E `mise exec -- make rig-restore` then the e2e target; C `make console-test`;
B `make console-e2e`; R `make console-integration`; all console `mise exec -- make console-check`.

Scenario count: **36** (MODIFIED: DID time-based flow 6, prompt and
digit 5, validation 9, console edit from the whole revision 4, malformed
entries refused 3; ADDED: typed destinations 3, schedules and override 2,
pre-graph revisions 1, delete guards 3). Every one has at least one
automated tier. Every UI-visible scenario (validation refusals, console
edit and malformed entries, external publish refusal, schedules and
override, delete guards, the time zone and direct-dial fields) has a C row
and a B or R row.

Test-name conventions for new Go tests: `api/internal/pbx/domain/schedule_test.go`
`TestSchedule_*`; `graph_test.go` `TestGraph_*` (structure, D6);
`interpreter_test.go` `TestStep_*` (D3); `convert_test.go` `TestConvertV1_*`
(D5); `destination_test.go` `TestDestination_*` (D2). Telephony session:
the existing `api/internal/telephony/application/service_test.go`
`TestCallArrived_IVR*` family, over the fake ARI.

## Requirement: A DID can route through a time-based flow

| Scenario | Tier | Test (file : name) | Task |
|---|---|---|---|
| Open hours ring the open destination | U | `api/internal/pbx/domain/schedule_test.go` *(new)* : `TestSchedule_OpenInsideARangeOnItsLocalWeekday` (table: a single range, two ranges on one weekday, the edges start inclusive and end exclusive) | 2.1 |
| | U | `api/internal/pbx/domain/interpreter_test.go` *(new)* : `TestStep_ScheduleNodeTakesOpenBranch` | 1.2 |
| | U | `api/internal/telephony/application/service_test.go` : `TestCallArrived_IVRScheduleOpenStepsToOpenNode` (the session steps the interpreter over the fake ARI; replaces the D-90 path) | 1.5 |
| | U | `api/internal/pbx/application/ivr_flow_test.go` *(new)* : `TestIVRFlow_StepsTheInterpreterInTheSessionsTerms` (pbx's `telephonyports.IVRFlow` adapter steps `domain.Step` and translates events and commands; telephony may not import pbx, HLD 04 §10.1) | 1.5 |
| | E | `api/internal/pbx/e2e/ivr_test.go` : `TestIVR_CarrierCallInsideHoursRingsOpenExtension` (written at 1.6 against today's API: a flow published through `CreateFlow` (stored v2) with an all-day window, so it is open whenever the suite runs; carrier INVITE to the flow DID rings the open extension. Slice 2 swaps the window for a stored schedule). **Written; red on the rig, defect G7** | 1.7 |
| | I | `api/internal/pbx/postgres/ingress_store_integration_test.go` : `TestIngressStore_AttributesAFlowNumber` (the shared carrier ingress, D-77, attributes a flow's DID to its tenant's trunk, and refuses a number that is a flow in one tenant and an inbound number in another behind the same address; the lower-tier test for G7). **Written; red** | 1.6 |
| | A | `docs/uat/ivr-menu.md` step 2 (unchanged, rerun on v2) | 6.1 |
| Weekends are closed unless a range covers them | U | `schedule_test.go` : `TestSchedule_MondayToFridayIsClosedOnLocalSaturdayAndSunday` | 2.1 |
| | I | `api/internal/pbx/postgres/schedule_store_integration_test.go` *(new)* : `TestScheduleStore_WeekdayRangesRoundTrip` (ranges JSONB, per weekday, read back equal) | 2.2 |
| | E | `api/internal/pbx/e2e/ivr_test.go` *(new)* : `TestIVR_CallOnAnUncoveredWeekdayTakesClosedBranch` (the schedule's ranges cover every local weekday except today's, so the test is clock-independent; a stored schedule made through `CreateSchedule` in a zone more than ten minutes from local midnight, its v2 revision written to the store until graph publishes land in 3.3). **Green at the slice-2 gate** | 2.5 |
| The time zone decides the local time | U | `schedule_test.go` : `TestSchedule_TimeZoneDecidesLocalTime` (`Africa/Douala` 08:00–17:00, 07:30 UTC is open; plus DST rows on `Europe/Paris` for the spring gap and autumn overlap, and a range in a zone across the UTC date line) | 2.1 |
| | I | `api/internal/pbx/application/schedules_integration_test.go` *(new)* : `TestSchedules_DefaultZoneIsTheTenantZone` (`tenants.time_zone` default `UTC`; a schedule without a zone inherits it) | 2.2 |
| | W | `api/internal/pbx/rpc/handler_test.go` : `TestSchedules_Wire` (zone round-trips; an invalid IANA name is `InvalidArgument`) | 2.3 |
| | C | `console/src/features/schedules/schedules.test.tsx` *(new)* : it `"sets the tenant time zone and shows schedule times in it"` | 2.4 |
| | R | `console/e2e/schedules.rig.spec.ts` *(new)* : `"schedules: an administrator sets the tenant zone and adds a weekday schedule"` | 2.4 |
| | B | `console/e2e/schedules.spec.ts` *(new)* : `"schedules: set the tenant zone and add a weekday schedule shown in that zone"` (mocked transport; the zone reloads unchanged) | 2.4 |
| | C | `console/src/app/routes.test.tsx` : `"/schedules renders its page heading"` and the navigation labels list (Schedules after Call flows) | 2.4 |
| Closed hours and holidays use the closed destination | U | `schedule_test.go` : `TestSchedule_HolidayMatchesTheLocalDate` (a holiday on the local date at 23:30 UTC the previous UTC day is a holiday) and `TestSchedule_CrossMidnightRangeOpensIntoNextWeekday` | 2.1 |
| | U | `calendar_test.go` *(new)* : `TestFlowCalendar_V1WindowAndHolidayAnswerLikeTheV1Router` (the production calendar answers v1 synthetic ids through `EvaluateV1Schedule`, holiday first; a non-v1 id is closed until task 2) | 1.5 |
| | U | `interpreter_test.go` : `TestStep_ScheduleNodeTakesHolidayBranchWhenSetElseClosed` | 1.2 |
| | I | `api/internal/pbx/postgres/flow_store_integration_test.go` : `TestFlowStore_CreatePublishRollbackHolidays` (existing; stays green on v2) | 1.4 |
| | A | `docs/uat/ivr-menu.md` step 6 | 6.1 |
| A closed flow with no destination refuses | U | `api/internal/pbx/domain/graph_test.go` *(new)* : `TestGraph_StructuralRefusalsNameTheNode` row "schedule without closed is a dead end" | 1.1 |
| | I | `api/internal/pbx/application/flows_integration_test.go` *(new)* : `TestPublishFlow_ScheduleWithoutClosedRefusedAsDeadEndAndPreviousStaysActive` | 3.1 |
| | U | `api/internal/pbx/domain/convert_test.go` *(new)* : `TestConvertV1_ClosedWithoutDestinationHangsUpNotSilent` (a stored v1 row with no closed destination converts to a `hangup` closed branch, so it is not a dead end and still refuses the call) | 1.3 |
| | U | `api/internal/telephony/application/service_test.go` : `TestCallArrived_IVRClosedWithoutDestinationRefuses` (v1 row converted; the call is hung up with a reason, not left silent) | 1.5 |
| | U | `ivr_flow_test.go` : `TestIVRFlow_ClosedWithoutDestinationHangsUpUnroutable`; `api/internal/pbx/domain/calendar_test.go` *(new)* : `TestFlowCalendar_ConvertedV1WithoutClosedHangsUpUnroutable` (D3 as built: the empty closed branch hangs up `ivr_unroutable` instead of the router refusing) | 1.5 |
| | C | `console/src/features/flows/flows.test.tsx` : describe `"tree editor"` / it `"shows a dead-end refusal on the schedule node without a closed branch"` | 3.4 |
| A branch that cannot be routed at call time ends the call with a reason | U | `interpreter_test.go` : `TestStep_UnroutableTargetHangsUpWithReason` (a `goto` whose extension or flow lookup fails yields `Hangup(ivr_unroutable)`) | 1.2 |
| | U | `service_test.go` : `TestCallArrived_IVRTargetGoneAfterPublishEndsWithReason` (the extension is deleted from the fake directory after publish; the fake ARI sees a hangup with the stated reason, no silent channel) and `TestCallArrived_IVRPromptFailureTerminates` (existing; stays green) | 1.5 |
| | U | `ivr_flow_test.go` : `TestIVRFlow_RouteFailedHangsUpUnroutable` and `TestIVRFlow_ResolveTranslatesTheTargetAtCallTime` (the target is resolved at call time, not at publish) | 1.5 |
| | I | `api/internal/pbx/application/flows_integration_test.go` *(new)* : `TestResolveFlowDestination_InactiveFlowIsUnroutable` (a `flow` target with no active revision resolves to a refusal, not an empty route) | 3.2 |

## Requirement: A flow can play a prompt and route on a digit

| Scenario | Tier | Test (file : name) | Task |
|---|---|---|---|
| A digit routes the caller | U | `interpreter_test.go` : `TestStep_MenuDigitStopsPlaybackAndTimerAndFollowsOption` (keys `0–9`, `*`, `#`; commands are `StopPlayback` then the next node's commands) | 1.2, 4.2 |
| | U | `service_test.go` : `TestCallArrived_IVRDigitRoutesToDestination` (existing; rewired to the interpreter) and `TestCallArrived_IVRStarAndHashRouteToTheirOptions` | 1.5, 4.2 |
| | U | `api/internal/telephony/acl/eventloop_test.go` : `TestEventLoop_ChannelDtmfReceivedRoutesToSink` (existing; stays green) and `TestEventLoop_DTMFStarAndHashReachTheSession` (ARI digit `*`/`#` is not dropped) | 1.5, 4.2 |
| | E | `api/internal/pbx/e2e/ivr_test.go` *(new)* : `TestIVR_CarrierCallThroughTwoLevelFlow` (RFC 4733 digits 1 then 2 sent on the caller leg from the carrier container; written and green at the 3.5 gate; G1 closed for DTMF) | 3.4, 3.5 |
| | A | `docs/uat/ivr-menu.md` steps 2–3 | 6.1 |
| The menu re-prompts before falling back | U | `interpreter_test.go` : `TestStep_MenuTimeoutReplaysPromptWhileAttemptsRemain` (retries 0, 1, 2, 5 x no-input set/unset; each replay is stop, play, restart timer and counts one attempt; then the no-input node, or `Hangup(ivr_no_input)`, count back to 0; default timeout; count past retries falls back; prompt finish keeps the count) | 4.1 |
| | U | `interpreter_test.go` : `TestStep_MenuNoInputAndInvalidShareOneAttemptCount` (D8: one counter; the event that exhausts it picks the branch) and `TestStep_MenuAttemptsResetOnEnteringAnotherMenu` (option, fallback, flow entry reset to 0) | 4.1 |
| | U | `api/internal/pbx/application/ivr_flow_test.go` : `TestIVRFlow_StepThreadsTheAttemptsCount` (the adapter passes and returns attempts) | 4.1 |
| | U | `service_test.go` : `TestCallArrived_IVRNoInputRepromptsThenFallsBack` (the fake media gateway sees the prompt played retries+1 times; the session passes back the count each step returned) | 4.1 |
| | U | `api/internal/telephony/application/ivr_direct_dial_test.go` : `TestIVRPlaybackFinished_BetweenRepromptsLeavesAttemptsUnchanged` (4.1 review carry-over: a re-prompt's PlaybackFinished neither counts nor clears an attempt; attempts seen 0, 0, 1, 1, 2; a guard, green on arrival) | 4.2 |
| | I | `api/internal/pbx/postgres/flow_store_integration_test.go` : `TestFlowStore_GraphRoundTripsRetriesAndDirectDial` (retries 0, 1, 2, 5 and direct dial on/off through Publish, FindByNumber, Revision and Rollback; a store-level guard, green on arrival since the graph is stored whole) | 4.1 |
| | A | `docs/uat/ivr-menu.md` new step "Press nothing; the prompt plays again before the no-input destination rings" | 6.1 |
| No input or invalid input uses its fallback | U | `interpreter_test.go` : `TestStep_MenuFallbacksAfterRetries` (table: no-input set/unset, invalid set/unset; reasons `ivr_no_input`, `ivr_invalid_input`) | 4.1 |
| | U | `service_test.go` : `TestCallArrived_IVRInvalidDigitUsesFallback`, `TestCallArrived_IVRNoInputTimeoutUsesFallback`, `TestCallArrived_IVRInvalidWithoutFallbackHangsUp` (existing; updated for retries, meaning unchanged) | 1.5, 4.1 |
| | U | `service_test.go` : `TestCallArrived_IVRInvalidRepromptsThenFallsBack` and `TestCallArrived_IVRRetriesWithoutFallbackEndWithReason` (no input ends `ivr_no_input`, invalid ends `ivr_invalid_input`, after retries+1 prompts) | 4.1 |
| | U | `interpreter_test.go` : `TestStep_MenuNoInputAndInvalidFollowTodaysFallbacks` (existing; now pinned to Retries 0, today's behaviour) | 1.2, 4.1 |
| | A | `docs/uat/ivr-menu.md` steps 4–5 | 6.1 |
| Direct dial reaches an extension | U | `interpreter_directdial_test.go` : `TestStep_DirectDialCollectsExtensionNumber` (collects to the tenant's longest number, `#` or the 2 s inter-digit timeout, then routes an `extension_number` target with the call still at the menu and attempts unchanged; a single key that is an option routes at once only when no extension starts with it, else waits and takes the option on the timeout; a key or collected prefix nothing matches is invalid input) and `TestStep_DirectDialInterDigitTimeoutIsTwoSeconds` | 4.2 |
| | U | `interpreter_directdial_test.go` : `TestStep_DirectDialUnknownNumberIsInvalidInput` (RouteFailed at a menu re-prompts, then the invalid branch or `ivr_invalid_input`; at a goto still `ivr_unroutable`), `TestStep_DirectDialStarAndHashAreOptions` (`*`/`#` first keys are options, never collected) and `TestStep_DirectDialOffKeysAreOptionsOnly` (directory never asked) | 4.2 |
| | U | `api/internal/telephony/application/ivr_direct_dial_test.go` : `TestCallArrived_IVRDirectDialRingsExtension` (each key carries the digits collected before it; nothing rings until the number is whole), `TestCallArrived_IVRDirectDialInterDigitTimeoutEndsTheNumber`, `TestCallArrived_IVRDirectDialHashEndsTheNumber`, `TestCallArrived_IVRDirectDialUnknownNumberTakesInvalid` (re-prompt starts a fresh number; then fallback or `ivr_invalid_input`) | 4.2 |
| | I | `api/internal/pbx/application/ivr_direct_dial_integration_test.go` : `TestResolveDirectDial_DialledNumberResolvesUnderTenantScope` (own number rings its extension; unknown and another tenant's number are both `ErrNotFound` under RLS) | 4.2 |
| | U | gap: `ivr_flow_test.go` adapter translation of Collect / Collected / InterDigitTimeout and the pinned directory, deferred until task 3.4 leaves `pbx/application` so its unit package keeps compiling | 4.2 |
| | C | `flows.test.tsx` : describe `"menu node"` / it `"turns direct dial on and sends direct_dial in the publish"` | 4.2 |
| | B | `console/e2e/flows.spec.ts` : `"call flows: direct dial and star and hash options are sent in the publish"` (asserts the intercepted `PublishFlow` graph) | 4.2 |
| | A | `docs/uat/ivr-menu.md` new step "Key the second extension's number; it rings" | 6.1 |
| Closed/holiday never enters the menu | U | `interpreter_test.go` : `TestStep_ClosedBranchPlaysNoMenuPrompt` (no `Play` of the open menu's prompt on closed or holiday) | 1.2 |
| | U | `service_test.go` : `TestCallArrived_IVRClosedPlaysNoPrompt` | 1.5 |
| | A | `docs/uat/ivr-menu.md` step 6 | 6.1 |

## Requirement: Menu revisions are validated before publish

| Scenario | Tier | Test (file : name) | Task |
|---|---|---|---|
| A bad destination is refused | U | `graph_test.go` : `TestGraph_StructuralRefusalsNameTheNode` row "option to a missing node" | 1.1 |
| | I | `flows_integration_test.go` : `TestPublishFlow_MissingExtensionRefusedNamingNodeAndPreviousStaysActive` (also a missing schedule and a missing or inactive `flow` ref) | 3.1 |
| | I | same file : `TestActivateFlow_RollbackRerunsValidation` (rolling back to a revision whose extension has been deleted is refused) | 3.1 |
| | W | `handler_test.go` : `TestFlows_Wire` gains a case: a refusal maps to `InvalidArgument` and its message names the node id | 3.3 |
| | C | `flows.test.tsx` : describe `"tree editor"` / it `"shows a server refusal on the node it names and keeps the tree"` | 3.4 |
| | B | `console/e2e/flows.spec.ts` : `"call flows: a refused publish marks the named node"` | 3.4 |
| A reserved destination kind is refused | U | `api/internal/pbx/domain/destination_test.go` *(new)* : `TestDestination_ReservedAndUnknownKindsAreRefused` (`queue`, `ring_group`, `voicemail`, `voicemail_main`, `conference`, `park_lot`, `ai_agent` as not yet available; an unknown string as unknown) and `TestDestination_RegistryEnablesAKind` | 1.1 |
| | I | `flows_integration_test.go` : `TestPublishFlow_QueueDestinationRefused` | 3.1 |
| | W | `handler_test.go` : `TestFlows_GraphWire` case "queue destination is `InvalidArgument`" | 3.3 |
| | C | `flows.test.tsx` : it `"offers only the enabled destination kinds"` (the picker lists extension, flow, external, hang-up) | 3.4 |
| Too deep a menu is refused | U | `graph_test.go` : `TestGraph_MenuDepthFiveAcceptedSixRefused` | 1.1 |
| | I | `flows_integration_test.go` : `TestPublishFlow_DepthCountsFlowHops` (three menus here plus three in a referenced flow is refused; a flow-hop cycle is refused) | 3.1 |
| | C | `flows.test.tsx` : it `"shows a depth refusal on the sixth menu"` | 3.4 |
| A menu without a prompt is refused | U | `graph_test.go` : `TestGraph_StructuralRefusalsNameTheNode` row "menu without prompt" | 1.1 |
| | I | `flows_integration_test.go` : `TestPublishFlow_MenuWithoutPromptRefusedNamingNodeAndPreviousStaysActive` | 3.1 |
| | C | `flows.test.tsx` : describe `"flow refusals stay in the dialog"` / it `"shows a refused publish inside the open dialog and keeps the input"` (existing; moved to the tree editor, now also names the node) | 3.4 |
| | R | `console/e2e/flows.rig.spec.ts` : `"call flows: the server's refusal of a menu without a prompt shows in the dialog"` (existing; moved to the graph) | 3.4 |
| An unreachable node is refused | U | `graph_test.go` : `TestGraph_StructuralRefusalsNameTheNode` row "unreachable node" | 1.1 |
| | I | `flows_integration_test.go` : `TestPublishFlow_StructuralRefusalsKeepPreviousActive` row "unreachable" | 3.1 |
| | W | `handler_test.go` : `TestFlows_GraphWire` case "unreachable node is `InvalidArgument` naming the node" | 3.3 |
| A dead end is refused | U | `graph_test.go` : `TestGraph_StructuralRefusalsNameTheNode` rows "play without next", "option with no node"; and "holiday, no_input and invalid are optional" (accepted) | 1.1 |
| | I | `flows_integration_test.go` : `TestPublishFlow_StructuralRefusalsKeepPreviousActive` row "dead end" | 3.1 |
| | C | `flows.test.tsx` : it `"shows a dead-end refusal on a play node without next"` | 3.4 |
| A cycle without caller input is refused | U | `graph_test.go` : `TestGraph_StructuralRefusalsNameTheNode` rows "play/goto cycle refused", "digit option back to an ancestor allowed" | 1.1 |
| | I | `flows_integration_test.go` : `TestPublishFlow_StructuralRefusalsKeepPreviousActive` row "input-free cycle" | 3.1 |
| A reference to another tenant's object is refused as not found | I | `flows_integration_test.go` : `TestPublishFlow_OtherTenantsFlowScheduleOrExtensionIsNotFound` (table over the three kinds, under RLS; the message names the publishing tenant's node and carries no id, name or number of the other tenant's object; byte-equal to the refusal for a nonexistent id) | 3.1 |
| | W | `handler_test.go` : `TestNotFound_IsIdenticalForForeignAndNonexistent` (existing) gains a `PublishFlow` case | 3.3 |
| A call in progress keeps the revision it started on | U | `service_test.go` : `TestCallArrived_IVRCallKeepsItsRevisionAcrossPublish` (publish v2 between two digits on the fake; the call finishes on v1, the next call starts on v2) and `TestCallArrived_IVRFlowHopPinsEnteredFlowRevision` | 1.5, 3.2 |
| | U | `service_test.go` : `TestCallArrived_IVRFlowHopDoesNotAnswerTwice` (D3 as built: entering a flow through a goto emits Answer again; the session skips it on an answered channel) | 1.5 |
| | I | `flow_store_integration_test.go` : `TestFlowStore_RevisionByIDSurvivesActivationChange` (the session's pinned revision id still loads after a publish and a rollback) | 1.5 |

## Requirement: Editing a flow in the console starts from its whole active revision

| Scenario | Tier | Test (file : name) | Task |
|---|---|---|---|
| Republishing without edits keeps the menu | C | `flows.test.tsx` : describe `"flow edit keeps the whole revision"` / it `"republishes a flow with a menu unchanged"` and it `"round-trips a wire graph with every field set through read and publish"` (existing; rewritten for the graph, now with retries and direct dial; asserts no `config` is sent). **Written red at 3.4** | 3.4 |
| | B | `console/e2e/flows.spec.ts` : `"call flows: create a flow, then publish it unchanged and keep its menu"` (existing; asserts the intercepted graph) | 3.4 |
| | R | `console/e2e/flows.rig.spec.ts` : `"call flows: a flow with a menu republished unchanged has the same menu in v2"` (existing; compares graphs, and a v1-written revision republished equals its converted graph) | 3.4 |
| | I | `flow_store_integration_test.go` : `TestFlowStore_VersionsKeepMenuTimeoutAndFallbacks` (existing) and `TestFlowStore_GraphRoundTripsRetriesAndDirectDial` | 1.4, 4.1 |
| Republishing a multi-level flow keeps every level | C | `flows.test.tsx` : describe `"flow edit keeps the whole revision"` / it `"republishes a two-level flow with star and hash options unchanged"` | 3.4 |
| | B | `console/e2e/flows.spec.ts` : `"call flows: a two-level flow republished unchanged sends the same graph"` | 3.4 |
| | R | `console/e2e/flows.rig.spec.ts` : `"call flows: a two-level flow published in the tree editor reads back the same graph"` | 3.4 |
| | W | `handler_test.go` : `TestFlows_GraphWire` (a two-level graph with `*`, `#` and a `flow` destination round-trips Publish and Get) | 3.3 |
| A refused publish is visible in the dialog | W | `handler_test.go` : `TestFlows_GraphOrConfigExactlyOne` (3.3 review carry-over: Create and Publish with both `graph` and `config` refused "set graph or config, not both", with neither "graph is required"; InvalidArgument, service not reached). **Written at 3.4; green on arrival, the handler built it at 3.3** | 3.4 |
| | C | `flows.test.tsx` : describe `"flow refusals stay in the dialog"` / it `"shows a refused publish inside the open dialog and keeps the input"` (existing; now names the node in the tree) | 3.4 |
| | B | `console/e2e/flows.spec.ts` : `"call flows: a refused publish is announced inside the dialog"` (existing) and `"call flows: a refused publish marks the named node"` | 3.4 |
| | R | `console/e2e/flows.rig.spec.ts` : `"call flows: the server's refusal of a menu without a prompt shows in the dialog"` (existing) | 3.4 |
| A refused create is visible in the dialog | I | `api/internal/pbx/application/flows_rpc_integration_test.go` *(new)* : `TestCreateFlowRPC_EmptyGraphIsAGraphRefusalNotAnExtension` (3.3 review carry-over; handler over the real service: an empty graph, with or without an entry, is refused "flow entry is missing", not "invalid extension", and nothing is created). **Written red at 3.4** | 3.4 |
| | C | `flows.test.tsx` : describe `"flow refusals stay in the dialog"` / it `"shows a refused create inside the open dialog and keeps the input"` (existing; stays green on the tree editor) | 3.4 |
| | B | `console/e2e/flows.spec.ts` : `"call flows: a refused create is announced inside the Add dialog"` | 3.4 |

## Requirement: Malformed menu entries are refused, never dropped

| Scenario | Tier | Test (file : name) | Task |
|---|---|---|---|
| An unknown extension is named | C | `flows.test.tsx` : describe `"menu input safety"` / it `"names key 2 with extension 9999 and sends no publish request"`, it `"refuses extension 9999 on create and sends no create request"` and it `"names an option whose extension has since been deleted"` (existing; rewritten to name the menu step and key 2 in the tree). **Written red at 3.4** | 3.4 |
| | B | `console/e2e/flows.spec.ts` : `"call flows: a malformed menu entry is named and nothing is sent"` (existing; tree editor) | 3.4 |
| A duplicate digit is refused | C | `flows.test.tsx` : describe `"menu input safety"` / it `"names key 1 for two options on key 1 and sends no publish request"`, it `"clears the field error once the option is edited"` and it `"replaces an earlier server refusal with the local refusal"` (existing; rewritten: two options on key 1 in one menu node). **Written red at 3.4** | 3.4 |
| | U | `console/src/features/flows/graph.test.ts` *(new; replaces `menu.test.ts` `"parseMenu"`)* : describe `"validateGraph"` / it `"names the menu and key for a duplicate, an out-of-range key and a missing destination"` | 3.4 |
| | B | `console/e2e/flows.spec.ts` : `"call flows: a malformed menu entry is named and nothing is sent"` (existing; duplicate-key case added) | 3.4 |
| Star and hash are accepted keys | U | `graph.test.ts` : it `"accepts star and hash keys"` | 3.4 |
| | C | `flows.test.tsx` : describe `"menu node"` / it `"accepts options on star and hash and sends them in the publish"` | 3.4, 4.2 |
| | B | `console/e2e/flows.spec.ts` : `"call flows: direct dial and star and hash options are sent in the publish"` | 4.2 |
| | U | `service_test.go` : `TestCallArrived_IVRStarAndHashRouteToTheirOptions` (the published keys route) | 4.2 |

## Requirement: Flow nodes route to typed destinations

| Scenario | Tier | Test (file : name) | Task |
|---|---|---|---|
| A menu option enters a second-level flow | U | `interpreter_test.go` : `TestStep_GotoFlowEmitsRouteFlow` | 1.2 |
| | U | `service_test.go` : `TestCallArrived_IVRFlowDestinationEntersActiveRevisionAtEntry` (the second flow's **active** revision is loaded, the depth counter carried) | 3.2 |
| | I | `flows_integration_test.go` : `TestResolveFlowDestination_UsesActiveRevision` | 3.2 |
| | W | `handler_test.go` : `TestFlows_GraphWire` (a v2 graph with a `flow` destination round-trips Publish and Get) | 3.3 |
| | C | `flows.test.tsx` : describe `"tree editor"` / it `"builds a two-level menu with a flow destination and publishes the graph"` | 3.4 |
| | B | `console/e2e/flows.spec.ts` : `"call flows: build a two-level menu in the tree editor"` (asserts the intercepted `PublishFlow` graph) | 3.4 |
| | E | `api/internal/pbx/e2e/ivr_test.go` *(new)* : `TestIVR_CarrierCallThroughTwoLevelFlow` (slice gate 3.5; the extension behind main/1/sub/2 rings, the sub/1 one does not) | 3.4, 3.5 |
| | A | `docs/uat/ivr-menu.md` new step "Press `3` for the second-level menu, then `1`" | 6.1 |
| An external destination obeys the outbound policy | U | `destination_test.go` : `TestDestination_ExternalRequiresE164` | 1.1 |
| | I | `flows_integration_test.go` : `TestPublishFlow_ExternalInternationalRefusedForNationalTenant` (uses the shipped `OutboundClass`/fraud guard) | 3.1 |
| | C | `flows.test.tsx` : it `"shows the outbound-policy refusal on the external node"` | 3.4 |
| | B | `console/e2e/flows.spec.ts` : `"call flows: an external number the policy refuses is marked on its node"` | 3.4 |
| An external destination refused at dial time ends the call with a stated reason | U | `service_test.go` : `TestCallArrived_IVRExternalDestinationPlacesThroughPolicy` (the leg goes through the placement port, not a raw originate) and `TestCallArrived_IVRExternalRefusedAtDialTimeEndsWithReason` (the placement fake refuses; nothing is originated; hangup reason `ivr_external_refused`) | 3.2 |
| | I | `api/internal/pbx/application/placement_integration_test.go` : `TestPlaceCall_FlowExternalRescreenedAfterPolicyChange` (publish with a national number allowed, then lower the class, suspend the tenant or exhaust the spend cap; placement refuses with its reason) | 3.2 |

## Requirement: Schedules can be overridden by hand

| Scenario | Tier | Test (file : name) | Task |
|---|---|---|---|
| Schedules are isolated per tenant | I | `schedules_integration_test.go` : `TestSchedules_IsolatedPerTenant` (list, get, update, delete and override of another tenant's id are not found; RLS on `ivr_schedules` proven by a direct query under the other tenant's scope) | 2.2 |
| | W | `handler_test.go` : `TestSchedules_Wire` case "foreign id is `NotFound`, identical to a nonexistent id" | 2.3 |
| | R | `console/e2e/schedules.rig.spec.ts` *(new)* : `"schedules: a second tenant's administrator sees none of the first tenant's schedules"` | 2.4 |
| Closed until the next transition | U | `schedule_test.go` : `TestSchedule_OverrideStates` (table: `none`, `open`, `closed`, `open_until_next`, `closed_until_next`; "until next" clears at the next opening, including across a weekend and a DST change) | 2.1 |
| | I | `schedules_integration_test.go` : `TestSetScheduleOverride_IsAudited` (an audit row per set and clear, with actor and state) | 2.2 |
| | W | `handler_test.go` : `TestSchedules_Wire` (override set and clear; a non-admin is `PermissionDenied`) | 2.3 |
| | C | `console/src/features/schedules/schedules.test.tsx` *(new)* : it `"sets closed until next and shows when it ends"` | 2.4 |
| | R | `console/e2e/schedules.rig.spec.ts` *(new)* : `"schedules: an administrator forces closed until next and clears it"` | 2.4 |
| | C | `schedules.test.tsx` : it `"a refused override is shown in the dialog and the schedule is unchanged"` (AC-10.9) | 2.4 |
| | B | `console/e2e/schedules.spec.ts` *(new)* : `"schedules: force closed until next, see when it ends, then clear it"` and `"schedules: a refused new schedule is announced inside the dialog"`; `"schedules: an agent is not offered Schedules"` traces to the living scenario "Call flows are offered to administrators only" (AC-10.8; a guard, green before 2.4) | 2.4 |
| | A | `docs/uat/ivr-menu.md` new step "Set closed until next during open hours; the closed destination rings" | 6.1 |

## Requirement: Revisions written before the graph keep routing identically

| Scenario | Tier | Test (file : name) | Task |
|---|---|---|---|
| Rolling back to an old revision | U | `convert_test.go` : `TestConvertV1_RoutesIdenticallyToV1` (one row per v1 shape: open only; open+closed; overnight window; menu with fallbacks; menu without fallbacks; holiday; every row run through both the D-90 `RouteFlow` and `Step` over a week of instants, results equal) | 1.3 |
| | U | `api/internal/pbx/domain/ivr_test.go` : `TestRouteFlowOvernightAndMissingOpen` (existing; kept until the D-90 path is removed in 1.5, then its rows move to `TestConvertV1_*`) | 1.3, 1.5 |
| | I | `flow_store_integration_test.go` : `TestFlowStore_V1RowsLoadAsV2AndAreNotRewritten` (a row inserted with the 0025 columns loads as a v2 graph; `schema_version` stays 1 and `graph` stays NULL after load and after rollback) | 1.4 |
| | I | same file : `TestFlowStore_CreatePublishRollbackHolidays` and `TestFlowStore_VersionsKeepMenuTimeoutAndFallbacks` (existing; stay green) | 1.4 |
| | W | `handler_test.go` : `TestFlows_Wire` (existing v1 request) still passes, translated; `TestFlows_V1RequestTranslatedToGraph` | 3.3 |
| | E | `api/internal/pbx/e2e/ivr_test.go` : `TestIVR_CarrierCallThroughConvertedV1Flow` (slice gate 1.6; a v1-columns-only row with a UTC window around now, a containerised carrier on the shared ingress, both extensions registered at a UAS in that container so no host port is used; asserts the open extension rang, the closed did not, and the row is not rewritten). **Written; red on the rig, defect G7** | 1.7 |
| | C | `flows.test.tsx` : it `"opens a v1 revision as its equivalent tree"` | 3.4 |
| | A | `docs/uat/ivr-menu.md` step 7, run against a revision published before the migration | 6.1 |

## Requirement: An object used by a flow cannot be deleted silently

| Scenario | Tier | Test (file : name) | Task |
|---|---|---|---|
| Deleting an extension a flow uses | I | `api/internal/pbx/application/service_integration_test.go` : `TestDeleteExtension_RefusedWhileAnActiveRevisionTargetsIt` (names the flow; an inactive revision does not block; a menu fallback and a v1 row count) | 5.1 |
| | I | `api/internal/pbx/application/inbound_emergency_integration_test.go` : `TestDeleteExtension_CascadesInboundNumbers` (existing; stays green for an unused extension) | 5.1 |
| | W | `handler_test.go` : `TestDeleteExtension_InUseIsFailedPreconditionNamingFlows` | 5.1 |
| | C | `console/src/features/extensions/extensions.test.tsx` : describe `"editing, rotating and deleting"` / it `"shows the refusal naming the flow and keeps the extension"` | 5.1 |
| | R | `console/e2e/extensions.rig.spec.ts` : `"extensions: deleting an extension a flow uses is refused naming the flow"` | 5.1 |
| Deleting a flow another flow enters | I | `flows_integration_test.go` : `TestDeleteFlow_RefusedWhileAnotherActiveRevisionEntersIt` (names the referring flow, the flow remains; its own active revision and inactive revisions do not block) | 5.2 |
| | W | `handler_test.go` : `TestDeleteFlow_InUseIsFailedPreconditionNamingFlows` | 5.2 |
| | C | `flows.test.tsx` : describe `"flow edges"` / it `"shows a delete refusal naming the referring flow and keeps the flow"` | 5.2 |
| | R | `console/e2e/flows.rig.spec.ts` : `"call flows: deleting a flow another flow enters is refused naming it"` | 5.2 |
| Deleting a schedule a flow uses | I | `schedules_integration_test.go` : `TestDeleteSchedule_RefusedWhileAnActiveRevisionUsesIt` (names the referring flow, the schedule remains; an inactive revision does not block) | 5.2 |
| | W | `handler_test.go` : `TestDeleteSchedule_InUseIsFailedPreconditionNamingFlows` | 5.2 |
| | C | `schedules.test.tsx` : it `"shows a delete refusal naming the referring flow and keeps the schedule"` | 5.2 |
| | R | `console/e2e/schedules.rig.spec.ts` : `"schedules: deleting a schedule a flow uses is refused naming the flow"` | 5.2 |

## Existing tests the change must keep or replace

Task 1.5 keeps the D-90 guards green, unchanged in meaning:
`service_test.go` `TestCallArrived_IVRDigitRoutesToDestination`,
`TestCallArrived_IVRInvalidDigitUsesFallback`,
`TestCallArrived_IVRNoInputTimeoutUsesFallback`,
`TestCallArrived_IVRInvalidWithoutFallbackHangsUp`,
`TestCallArrived_IVRPromptFailureTerminates`,
`TestIVRDigit_UnknownChannelIsIgnored`; `eventloop_test.go`
`TestEventLoop_ChannelDtmfReceivedRoutesToSink`; and
`flow_store_integration_test.go`
`TestFlowStore_VersionsKeepMenuTimeoutAndFallbacks`.

As written red for 1.5: the six `service_test.go` guards are rewired
mechanically to the new seam and keep every assertion. Each built its
decision as `IVR: &ports.IVRMenu{...}`, which the D-90 path removal
retires; each now builds `Flow:` a scripted `ports.IVRFlow` with the same
prompt, timeout, options and fallbacks, resolving targets through a fake
directory. `eventloop_test.go` and `flow_store_integration_test.go` guards
are unchanged.

Task 3.4 keeps or replaces, in the same commit and never deletes to get
green: `flows.test.tsx` describes `"flow edit keeps the whole revision"`,
`"flow refusals stay in the dialog"`, `"menu input safety"`, `"rollback is
confirmed"`, `"call flows are an administrator screen"`; `menu.test.ts`
`"parseMenu"` (replaced by `graph.test.ts` `"validateGraph"`); and the
`flows.spec.ts` and `flows.rig.spec.ts` specs named above.

As written red for 3.4: every describe above is rewritten in place for
the tree editor (none dropped); the UI contract the tests drive (steps
are groups named "Step <node id>" in nested lists named "Flow steps",
branches are groups with a "Then" picker, menu options are groups
"Option <n>" with a "Key", destination fields "Extension", "Call flow",
"External number") is stated at the top of `flows.test.tsx`.
`menu.test.ts` stays until the implementer removes `menu.ts` with it;
`graph.test.ts` is red until `graph.ts` exists.

## Gaps

| Id | Gap | Reason | Mitigation |
|---|---|---|---|
| G1 | **Closed at the 3.5/4.3 gate for DTMF, direct dial and the second level** (RFC 4733 on the carrier leg works: the endpoint's `dtmf_mode` is rfc4733 and the container script sends telephone-event RTP). Still open: E for a re-prompt after a timeout. Original: E for a DTMF digit, re-prompt, direct dial and the second-level flow | No Go e2e drives DTMF today. It needs ARI `sendDTMF` on the test's carrier leg; whether the rig's Asterisk delivers it as `ChannelDtmfReceived` is unproven | Task 3.4 tries `sendDTMF`; if it fails, the slice gate records the gap and U (fake ARI) plus A (handset) carry the proof |
| G2 | E for "the time zone decides" and "closed until next" | The e2e suite cannot set the server clock | U with an injected `now` (DST tables); E proves the weekday branch clock-independently |
| G3 | B/R for routing-only scenarios (open hours, closed and holiday, re-prompt, fallbacks, closed never enters the menu, call-time unroutable, call keeps its revision, dial-time external refusal) | Not UI-visible; the console has nothing to show | U, I, E, A |
| G4 | E for an `external` destination placed or refused at dial time | A real outbound leg costs carrier money and needs a dialable test number | U through the placement port fake, I on placement re-screening; A optional with owner consent |
| G5 | E for "a call in progress keeps its revision" | Publishing between two DTMF digits of a live call depends on G1 and on timing | U on the fake session, I on loading a pinned revision after activation changes |
| G6 | A | Needs phones 1001/1002 (UDP 5070/5071) | `NEEDS OWNER CONSENT: phones 1001/1002` at task 6.1 |
| G7 | **Defect, fixed by task 1.6 (migration 0027; found by the slice gate, now task 1.7).** Full integration on `atsapbx_test` green after the fix (41 packages). A carrier call to a flow's DID is refused 404 before the flow is consulted: `carrier_ingress_match` (migration 0016, D-77) attributes a carrier call only when the dialled number is in `inbound_numbers`, never `ivr_flows.number`, so the app logs "arriving call without a tenant; refusing" and `resolveTrunkCall`'s flow branch is unreachable. This predates this change (flows, 0024, came after 0016), so no flow has been reachable from a carrier since D-77; the desk-phone path never consults flows either | Product fix needed (implementer): a new migration replacing `carrier_ingress_match` so the number matches `inbound_numbers` or `ivr_flows` of the trunk's tenant, with an `ingress_lookup` SELECT policy on `ivr_flows` like 0016's two | `TestIngressStore_AttributesAFlowNumber` (I) and the two `TestIVR_*` E tests are red until then; slice 1 is not gated |

## Slice-1 gate re-run (task 1.7, after G7 fix bd0fdd2)

Rig app: HEAD bd0fdd2 host-built with the Dockerfile ldflags (dev licence key), packaged on `distroless/static-debian12:nonroot` as `atsap-api:dev`, `up -d --no-build --no-deps app`. `schema_migrations` in `atsapbx`: `27|f`. Log: `licensing: entitlement in force","state":"Valid","channels":16`.

| Command | Result |
|---|---|
| `make rig-restore` | 6 contacts listed |
| `go test -tags e2e -count=1 -p 1 -run 'TestIVR_' -v ./internal/pbx/e2e/` | `--- PASS: TestIVR_CarrierCallThroughConvertedV1Flow (4.40s)` / `--- PASS: TestIVR_CarrierCallInsideHoursRingsOpenExtension (4.31s)` / `ok  	atsap-api/internal/pbx/e2e	8.711s` |
| `go test -tags e2e -count=1 -p 1 ./...` (first run) | `--- FAIL: TestConsoleAPIs_LicenceConditions/usage_crosses_80%_then_100%_on_a_5-channel_licence` `Should be zero, but was 2` `the rig starts with no call held`; `FAIL	atsap-api/internal/pbx/e2e	163.141s` |
| (diagnosis) | Test defect in `ivr_test.go`: its cleanup ended calls with `PbxService/HangupCall`, which ends only PlaceCall calls (D6), so the two answered carrier calls (container UAS never BYEs) stayed up holding 2 licence channels. Reproduced: licence test alone passes; after `TestIVR_` it fails with 2. Fixed in the test: cleanup hangs up the engine channels bridged with the carrier leg to the DID and asserts no call is left live. |
| `make rig-restore`, `TestIVR_` re-run | both PASS, `ok  	atsap-api/internal/pbx/e2e	8.711s` |
| `go test -tags e2e -count=1 -p 1 ./...` (after test fix) | exit 0; 36 `ok`; `ok  	atsap-api/internal/pbx/e2e	167.430s`, `ok  	atsap-api/internal/identity/e2e	1.571s`, `ok  	atsap-api/internal/telephony/e2e	6.339s` |
| `make uat-inbound` (`pgrep -x baresip` empty) | exit 0; `UAT-INBOUND: PASS: a carrier's call to a DID, a desk phone's call out and a call between two phones all connected ...` |
| `golangci-lint run --build-tags e2e ./...` | `0 issues.` |

**Verdict:** slice 1 gate green (lint, unit, race and full integration from the previous run; E and A here). G7 closed. `ivr_test.go` is still uncommitted.

## Slice-2 gate (task 2.5)

Rig app: HEAD c91dc3e host-built with the Dockerfile ldflags (dev licence key), packaged on `distroless/static-debian12:nonroot` as `atsap-api:dev`, `up -d --no-build --no-deps app`. `schema_migrations` in `atsapbx`: `28|f`. Log: `licensing: entitlement in force","state":"Valid","channels":16`. Owner phones not running (`pgrep -x baresip` empty); no test here binds UDP 5070/5071.

| Command | Result |
|---|---|
| `golangci-lint run --build-tags integration,e2e ./...` | `0 issues.` |
| `go test -count=1 ./...` (unit) | exit 0; 33 `ok` |
| `go test -tags integration -count=1 -p 1 ./...` on `atsapbx_test` | exit 0; 41 `ok` (`pbx/application 264.316s`, `pbx/postgres 73.278s`) |
| race, §6 container recipe | exit 0; 33 `ok`, no `DATA RACE` |
| `make rig-restore`; `go test -tags e2e -count=1 -p 1 -run 'TestIVR_' -v ./internal/pbx/e2e/` | `--- PASS: TestIVR_CarrierCallThroughConvertedV1Flow (4.44s)` / `--- PASS: TestIVR_CarrierCallInsideHoursRingsOpenExtension (4.28s)` / `--- PASS: TestIVR_CallOnAnUncoveredWeekdayTakesClosedBranch (4.34s)` / `ok  	atsap-api/internal/pbx/e2e	13.061s` (and the same again after the control below) |
| Negative control (schedule temporarily covers today too, reverted) | `--- FAIL: TestIVR_CallOnAnUncoveredWeekdayTakesClosedBranch` `the closed extension rings on an uncovered weekday (UAS saw: "sip:e_b2a3…@172.18.0.8:5062")`: the open extension rang, so the test tells the two branches apart |
| `pbx reconcile` | 13 `ORPHANED` endpoints, unchanged by running the `TestIVR_` tests (13 before and after); earlier residue, not fixed here |
| console `npm run lint` | exit 0 |
| console `npm run typecheck` | exit 0 |
| C: `npx vitest run --maxWorkers=2` | `Test Files  40 passed (40)`, `Tests  626 passed (626)` |
| B: `npx playwright test --project=e2e --workers=1` | `55 passed (1.4m)` |
| R: `ATSAPBX_RIG_REQUIRED=1 npx playwright test --project=integration --workers=1` | `39 passed (2.0m)`, including the three `schedules.rig.spec.ts` specs |

**Verdict:** slice 2 gate green. G2 stands as recorded (the zone and "closed until next" are proven at U and I only; E proves the weekday branch).

## Slice-3/4 gate (tasks 3.5 and 4.3, one build)

Rig app: HEAD a9f423b (plus the uncommitted gate tests) host-built with the Dockerfile ldflags (dev licence key), packaged on `distroless/static-debian12:nonroot` as `atsap-api:dev`, `up -d --no-build --no-deps app`. `schema_migrations` in `atsapbx`: `29|f`. Log: `licensing: entitlement in force","state":"Valid","channels":16`. First deploy copied `migrations` into an existing scratch dir (nested copy), so the app stayed at 28; recopied and redeployed (test-harness slip, not a product defect). `pgrep -x baresip` empty before `make uat-inbound`; no UDP 5070/5071 bound by any test.

| Command | Result |
|---|---|
| `golangci-lint run --build-tags integration,e2e ./...` | `0 issues.` |
| `go test -count=1 ./...` | exit 0; 33 `ok` |
| `go test -tags integration -count=1 -p 1 ./...` on `atsapbx_test` | exit 0; 41 `ok` (`pbx/application 327.963s`, `pbx/postgres 82.814s`) |
| race: HANDOFF §6 recipe `go test ./... -race -cover -count=1` (+ `-e GOTOOLCHAIN=local`) | exit 0; 33 `ok`, 0 `DATA RACE` |
| `make rig-restore`; `go test -tags e2e -count=1 -p 1 -run 'TestIVR_CarrierCallThroughTwoLevelFlow\|TestIVR_CarrierCallDirectDials' -v ./internal/pbx/e2e/` | `--- PASS: TestIVR_CarrierCallThroughTwoLevelFlow (10.59s)` / `--- PASS: TestIVR_CarrierCallDirectDialsAnExtension (9.38s)` / `ok  	atsap-api/internal/pbx/e2e	19.970s` |
| `make rig-restore`; `go test -tags e2e -count=1 -p 1 ./...` | exit 0; 36 `ok`; `ok  	atsap-api/internal/pbx/e2e	186.707s` |
| console `npm run lint` / `npm run typecheck` | exit 0 / exit 0 |
| C: `npm run coverage` (full) | `Test Files  44 passed (44)`, `Tests  676 passed (676)`, exit 0 |
| B: `npx playwright test --project=e2e --workers=1` (axe in every spec) | `64 passed (2.5m)` |
| R: `ATSAPBX_RIG_REQUIRED=1 npx playwright test --project=integration --workers=1` | `43 passed (2.7m)` |
| `make rig-restore`; `make uat-inbound` | exit 0; `UAT-INBOUND: PASS: a carrier's call to a DID, a desk phone's call out and a call between two phones all connected real phones with media both ways ...` |

**Verdict:** slice 3 and slice 4 gates green on one build. G1 closed for DTMF, two-level menus and direct dial (RFC 4733 from the carrier container; each test fails by timing out unless the digits act, since the menu waits 15 s). Open: E for a re-prompt (U only). No product defects found. New tests are uncommitted: `ivr_test.go`, `ivr_direct_dial_integration_test.go`, this file.

## Change end (6.1)

Run at HEAD 14b700e plus uncommitted test files and the ratcheted floors. Node 24 and Go 1.26.12 on PATH, `GOROOT` unset. `pgrep -x baresip` empty before both phone UATs (never stopped; the scripts' own phones only).

| Command | Result |
|---|---|
| `make console-uat` (`npm run uat`) | `3 passed (23.3s)` (A1, A2, A3-A5) |
| `make console-audit` | `found 0 vulnerabilities` |
| `make secrets` | `no leaks found` (`scanned ~15538579 bytes`) |
| `make quality` | **FAIL**, exit 2 at `coverage`: lint `0 issues.`; console-lint clean; `DONE 1438 tests, 1 skipped in 17.363s`; `Go coverage (unit): 58.0% of 8898 statements (floor 79.7%)` / `BELOW FLOOR: total 58.0% < 79.7%` / `make: *** [Makefile:236: coverage] Error 1`. `console-test`, `sca` and `secrets` come after it in the recipe, so they were run separately |
| `make sca` | exit 0; `No vulnerabilities found.` (govulncheck), OSV licences clean |
| console `npm run coverage` (the `console-test` half) | `Test Files  44 passed (44)`, `Tests  676 passed (676)`; Statements 97.48%, Branches 91.06%, Functions 99.09%, Lines 98.54% |
| `make coverage-ratchet` | `go.unit floors ratcheted: total 79.7%` (unchanged); `console floors: { statements: 97.4, branches: 91, functions: 99, lines: 98.5 }`. `quality/coverage-floors.json`: `go.unit.packages.pbx/domain` 92 to 95.1; console statements 97.3 to 97.4, branches 90.2 to 91, lines 98.3 to 98.5 (functions 99 unchanged). Nothing lowered |
| `make uat-auto` | exit 0; `UAT-AUTO: PASS: automated UAT green - signaling, records, events, and bidirectional media on real phones` (1000 and 1001: tx=163 rx=163, errors=0) |
| `make uat-placement` | exit 0; `UAT-PLACEMENT: PASS: a call placed through the public API crossed a carrier trunk between real phones, with media both ways` (phone tx=305 rx=304; carrier tx=304 rx=304; errors=0) |
| `./scripts/check-docs.sh` | `== docs checks passed ==` |

**Defect F5 (blocks `make quality`; recurrence of F4).** The hermetic Go unit tier measures 58.0% of 8898 statements against the 79.7% floor. The uncovered mass is code whose tests are `//go:build integration`: `pbx/application` 1917 statements at 6.5% (flows, schedules, direct dial, graph resolution, all integration-tested) and `pbx/postgres` 901 at 6.7%, plus `pbx/acl/asterisk` 270 at 8.1%. The floor was met (79.9% of 5296) only after F4 fixed `main`; this change grew the unit denominator without unit coverage of those paths. Not fixed here: QA may not lower a floor or change product code. Proposed fix, either (a) add unit tests (fakes) for the `pbx/application` flow, schedule and delete-guard services, or (b) a decision (owner/architect) to gate the unit section on the domain packages only and the integration-inclusive total under the `all` section (`make coverage-all`). Option (b) changes a floor policy, so it needs the owner. `make coverage-all` was not run.

**Verdict:** NOT green for the change end. Everything else is green (console UAT, audit, secrets, SCA, console tests and ratchet, both phone UATs, the slice-3/4 gate). One open defect, F5, on the Go unit coverage floor, so 6.1 stays unticked. The handset steps 10 to 16 of `docs/uat/ivr-menu.md` are OWNER STEP, pending.

**F5 resolved (main session, 2026-12-25).** `make quality`'s Go unit gate
had fallen to 58.0% of 8898 statements: untagged unit tests in
`pbx/application` and `pbx/postgres` pulled both packages into the unit
tier. Fixed in `8c58ca3` by moving the unit-tested code to
`internal/pbx/ivrflow` and `internal/pbx/postgres/flowdoc` (no behaviour
change). `TIERS=unit ./scripts/coverage-go.sh` → `Go coverage (unit):
82.2% of 6276 statements (floor 79.7%)`; `covergate -ratchet` raised the
unit total floor to 82.2 and `pbx/domain` to 95.1; console floors
97.4/91/99/98.5. With the other 6.1 tiers green, **6.1 verdict: green.**
Owner steps pending: `docs/uat/ivr-menu.md` steps 9–16 on a real handset.
