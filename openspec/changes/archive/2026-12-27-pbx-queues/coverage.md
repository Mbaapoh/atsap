# Coverage: pbx-queues

This is the test plan written at propose time (D-93, `docs/TESTING.md`
§8). Every `#### Scenario` in this change's delta specs is mapped below:
`specs/pbx-core/queues/spec.md` (new) and
`specs/pbx-core/call-flows/spec.md` (modified). Each row names the tiers
that prove the scenario and the test each tier will contain. Tests are
written red before the task that makes them pass. The test name is the
contract, and the file is where it lives. *(new)* marks a file that does
not exist today.

**Tiers**

| Tier | What runs, and how |
|---|---|
| U | Go unit (`mise exec -- make test`), or console vitest on a pure function |
| I | Go integration, `//go:build integration`, **only on `atsapbx_test`**: `cd api && DATABASE_URL=…/atsapbx_test ENGINE_DATABASE_URL=…/atsapbx_test go test -tags integration -p 1 ./...` |
| W | wire: the Connect handler over `httptest` (`api/internal/pbx/rpc/handler_test.go`, new `queues_handler_test.go`) |
| E | Go e2e, `//go:build e2e`, on the rig after `mise exec -- make rig-restore`; `api/internal/pbx/e2e/queues_test.go` *(new)* |
| C | console component (vitest + Testing Library + MSW) |
| B | Playwright `e2e` project, mocked transport (`console/e2e/*.spec.ts`); imports `test` from `./support/test` (axe, D-103) |
| R | Playwright `integration` project on the real API (`console/e2e/*.rig.spec.ts`); same import rule |
| A | UAT in `docs/uat/queues.md` *(new, task 6.1)* with handsets. Phones 1001/1002 need the owner's consent and are restarted afterwards |

**Test-name conventions for new Go tests**

| File (`api/internal/pbx/domain/`) | Test names |
|---|---|
| `agent_state_test.go` | `TestAgentState_*` (D1) |
| `queue_strategy_test.go` | `TestSelectCandidates_*`, `TestEligible_*` |
| `queue_dispatch_test.go` | `TestPlanDispatch_*` |
| `queue_entry_test.go` | `TestNextEntryState_*` |
| `queue_wait_test.go` | `TestEstimateWait_*`, `TestDueAnnouncements_*`, `TestJoinAllowed_*` |
| `queue_config_test.go` | `TestQueueConfig_*` |
| `queue_snapshot_test.go` | `TestBuildQueueSnapshot_*` |

On the telephony side, queue media is tested in
`api/internal/telephony/application/queue_media_test.go` *(new)* as
`TestQueueMedia_*`, over the fake ARI.

**Unit-test placement (F5 rule).** Untagged unit tests MUST NOT live in
`pbx/application` or `pbx/postgres`: those packages hold only
`//go:build integration` tests. Pure logic is in `pbx/domain` (all
`Test*` in the table above) or `pbx/ivrflow` (`TestIVRFlow_*`). Where a
row below says U, the file is in `domain`, `ivrflow` or
`telephony/application`, never `pbx/application` or `pbx/postgres`.
Migrations are 0032 (agents), 0033 (queues), 0034 (entries, hops) and
0035 (events), renumbered from 0030-0033 on 2026-12-26.

**Console B and R specs** (`agent.spec.ts`, `queues.spec.ts`,
`agent.rig.spec.ts`, `queues.rig.spec.ts`) import `test` and `expect` from
`console/e2e/support/test.ts`, so axe runs on every page they open.

**Scenario count: 74.**

| Spec | Requirements | Scenarios |
|---|---|---|
| queues | 12 | 54 |
| call-flows: new or changed | 3 | 4 |
| call-flows: unchanged inside the modified requirements | 3 | 16 |

The 16 unchanged scenarios are already proven by the archived
`pbx-ivr-flow-graph` tests. They are listed at the end as regression
rows that must stay green. Every scenario has at least one automated
tier. Every UI-visible scenario has a C row and a B or R row.

## Requirement: An agent logs in at an owned extension and sets their state

| Scenario | Tier | Test (file : name) | Task |
|---|---|---|---|
| Logging in makes the agent ready | U | `agent_state_test.go` : `TestAgentState_LoginGoesReadyAndResetsCounters` (row: tenant `login_state = not_ready` → `NotReady(login)`) | 1.1 |
| | I | `api/internal/pbx/application/agents_integration_test.go` *(new)* : `TestLoginAgent_OwnedRegisteredExtensionIsReady` (state row, `extension_id`, `logged_in_at`; from 3.2 an `AGENT_LOGIN` row in `queue_events`) | 1.3, 3.2 |
| | W | `queues_handler_test.go` : `TestLoginAgent_Wire` (returns `Agent` with `extension_number`, no endpoint field) | 1.5 |
| | E | `queues_test.go` : `TestAgents_LoginReadyNotReadyLogoutOverAPI` (1001 registered) | 1.7 |
| A person in no queue cannot log in | U | `TestAgentState_LoginRefusedWithoutMembership` | 1.1 |
| | W | `TestLoginAgent_NotInAnyQueueIsFailedPrecondition` | 1.5 |
| An extension with no phone connected is refused | I | `TestLoginAgent_UnregisteredExtensionRefusedNamingIt` | 1.3 |
| | C | `console/src/features/agent/agent.test.tsx` *(new)* : it `"shows 'Extension 1001 has no phone connected' and stays logged out"` | 1.6 |
| | B | `agent.spec.ts` : `"agent: login refused for an unregistered extension is shown"` | 1.6 |
| One extension serves one logged-in agent | I | `api/internal/pbx/postgres/agent_store_integration_test.go` *(new)* : `TestAgentStore_ExtensionUniqueAmongLoggedInAgents` | 1.2 |
| | W | `TestLoginAgent_ExtensionInUseIsAlreadyExistsWithName` | 1.5 |
| Not ready needs a reason from the list | U | `TestAgentState_NotReadyRequiresSelectableReason` (unknown, disabled, system) | 1.1 |
| | W | `TestSetAgentState_UnknownReasonIsInvalidArgument` | 1.5 |
| | C | `agent.test.tsx` : it `"offers only enabled tenant reasons"` | 1.6 |
| Ready is refused during a call | U | `TestAgentState_RefusedPairs` (table includes `Busy`+`SetReady`, `Reserved`+`SetReady`, `LoggedOut`+anything but `Login`) | 1.1 |
| | W | `TestSetAgentState_ReadyWhileBusyIsFailedPrecondition` | 1.5 |
| Logout during a call is pending | U | `TestAgentState_LogoutWhileBusyIsPendingThenAppliedAfterWork` (wrap-up 0 → `LoggedOut`; wrap-up 15 → after `WrapUpExpired`) | 1.1 |
| | C | `agent.test.tsx` : it `"shows the pending badge 'Logged out after this call'"` | 1.6 |
| | B | `agent.spec.ts` : `"agent: logout during a call shows the pending badge"` | 1.6 |
| | E | `queues_test.go` : `TestQueues_LogoutDuringQueueCallIsPendingAndCallContinues` | 3.7 |
| Wrap-up follows a queue call and can be finished early | U | `TestAgentState_WorkEndedEntersWrapUpThenReady`, `TestAgentState_FinishWrapUpEarly` | 1.1 |
| | I | `api/internal/pbx/application/agent_sweeper_integration_test.go` *(new)* : `TestSweep_WrapUpExpiresToReady` | 1.4 |
| | C | `agent.test.tsx` : it `"counts wrap-up down and Finish makes the agent ready"` | 1.6 |
| | B | `console/e2e/agent.spec.ts` *(new)* : `"agent: log in, not ready Lunch, ready, finish wrap-up"` | 1.6 |
| | R | `console/e2e/agent.rig.spec.ts` *(new)* : `"agent: logs in at an owned extension and changes state on the real API"` | 1.6 |
| A device that stays offline makes the agent not ready | U | `TestAgentState_DeviceUnregisteredAfterGraceIsNotReadyOffline`, `TestAgentState_DeviceRegisteredDoesNotRestoreReady` | 1.1 |
| | I | `TestSweep_OfflineGraceSetsNotReadyOffline` (registration read faked at the port) | 1.4 |
| | E | `queues_test.go` : `TestAgents_UnregisteredSixtySecondsIsNotReadyOffline` (a test extension registered at a Go UAS on port 5092; the owner's phones are not touched) | 1.7, done |

## Requirement: Missed offers pause an agent

| Scenario | Tier | Test (file : name) | Task |
|---|---|---|---|
| Two missed offers pause the agent | U | `TestAgentState_AutopauseAfterTwoMisses` (0 = off; answered offer resets) | 1.1 |
| | I | `api/internal/pbx/application/queue_outcome_integration_test.go` *(new)* : `TestMissed_SecondMissSetsNotReadyMissed` | 3.4 |
| | E | `TestQueues_TwoMissesPauseAgentAndCallGoesToOther` | 3.7 |
| | C | `agent.test.tsx` : it `"shows 'You missed 2 calls and were set to Not ready'"` | 1.6 |
| | B | `agent.spec.ts` : `"agent: the autopause toast appears after two missed calls"` | 1.6 |
| A cancelled offer is not a miss | U | `TestAgentState_OfferCancelledReturnsReadyWithoutCounting` | 1.1 |
| | E | `TestQueues_RingAllSiblingStopsWithoutMiss` (shared with ring-all) | 3.7 |

## Requirement: An agent is reserved by at most one offer at a time

| Scenario | Tier | Test (file : name) | Task |
|---|---|---|---|
| Two offers race for one agent | I | `agent_store_integration_test.go` : `TestAgentStore_ConcurrentReserveExactlyOneWins` (two goroutines, `-race`) | 1.2 |
| | I | `api/internal/pbx/application/dispatcher_integration_test.go` *(new)* : `TestDispatcher_ZeroRowsTriesNextCandidate` | 3.5 |
| An orphaned reservation is released | I | `agent_sweeper_integration_test.go` : `TestSweep_ExpiredReservationReturnsReady`; `TestSweep_ExpiredQueueReservationReturnsEntryToWaiting` (from 3.6, with `RESERVATION_EXPIRED` row) | 1.4, 3.6 |

## Requirement: Agent state is permissioned and tenant-isolated

| Scenario | Tier | Test (file : name) | Task |
|---|---|---|---|
| An agent cannot change another agent | W | `TestSetAgentState_OtherPrincipalByAgentIsPermissionDenied` | 1.5 |
| | I | `agents_integration_test.go` : `TestApply_AgentRoleCannotTargetAnotherPrincipal` | 1.3 |
| An administrator forces an agent not ready | I | `TestApply_AdminForceNotReadyWhileBusyIsPendingAndAudited` | 1.3 |
| | W | `TestSetAgentState_ReadyBySupervisorOrAdminIsPermissionDenied` | 1.5 |
| Another tenant's agent is not found | I | `agent_store_integration_test.go` : `TestAgentStore_RLSHidesAndProtectsOtherTenant` (read, reserve, update) | 1.2 |
| | I | `agent_store_integration_test.go` : `TestAgentStore_CompositeFKRefusesOtherTenantPrincipalAndExtension`; `TestMigration0032_PrincipalsTenantIDUniqueIsIdempotent` (OQ-3, D-104) | 1.2 |
| | W | `TestLogoutAgent_OtherTenantPrincipalIsNotFound` | 1.5 |

## Requirement: A tenant administrator configures queues through the public API

| Scenario | Tier | Test (file : name) | Task |
|---|---|---|---|
| A queue without an overflow destination is refused | U | `queue_config_test.go` : `TestQueueConfig_OverflowRequired` | 2.1 |
| | W | `TestCreateQueue_NoOverflowIsInvalidArgumentWithText` | 2.5 |
| A value outside its range is refused | U | `TestQueueConfig_RangesTable` (every bounded column from design D3, both edges) | 2.1 |
| | W | `TestCreateQueue_AnnounceEvery20sNamesFieldAndRange` | 2.5 |
| | C | `console/src/features/queues/queues.test.tsx` *(new)* : it `"shows the range error on the announcement field"` | 2.6 |
| | B | `console/e2e/queues.spec.ts` *(new)* : `"queues: a range error is shown on the announcement field"` | 2.6 |
| A queue cannot overflow to itself | U | `TestQueueConfig_OverflowCycleRefused` (self; A→B→A; chain of 6) | 2.1 |
| | I | `api/internal/pbx/application/queues_integration_test.go` *(new)* : `TestUpdateQueue_OverflowCycleAcrossQueuesRefusedNothingSaved` | 2.3 |
| | W | `TestUpdateQueue_SelfOverflowIsFailedPrecondition` | 2.5 |
| Concurrent edits are detected | I | `api/internal/pbx/postgres/queue_store_integration_test.go` *(new)* : `TestQueueStore_StaleEtagAborted` | 2.2 |
| | W | `TestUpdateQueue_StaleEtagIsAborted` | 2.5 |
| A queue with waiting callers cannot be deleted | I | `queues_integration_test.go` : `TestDeleteQueue_LiveEntriesRefusedWithCount` (entry rows inserted from 3.2; until then the test is skipped with the reason, and turns green in 3.2) | 2.4, 3.2 |
| | W | `TestDeleteQueue_WaitingCallersIsFailedPrecondition` | 2.5 |
| Adding a member creates their agent profile | I | `TestAddQueueMember_CreatesLoggedOutAgentAndSeedsReasons` | 2.3 |
| | W | `TestAddQueueMember_Wire` | 2.5 |
| A member without an extension is refused | I | `TestAddQueueMember_NoOwnedExtensionRefusedNamingPerson` | 2.3 |
| | C | `queues.test.tsx` : it `"shows 'Ana has no extension' in the member dialog"` | 2.6 |
| | B | `queues.spec.ts` : `"queues: a member without an extension is refused in the dialog"` | 2.6 |
| Queues are isolated per tenant | I | `queue_store_integration_test.go` : `TestQueueStore_RLSIsolatesTenants` (list, get, update, delete, members) | 2.2 |
| | W | `TestGetQueue_OtherTenantIsNotFound` | 2.5 |
| Login, wake-up and logout follow queue memberships | I | `queues_integration_test.go` : `TestQueueMemberships_DriveLoginWakeAndSweep` (no membership: "not in any queue"; `acd_wake` names each member queue; removed from the last queue: logged out by the sweeper) | 2.3 |
| An agent sees their member queues | I | `queues_integration_test.go` : `TestGetMyAgent_ListsMemberQueuesByName` (by name; disabled membership shown; waiting 0 until 3.2) | 2.5 |
| | W | `queues_handler_test.go` : `TestGetMyAgent_ListsMemberQueuesOnTheWire` (`GetMyAgentResponse.queues`, field 2) | 2.5 |

## Requirement: A waiting caller hears music and is offered to agents by the queue's strategy

| Scenario | Tier | Test (file : name) | Task |
|---|---|---|---|
| Longest idle rings the agent idle longest | U | `queue_strategy_test.go` : `TestSelectCandidates_LongestIdle` (never-since-login first, then `state_since`) | 3.1 |
| | E | `TestQueues_LongestIdleDistributesToLongerIdleAgentFirst` (two agents, three calls) | 3.7 |
| | A | `docs/uat/queues.md` step 5 (OWNER STEP) | 6.1 |
| Ring all rings every eligible agent and the first answer wins | U | `TestSelectCandidates_RingAllEveryEligibleUpTo32` | 3.1 |
| | U | `queue_media_test.go` : `TestQueueMedia_ConnectMovesCallerToMainBridgeAndStopsSiblings` | 3.3 |
| | I | `queue_outcome_integration_test.go` : `TestAnswered_FirstWinsSecondRejectedSiblingsReady` | 3.4 |
| | E | `TestQueues_RingAllSiblingStopsWithoutMiss` | 3.7 |
| | A | `docs/uat/queues.md` step 6 (OWNER STEP) | 6.1 |
| Round robin continues after the last agent offered | U | `TestSelectCandidates_RoundRobinContinuesAndWraps` | 3.1 |
| | I | `dispatcher_integration_test.go` : `TestDispatcher_RoundRobinPersistsLastPosition` | 3.5 |
| Linear always tries the first position first | U | `TestSelectCandidates_LinearLowestPositionFirst` | 3.1 |
| Fewest calls prefers the agent with fewest calls since login | U | `TestSelectCandidates_FewestCallsTieGoesToLongestIdle` | 3.1 |
| Random order is reproducible from its seed | U | `TestSelectCandidates_RandomDeterministicForSeed`; `TestPlanDispatch_RecordsSeedOnOffer` | 3.1 |
| A higher penalty tier is used only when the lower one has nobody eligible | U | `TestSelectCandidates_PenaltyTiersEveryStrategy` (3 members in 2 tiers, all six strategies) | 3.1 |
| A higher-priority caller is offered first | U | `queue_dispatch_test.go` : `TestPlanDispatch_PriorityThenAge` | 3.1 |
| An agent already on a call is not offered | U | `TestEligible_ExcludesInUseCampaignPendingHigherWeightUnregistered` | 3.1 |
| | I | `TestDispatcher_SkipsAgentWhoseExtensionIsInALiveCall` (`LiveCalls` fake) | 3.5 |
| A caller who hangs up while an agent rings is recorded as abandoned | U | `queue_entry_test.go` : `TestNextEntryState_AllRows` (row `offered` + caller hangs up) | 3.1 |
| | U | `TestQueueMedia_CallerGoneCancelsOfferLegsAndReportsCallerLeft` | 3.3 |
| | I | `TestCallerLeft_AbandonsEntryCancelsOfferAgentReadyNotMissed` | 3.4 |
| | E | `TestQueues_CallerHangsUpWhileRingingIsAbandoned` | 3.7 |
| An agent who answers after the caller left is released | U | `TestQueueMedia_AnsweredRejectOrDeadlineHangsAgentLeg` | 3.3 |
| | I | `TestAnswered_NoOfferedEntryReturnsRejectAgentReady` | 3.4 |

The "hears music" part of this requirement is also covered by
`TestQueueMedia_HoldAnswersPlaysJoinPromptThenBridgeMOH` (U, task 3.3)
and by `TestQueues_CallerHearsMOHInHoldingBridge` (E, task 3.7, which
checks the bridge and its MOH state over ARI).

## Requirement: A waiting caller hears their position and, when it can be estimated, the expected wait

| Scenario | Tier | Test (file : name) | Task |
|---|---|---|---|
| The first announcement comes after the configured delay | U | `queue_wait_test.go` : `TestDueAnnouncements_FirstAt15ThenEvery60WithSpacing` | 4.1 |
| | U | `TestQueueMedia_AnnounceStopsMOHPlaysRestartsMOH`; `TestQueueMedia_AnnounceFailureRestartsMOHReturnsNil` | 4.2 |
| | E | `TestQueues_PositionAnnouncementPlaysOnCallerChannel` (ARI playback observed) | 4.4 |
| | A | `docs/uat/queues.md` step 7: a caller hears "caller number 1" (OWNER STEP) | 6.1 |
| An unknown expected wait is not spoken | U | `TestEstimateWait_UnknownBelowFiveSamplesOrNoStaff`; `TestDueAnnouncements_EwtOnlyModeUnknownSaysContinueToHold` | 4.1 |
| The expected wait follows the recent handling time | U | `TestEstimateWait_P3Aht120Staffed2IsThreeMinutes`; `TestDueAnnouncements_RoundingTexts` | 4.1 |
| | I | `api/internal/pbx/application/announcements_integration_test.go` *(new)* : `TestAhtSamples_LastTwentyInSixtyMinutesFromEntries` | 4.3 |

## Requirement: No caller waits in a queue without a defined end

| Scenario | Tier | Test (file : name) | Task |
|---|---|---|---|
| The maximum wait sends the caller to the overflow destination | U | `TestNextEntryState_OrderTable` (max wait beats leave-empty; an `offered` entry is not overflowed mid-ring) | 4.1 |
| | U | `TestQueueMedia_LeaveContinuesAsResolution` (destination, flow, refused) | 4.2 |
| | I | `api/internal/pbx/application/overflow_integration_test.go` *(new)* : `TestTick_MaxWaitOverflowsWithEvent` | 4.3 |
| | E | `TestQueues_MaxWaitThirtySecondsReachesOverflowExtension` | 4.4 |
| | A | `docs/uat/queues.md` step 8 (OWNER STEP) | 6.1 |
| A queue with nobody logged in refuses to hold the caller | U | `TestJoinAllowed_JoinWhenTable` (`always`, `staffed`, `ready`) | 4.1 |
| | I | `TestJoin_EmptyGoesToNoAgentsElseOverflowWithJoinEmpty` | 4.3 |
| Every agent logging out moves waiting callers after the grace period | I | `TestTick_LeaveEmptyAfterGrace` | 4.3 |
| | E | `TestQueues_AllAgentsLogOutCallerReachesNoAgentsAfterGrace` | 4.4 |
| A full queue with no full destination gives busy | U | `TestJoinAllowed_FullBeatsJoinEmpty`; `TestQueueMedia_RefuseBeforeAnswer486AfterAnswerBusyThenHangup` | 4.1, 4.2 |
| | I | `TestJoin_FullWithoutDestinationRefusedWithFullEvent` | 4.3 |
| | E | `TestQueues_MaxWaitingOneSecondCallGets486AtCarrier` | 4.4 |
| A loop of queue destinations is cut | I | `TestJoin_FiveHopsRefusedQueueLoop` | 4.3 |

## Requirement: Queue dispatch survives instance loss without double offers

| Scenario | Tier | Test (file : name) | Task |
|---|---|---|---|
| Only one dispatcher holds a queue | I | `dispatcher_integration_test.go` : `TestDispatcher_OneLockHolderAndTakeoverAfterConnectionKilled` (`pg_terminate_backend`; takeover under 30 s); `TestDispatcher_NotifyDeliveredOnlyAfterCommit` | 3.5 |
| Entries of calls that ended during a restart are closed | I | `api/internal/pbx/application/recovery_integration_test.go` *(new)* : `TestRecovery_EntriesWithoutLiveCallCloseLostAgentsReleased` | 3.6 |
| | E | `TestQueues_AppRestartClosesEntriesLostNoAcdoChannelLeft` | 3.7 |
| A database outage does not drop waiting callers | I | `TestDispatcher_LostConnectionStopsWritingUntilReacquired` | 3.5 |
| | E | `TestQueues_PostgresStoppedTwentySecondsKeepsMOHThenOffers` | 3.7 |

## Requirement: Queue and agent activity is recorded append-only

| Scenario | Tier | Test (file : name) | Task |
|---|---|---|---|
| A connected call leaves its trail | I | `api/internal/pbx/application/queue_outcome_integration_test.go` : `TestQueueEvents_ConnectedCallTrailWithWaitAndTalk` (the trail is written by join and the outcomes, so it is proven through them) | 3.4 |
| | E | asserted inside `TestQueues_LongestIdleDistributesToLongerIdleAgentFirst` | 3.7 |
| Recorded events cannot be changed | I | `TestQueueEvents_UpdateAndDeleteRefusedForAppRole`; `TestQueueEvents_PartitionsTwoMonthsAheadAndDefault` | 3.2 |

## Requirement: Queue status is readable by permitted roles

| Scenario | Tier | Test (file : name) | Task |
|---|---|---|---|
| A supervisor reads a queue's status | U | `queue_snapshot_test.go` : `TestBuildQueueSnapshot_CountsPositionsWaits` | 5.1 |
| | I | `api/internal/pbx/application/queue_live_integration_test.go` *(new)* : `TestGetQueueLive_SnapshotUnderRLS` | 5.1 |
| | W | `TestGetQueueLive_NoEngineIdentifiers` | 5.1 |
| | C | `queues.test.tsx` : it `"shows waiting, positions, agent states and 'updated N s ago'"`; `"re-reads every 5 s while the page is visible"`; `"stops while the tab is hidden and reads again when it is shown"`; `"stops when the screen is left"`; `"is not offered to an agent: no panel, no error and no request"`; loading, empty, error and failed re-read (describe `"queue status panel"`) | 5.2 |
| | B | `console/e2e/queues.spec.ts` : `"queues: the status panel shows waiting callers and agent states and re-reads every 5 s"` (with a mid-test axe scan); `"queues: a failed status read is reported in plain words, never the server's text"`; `"queues: an agent is not offered the status panel and it is never read"` | 5.2 |
| | R | `console/e2e/queues.rig.spec.ts` : `"queues: status panel shows a waiting caller on the rig"` (the panel agrees with the API's snapshot with nobody waiting; then a real carrier call, `console/e2e/support/carrier.ts`, goes through a published flow into the queue whose only agent is Not ready, and the panel shows 1 waiting, the caller in the details and the agent as "Not ready: Lunch"; call, container and fixtures removed after) | 5.2, 5.3 |
| An agent cannot read queue status | W | `TestGetQueueLive_AgentRoleIsPermissionDenied` | 5.1 |

## Requirement: Queues and agent state are managed in the console by role

| Scenario | Tier | Test (file : name) | Task |
|---|---|---|---|
| An administrator builds a queue in the console | C | `queues.test.tsx` : it `"creates a queue with two members and an overflow"`; `console/src/features/flows/flows.test.tsx` : it `"offers Queue in the destination picker with priority"` | 2.6 |
| | B | `console/e2e/queues.spec.ts` *(new)* : `"queues: create a queue, add members, route a menu option to it"` | 2.6 |
| | R | `queues.rig.spec.ts` : `"queues: an administrator creates a queue and publishes a flow option to it"` | 2.6 |
| A refused queue save stays in the dialog | C | `queues.test.tsx` : it `"keeps the dialog and input on a self-overflow refusal"` | 2.6 |
| | B | `queues.spec.ts` : `"queues: a refused save stays in the dialog"` | 2.6 |
| An agent changes state from the Agent page | C | `agent.test.tsx` (rows above) | 1.6 |
| | B | `agent.spec.ts` : `"agent: log in, not ready Lunch, ready, finish wrap-up"` | 1.6 |
| | R | `agent.rig.spec.ts` (row above) | 1.6 |
| Queue configuration is not offered to agents | C | `console/src/app/routes.test.tsx` : it `"hides /queues for an agent and shows /agent"` | 2.6 |
| | B | `queues.spec.ts` : `"queues: an agent sees the Agent page and no Queues entry"` | 2.6 |

## Requirement (modified): Flow nodes route to typed destinations

| Scenario | Tier | Test (file : name) | Task |
|---|---|---|---|
| A menu option enters a queue | U | `api/internal/pbx/domain/destination_test.go` : `TestDestination_QueueRefParsesIdAndPriority` (bad UUID, priority 10 refused) | 2.1 |
| | U | `api/internal/pbx/ivrflow/ivr_flow_test.go` : `TestIVRFlow_ResolveQueueJoinsAndReturnsQueueBranch` (pure logic stays in `pbx/ivrflow`, F5) | 3.4 |
| | U | `api/internal/telephony/application/service_test.go` : `TestCallArrived_IVRQueueResolutionHoldsCaller` | 3.3 |
| | E | `TestQueues_CarrierCallThroughFlowOptionJoinsQueueWithPriority` | 3.7 |
| | A | `docs/uat/queues.md` step 4 (OWNER STEP) | 6.1 |

## Requirement (modified): Menu revisions are validated before publish

| Scenario | Tier | Test (file : name) | Task |
|---|---|---|---|
| A reserved destination kind is refused (now `ring_group`) | U | `destination_test.go` : `TestDestination_ReservedAndUnknownKindsAreRefused` (updated: `queue` leaves the reserved table; `ring_group` is the example) | 2.4 |
| | I | `flows_integration_test.go` : the existing reserved-kind publish test switched to `ring_group` | 2.4 |
| A missing or disabled queue is refused | I | `flows_integration_test.go` : `TestPublishFlow_QueueMissingDisabledOrForeignRefusedNamingNode` | 2.4 |
| | W | `handler_test.go` : `TestPublishFlow_DisabledQueueIsInvalidArgumentNamingNode` | 2.5 |
| | C | `flows.test.tsx` : it `"shows the queue refusal on the node"` | 2.6 |
| | B | `console/e2e/flows.spec.ts` : `"flows: a disabled queue refusal is shown on the node"` (extends the existing spec) | 2.6 |

## Requirement (modified): An object used by a flow cannot be deleted silently

| Scenario | Tier | Test (file : name) | Task |
|---|---|---|---|
| Deleting a queue a flow uses | I | `queues_integration_test.go` : `TestDeleteQueue_UsedByActiveRevisionRefusedNamingFlow` | 2.4 |
| | W | `TestDeleteQueue_InUseIsFailedPreconditionWithFlowNames` | 2.5 |
| | C | `queues.test.tsx` : it `"shows 'Used by: Main menu' when deleting a queue in use"` | 2.6 |
| | R | `queues.rig.spec.ts` : `"queues: deleting a queue a flow uses is refused"` | 2.7 | (written and passing, 2.7)

## Regression rows: unchanged scenarios inside the modified requirements

These stay green unchanged, run at every slice gate. Their tests are in
the archived change's `coverage.md`:

- "A menu option enters a second-level flow"
- "An external destination obeys the outbound policy"
- "An external destination refused at dial time ends the call with a stated reason"
- "A bad destination is refused"
- "A play step without a prompt is refused"
- "A refused prompt is shown on the node's field"
- "Too deep a menu is refused"
- "A menu without a prompt is refused"
- "An unreachable node is refused"
- "A dead end is refused"
- "A cycle without caller input is refused"
- "A reference to another tenant's object is refused as not found"
- "A call in progress keeps the revision it started on"
- "Deleting an extension a flow uses", "Deleting a flow another flow enters" and "Deleting a schedule a flow uses"

The last row holds three scenarios, so the list covers all 16.

## Gaps (with reasons)

- **Phone feature codes (`*45`/`*46`):** not in scope (OQ-1, design D1).
  The LLD's E and A rows for them move to the change that ships §3.13.
- **Re-adopting calls after a restart** (LLD-03 §3.3.1 E row 2): FL-04
  ends calls today, so only the "closed `lost`" path is tested.
- **`calls` rows after an app restart** (design.md "Corrected during
  apply (task 3.7 gate)", LLD-01 §22 as built): the startup sweep hangs up
  the engine legs, but telephony's `calls` row stays `Presenting`; closing
  it with `app_restart` is left to FL-04. The restart E test asserts the
  engine side (no `acdo-` leg, no caller leg) and then closes the row
  itself (`closeCallsLeftByRestart`) so the shared cleanup check can pass.
- **Announcement audio quality and the MOH gap** are measured once by
  SPIKE-Q2 (task 0.2). E checks that the playback happened on the
  channel. The audible gap is judged at UAT step 7.
- **Database outage while an offer rings, with the agent answering**
  (LLD-03 E row): covered at I by
  `TestAnswered_StatementTimeoutRollsBackAndRejects`, task 3.4. It is not
  repeated at E, because timing a Postgres stop inside a 15 s ring is
  flaky on the rig. Recorded here and in the slice-3 gate.
- **Multi-instance `LiveCalls`:** single instance on the rig (design
  Risks). No test, recorded as a limitation.
- **No U tier for application services** (F5 rule): they are proven at I
  and W. Deliberate, not a missing scenario.
- **Scenarios with no C or B row** (dispatcher lock, restart, outage,
  events, race, orphan release, strategies): nothing in them is visible in
  the console, so they are not UI-visible.
- **Race and coverage floors:** run at each gate. `make coverage-ratchet`
  runs at 6.1.

## Slice-1 gate (task 1.7, 2026-12-26, HEAD fab33cf plus the test-only changes below)

The E test is `api/internal/pbx/e2e/queues_test.go`. The unregister case
uses a test extension registered at a Go UAS on host port 5092, not 1001, so
no owner consent was needed and the phones were never touched. The app image
was built from HEAD and deployed (schema 32 not dirty, licence Valid).

| Command | Result |
|---|---|
| `golangci-lint run --build-tags integration,e2e ./...` | `0 issues.` |
| `go test -count=1 ./...` (api) | 35 `ok` lines, no FAIL |
| `go test -tags integration -count=1 -p 1 ./...` on `atsapbx_test` | rc=0, 45 `ok` lines, no FAIL |
| race: `golang:1.26.12-bookworm go test ./... -race -cover -count=1` | rc=0, 35 `ok` lines, no FAIL |
| `make rig-restore`, then `go test -tags e2e -count=1 -p 1 ./...` (E2E_DATABASE_URL = live rig) | rc=0, 38 `ok` lines (includes `TestAgents_LoginReadyNotReadyLogoutOverAPI` 0.34 s and `TestAgents_UnregisteredSixtySecondsIsNotReadyOffline` 69.38 s) |
| console `npm run typecheck`; `npm run coverage` | `Test Files 51 passed (51)`, `Tests 800 passed (800)` |
| console B `npm run e2e` | first run `1 failed, 81 passed` (google.spec, see below); after the fix `82 passed (1.7m)` |
| console R `ATSAPBX_RIG_REQUIRED=1 npx playwright test --project=integration --workers=1` | first run `1 failed, 50 passed` (agent.rig.spec, see below); after the fix `51 passed (4.1m)`, `agent.rig.spec.ts` ran and passed (not skipped) |
| `make quality` | rc=0 (govulncheck, gitleaks `no leaks found`, `found 0 vulnerabilities`) |

Failures and their causes, both test-only and fixed:

1. `google.spec.ts` "the button redirects and the callback signs in...":
   the signed-in shell now reads `GetMyAgent` (nav, 1.6). The spec's mocks
   did not answer it, so the call reached the real API with a fake token
   and ended the session. Fix: `mockEmptyTenant` in `e2e/support/session.ts`
   answers `GetMyAgent` with `not_found`; agent specs register their own.
2. `agent.rig.spec.ts`: (a) a member has no `agents` row until task 2.3
   (queue membership calls `EnsureAgent`), so `GetMyAgent` was 404; the
   spec seeds the profile (`seedAgentProfile` in `e2e/support/rig.ts`) and
   upserts the `LUNCH` reason; (b) the admin page also has a "Reason codes"
   region, so `getByLabel("Reason")` is now `exact: true`.

Open points for the owner or later tasks (not defects in scope):

- The sweeper writes no start-up log line, so "the sweeper running" was
  proved by the offline E test, not by a log line. Product change
  proposed: log `pbx: agent sweeper started` with the interval.
- Until 2.3, no API path creates an agent profile, so a real person cannot
  log in; both E and R seed the row.
- `agent.spec.ts` (B) selects `getByLabel("Reason")` without `exact`, which
  works for the agent-only mocked page; an administrator viewing the page
  with the reason-code admin region needs `exact`.

Verdict: slice 1 gate GREEN.

**Commit note (main session).** Tasks 2.1-2.5 land in one commit: the
domain, migration 0033, store, application and handlers were built
together across the same files (and resumed by a second agent after a
usage-limit cut-off), so per-task commits would not build on their own.

## Slice-2 gate (task 2.7), 2026-12-26, HEAD 65e2d84 plus test-only edits

Rig: app rebuilt from HEAD, schema 33 not dirty, licence Valid, "agent sweeper started". E (calls): none new, no call path yet (recorded). B and R axe run in the shared `support/test.ts` fixture.

| Command | Result |
|---|---|
| `make lint` (integration,e2e tags) | `0 issues.` |
| `go test -count=1 ./...` | 35 `ok` packages, no FAIL |
| `go test -tags integration -count=1 -p 1 ./...` on atsapbx_test | 45 `ok` packages, rc=0 |
| race (HANDOFF §6 container) `go test ./... -race -cover -count=1` | 35 `ok`, 0 FAIL / DATA RACE |
| `make rig-restore` then `go test -tags e2e -count=1 -p 1 ./...` | 38 `ok` packages, rc=0 |
| `vitest run --coverage --maxWorkers=2` | `Test Files 54 passed (54)`, `Tests 861 passed (861)` |
| `playwright test --project e2e` (B) | `91 passed (2.3m)` |
| `ATSAPBX_RIG_REQUIRED=1 playwright test --project=integration --workers=1` (R) | `53 passed (4.5m)` (queues.rig.spec.ts ran, 2 tests) |
| `make quality` | rc=0, no leaks, `found 0 vulnerabilities` |

Test-only fixes: `queues.rig.spec.ts` gained "queues: deleting a queue a flow uses is refused" (R row 2.7). `agent.rig.spec.ts` failed once (login stayed "Logged out") because login now needs a queue membership (2.3); the spec now creates a queue and adds the agent through the API; passes. Publish to a missing/disabled queue refused naming the node is proven at I/W/C/B (2.4-2.6 rows).

Verdict: PASS.

**Commit note (task 3.2).** The D7 "Corrected during apply (task 3.2)"
note in design.md landed in the 3.3 commit (b93793e), which was made
while 3.2 was still in the working tree; the 3.2 code is in its own
commit. Verified on a freshly recreated atsapbx_test (an agent had run
on the shared scratch DB and left it dirty at version 11): unit 35,
lint 0, integration pbx/... and postgres/... all ok.

## Slice-3 gate (task 3.7), 2026-12-26, rig at HEAD d9bf5b7 (schema 35) plus test-only edits: E RUN, 1 FAIL (product defect), NOT GREEN

The E tests are written in `api/internal/pbx/e2e/queues_test.go` (one per
3.7 scenario, names as in the rows above, plus `TestQueues_CallerHearsMOHInHoldingBridge`).
The caller is a carrier container that runs `callerScript` from `ivr_test.go`.
The agents are Go UASes on host UDP 5070/5071 by default, which are the
owner's phone ports, so the tests need consent. `E2E_AGENT_A_PORT` and
`E2E_AGENT_B_PORT` move them to other ports. The restart and Postgres-stop
tests also need `E2E_DISRUPTIVE=1`.

| Command | Result |
|---|---|
| `golangci-lint run --build-tags integration,e2e ./...` | `0 issues.` |
| `go vet -tags e2e ./internal/pbx/e2e/` | clean |
| `go test -count=1 ./...` | rc=0, 35 `ok` |
| `go test -tags integration -count=1 -p 1 ./...` on `atsapbx_test_claude` | rc=0, 45 `ok` |
| race (HANDOFF §6 container) `go test ./... -race -cover -count=1` | rc=0, 35 `ok`, no FAIL or DATA RACE |
| Go e2e | see "E run, 2026-12-26" below: 1 FAIL |

### E run, 2026-12-26 (rig at d9bf5b7, schema 35; owner decisions 2026-12-27: spare ports only, disruptive approved)

Agents bind spare ports, never 5070/5071, and never register 1001/1002.
The owner's baresip phones were not running. The host firewall admits the
Docker bridge only on UDP 5070/5071, so `startAgent` now sends an RFC 5626
CRLF keep-alive from the agent's own socket to the engine's 5060 every 10 s
(`keepFirewallOpen`, `placement_test.go`); no firewall rule was changed.
Other test-only fixes: a spare unregistered extension serves the flow's legacy
open/closed targets; `awaitEntry` reports the last entry after the wait; a nil
caller step list is sent as `[]`; the announcement observer uses its own Stasis
application subscribed to the caller's channel (connecting as `voip-app` took
the application from the app: ApplicationReplaced).

Command (from `api/`, under the rig lock, after `make -C .. rig-restore` rc=0):
`E2E_PHONE_PORT=5090 E2E_CARRIER_PORT=5091 E2E_AGENT_A_PORT=5092 E2E_AGENT_B_PORT=5093 E2E_DISRUPTIVE=1 E2E_DATABASE_URL=postgres://atsapbx_app:…@localhost:15432/atsapbx go test -tags e2e -count=1 -p 1 -timeout 45m -v ./...`
Result: rc=1, 37 `ok`, `FAIL atsap-api/internal/pbx/e2e 774.000s`. 583 PASS, 1 SKIP (`TestTrustedKeys_InjectedBuildTrustsTwo`), 1 FAIL.
Slice-3 lines, verbatim:

```
--- PASS: TestAgents_LoginReadyNotReadyLogoutOverAPI (0.26s)
--- PASS: TestAgents_UnregisteredSixtySecondsIsNotReadyOffline (69.29s)
--- PASS: TestQueues_CarrierCallThroughFlowOptionJoinsQueueWithPriority (18.20s)
--- PASS: TestQueues_CallerHearsMOHInHoldingBridge (15.53s)
--- PASS: TestQueues_LongestIdleDistributesToLongerIdleAgentFirst (39.64s)
--- PASS: TestQueues_RingAllSiblingStopsWithoutMiss (16.46s)
--- PASS: TestQueues_TwoMissesPauseAgentAndCallGoesToOther (41.34s)
--- PASS: TestQueues_CallerHangsUpWhileRingingIsAbandoned (21.38s)
--- PASS: TestQueues_LogoutDuringQueueCallIsPendingAndCallContinues (16.36s)
--- FAIL: TestQueues_AppRestartClosesEntriesLostNoAcdoChannelLeft (47.99s)
    queues_test.go:899: Condition never satisfied / no acdo- offer leg is left in the engine
    queues_test.go:256: cleanup left 1 calls up for tenant c4e03dfb-38ee-4e77-8ca0-c46d173bca25
--- PASS: TestQueues_PostgresStoppedTwentySecondsKeepsMOHThenOffers (91.37s)
```

The same failure happened in an earlier targeted run (`-run 'TestQueues_|TestAgents_'`, 52.12s).
After the disruptive tests: app, asterisk and postgres Up (healthy), `schema_migrations` 35 / not dirty,
licence `state: Valid`, `/healthz` 200. Lint (`golangci-lint run --build-tags integration,e2e ./...`): `0 issues.`;
`go vet -tags e2e ./...`: clean. Full I and race were not rerun in this pass (last green in the table above).

**Verdict: slice-3 E NOT GREEN, because of a product defect (the test is correct).** The entry closes `lost` and A
is released, but the offer leg is never hung up after an app restart. Evidence (first run): the app restarted
at 20:27:37; recovery logged `"pbx: queue recovered" … "entries_lost":1,"stray_offers":0`; AMI `Hangup` of the
caller `PJSIP/carrier-ingress-00000014` came at 20:28:08 (the caller script's own 30 s hold) and of the offer leg
`PJSIP/e_9a53…-00000015` at 20:28:37 (its 60 s ring timeout). The app hung up neither. Causes:
`api/internal/telephony/application/queue.go:670-679`: `Cancel` returns nil when the offer is not in the in-memory
`s.offers` map, which is always the case after a restart. `api/internal/pbx/application/dispatch_recovery.go:120-160`:
`strayOffers` relies on `LiveCalls.List`, which has no participants after a restart. Also, no startup sweep of
`atsa-`/`acdo-` channels exists (the LLD-01 §9 restart table "if not re-adopted: hang up every `atsa-` channel"),
so design D5's premise "FL-04: calls end on an app restart" does not hold on the rig. The caller is left in dead
air while its entry is already closed. Proposed fix: at startup, before the dispatchers acquire, list the engine's
channels over ARI and hang up `acdo-`/`atsa-` channels (and destroy `atsa-` bridges). Alternatively, recovery
could destroy `acdo-<offer>-*` channels by id for the offers it cancels, instead of using the in-memory `Cancel`.

## Slice-4 gate (task 4.4): E GREEN on the rig at d9bf5b7 (2026-12-26); gate not ticked (slice-3 restart defect open)

The E tests are in `api/internal/pbx/e2e/queues_test.go` (harness of the
slice-3 gate: carrier container `callerScript`, agents on
`E2E_AGENT_A_PORT`/`E2E_AGENT_B_PORT`, default 5070/5071, so owner consent
applies). None was run: the rig app is not deployed at HEAD.

| Test | Scenario |
|---|---|
| `TestQueues_MaxWaitThirtySecondsReachesOverflowExtension` | the maximum wait sends the caller to the overflow destination (30 s, overflow extension rings, `EXITWITHTIMEOUT`) |
| `TestQueues_AllAgentsLogOutCallerReachesNoAgentsAfterGrace` | every agent logging out moves waiting callers after the grace (held at 15 s, moved after 30 s, `EXITEMPTY`) |
| `TestQueues_MaxWaitingOneSecondCallGets486AtCarrier` | a full queue with no full destination gives busy (ringing first caller holds the place; second call gets 486) |
| `TestQueues_PositionAnnouncementPlaysOnCallerChannel` | the first announcement comes after the configured delay (ARI `PlaybackStarted` of `sound:queue-thereare` on the caller's channel, observed on a second events connection) |

| Command | Result |
|---|---|
| `go vet -tags e2e ./internal/pbx/e2e/` | clean |
| `golangci-lint run --build-tags integration,e2e ./internal/pbx/e2e/...` | `0 issues.` |
| Go e2e (the slice-3 full command above, the same run) | 4/4 slice-4 tests PASS, verbatim below |
| `golangci-lint run --build-tags integration,e2e ./...` | `0 issues.` |
| `go vet -tags e2e ./...` | clean |
| full I, race | not rerun in this pass |

```
--- PASS: TestQueues_MaxWaitThirtySecondsReachesOverflowExtension (51.49s)
--- PASS: TestQueues_AllAgentsLogOutCallerReachesNoAgentsAfterGrace (61.47s)
--- PASS: TestQueues_MaxWaitingOneSecondCallGets486AtCarrier (31.52s)
--- PASS: TestQueues_PositionAnnouncementPlaysOnCallerChannel (41.71s)
```

Verdict: slice-4 E green. The risks below were resolved. The 486 reaches the carrier. The announcement is
observed under a separate Stasis application subscribed to the caller's channel, not under `voip-app`.

Risks to check on first run: the 486 test assumes the engine refuses before
answering when a direct-queue flow joins (if the call was answered first,
the carrier sees 200 then BYE, per design D6); the ARI events WebSocket
assumes a second connection to `voip-app` also receives the app's events.

## Slice-3 gate rerun (task 3.7), 2026-12-26, rig at HEAD a32f1de (startup sweep 37d4f9a) plus test-only edits: E GREEN; race RED (product defect), gate NOT GREEN

Deploy: `docker compose --env-file .env -f deploy/docker-compose.yml build app` rc=0, `up -d --no-deps --no-build app` rc=0.
Schema `35|f`; `"licensing: entitlement in force","state":"Valid"`; `"telephony: startup sweep done","reason":"app_restart","channels_hung_up":0,"bridges_destroyed":1,"failures":0`;
`"agent sweeper started","interval":"5s"`; `tenant_id` now logs as a string (`"pbx: queue recovered","tenant_id":"a9c206c6-57e9-4992-9aff-487d2832f2cc",…,"entries_lost":1,"stray_offers":0`).
The owner's baresip phones were not running; agents on spare ports 5092/5093 only.

Run 1, under the rig lock after `make rig-restore` rc=0, from `api/`:
`E2E_PHONE_PORT=5090 E2E_CARRIER_PORT=5091 E2E_AGENT_A_PORT=5092 E2E_AGENT_B_PORT=5093 E2E_DISRUPTIVE=1 E2E_DATABASE_URL=postgres://atsapbx_app:…@localhost:15432/atsapbx?sslmode=disable go test -tags e2e -count=1 -p 1 -timeout 45m -v ./...`
Result: rc=1, 37 `ok`, `FAIL atsap-api/internal/pbx/e2e 775.974s`, 1 SKIP (`TestTrustedKeys_InjectedBuildTrustsTwo`), 1 FAIL:

```
--- FAIL: TestQueues_AppRestartClosesEntriesLostNoAcdoChannelLeft (46.37s)
    queues_test.go:255: Error: Condition never satisfied
    queues_test.go:256: cleanup left 1 calls up for tenant a9c206c6-57e9-4992-9aff-487d2832f2cc
```

The product fix works: every assertion of the scenario passed (the entry closed `lost`, no `acdo-` leg, A released; the
sweep logged `"channels_hung_up":2,"bridges_destroyed":1`). What failed was the shared cleanup's "no call left up" check:
the caller's `calls` row stayed `Presenting` (`5307d9dd-…`, dest `+442075642493`). The design leaves that row open on
purpose (design.md "Corrected during apply (task 3.7 gate)": calls rows are not closed with `app_restart`, left to FL-04).
**Test defect, fixed (test only):** the test now also asserts the caller's leg is gone from the engine
(`callerLegUp`), then closes the tenant's open rows itself (`closeCallsLeftByRestart`), recorded under "Gaps".
Targeted rerun: `--- PASS: TestQueues_AppRestartClosesEntriesLostNoAcdoChannelLeft (31.52s)`, `ok atsap-api/internal/pbx/e2e 31.529s`.

Run 2 (after the fix), under the rig lock after `make rig-restore` rc=0, the same command on `./internal/pbx/e2e/`:
rc=0, `ok atsap-api/internal/pbx/e2e 759.312s`, 54 PASS, 0 FAIL, 0 SKIP. Slice-3/4 lines, verbatim:

```
--- PASS: TestAgents_LoginReadyNotReadyLogoutOverAPI (0.24s)
--- PASS: TestAgents_UnregisteredSixtySecondsIsNotReadyOffline (71.24s)
--- PASS: TestQueues_CarrierCallThroughFlowOptionJoinsQueueWithPriority (18.19s)
--- PASS: TestQueues_CallerHearsMOHInHoldingBridge (15.47s)
--- PASS: TestQueues_LongestIdleDistributesToLongerIdleAgentFirst (39.62s)
--- PASS: TestQueues_RingAllSiblingStopsWithoutMiss (16.55s)
--- PASS: TestQueues_TwoMissesPauseAgentAndCallGoesToOther (41.63s)
--- PASS: TestQueues_CallerHangsUpWhileRingingIsAbandoned (21.34s)
--- PASS: TestQueues_LogoutDuringQueueCallIsPendingAndCallContinues (16.35s)
--- PASS: TestQueues_AppRestartClosesEntriesLostNoAcdoChannelLeft (31.39s)
--- PASS: TestQueues_PostgresStoppedTwentySecondsKeepsMOHThenOffers (91.44s)
--- PASS: TestQueues_MaxWaitThirtySecondsReachesOverflowExtension (51.46s)
--- PASS: TestQueues_AllAgentsLogOutCallerReachesNoAgentsAfterGrace (61.45s)
--- PASS: TestQueues_MaxWaitingOneSecondCallGets486AtCarrier (31.32s)
--- PASS: TestQueues_PositionAnnouncementPlaysOnCallerChannel (41.64s)
```

After the disruptive tests: app, asterisk, postgres Up (healthy), schema `35|f`, licence `Valid`, `/healthz` 200, no
`carrier-*` container left. `golangci-lint run --build-tags integration,e2e ./internal/pbx/e2e/...`: `0 issues.`;
`go vet -tags e2e ./internal/pbx/e2e/`: clean.

**Verdict: slice-3 E GREEN** (and slice-4 E green again). The 3.7 gate also needs race, which is RED (see the slice-5
table: a data race in `telephony/application`), so 3.7 is not tickable yet.

## Slice-5 gate (task 5.3), 2026-12-26, rig at HEAD a32f1de plus test-only edits: NOT GREEN (race, product defect)

The R test now places a real waiting caller: `console/e2e/support/carrier.ts` *(new)* starts a throwaway container on
`deploy_voip` (the Go suite's `startNamedCarrier`/`callerScript` approach; no host port bound), the test creates a trunk
for its address and a flow on a fresh DID whose entry goes to a `join_when=always`/`leave_when=never` queue whose only
member (the administrator, at an extension with a seeded contact) is logged in Not ready (Lunch). It asserts the API's
snapshot says 1 waiting, then the panel: the row's Waiting cell `1`, the status line `"<name>: 1 waiting"` and
`"1 not ready"`, one row in "Waiting callers in <name>", the agent row "Not ready: Lunch", and no engine identifier. Then
it hangs up, waits for 0 waiting, and deletes flow, queue, trunk and extension through the API (container removed).

| Tier | Command | Result | Verdict |
|---|---|---|---|
| R (this test) | `ATSAPBX_RIG_REQUIRED=1 npx playwright test --project=integration --workers=1 e2e/queues.rig.spec.ts -g "status panel"` (rig lock) | `1 passed (10.4s)`; afterwards 0 engine channels, no carrier container | green |
| R (all) | `ATSAPBX_RIG_REQUIRED=1 npx playwright test --project=integration --workers=1` (rig lock) | `54 passed (4.2m)` | green |
| B | `npx playwright test --project=e2e --workers=1` | `94 passed (4.0m)` | green |
| C | `npm run coverage -- --maxWorkers=2` | `Test Files 54 passed (54)`, `Tests 873 passed (873)`; lines 98.76 / statements 97.81 / functions 99.13 / branches 91.71 vs floors 98.5 / 97.5 / 99 / 91.3 | green |
| console lint, types | `npm run lint`; `npx tsc --noEmit -p .` | no findings; rc=0 | green |
| I | `DATABASE_URL=…/atsapbx_test_claude ENGINE_DATABASE_URL=…/atsapbx_test_claude go test -tags integration -count=1 -p 1 -timeout 30m ./...` | rc=0, 45 `ok`, no FAIL, no "Dirty database version" | green |
| race | HANDOFF §6 container (`golang:1.26.12-bookworm`, `GOTOOLCHAIN=local`) `go test ./... -race -cover -count=1` | rc=1, 34 `ok`, `FAIL atsap-api/internal/telephony/application 2.535s` (below) | **RED** |
| race, repro | same container, `go test -race -count=30 -run TestQueueMedia_LeaveRacingTheCallerHangingUp ./internal/telephony/application/` | `--- FAIL: TestQueueMedia_LeaveRacingTheCallerHangingUp`, `FAIL … 1.394s`: reproducible | RED |
| E (Go, slice 3/4/5 rig) | see the slice-3 gate rerun above | run 2: `ok atsap-api/internal/pbx/e2e 759.312s` | green |

```
WARNING: DATA RACE
Read at 0x00c00002b278 by goroutine 194:
  atsap-api/internal/telephony/application.(*Service).releaseArrivedSetupLegs()
      /src/api/internal/telephony/application/service.go:980 +0x167
  atsap-api/internal/telephony/application.(*Service).ParticipantLeft()
      /src/api/internal/telephony/application/service.go:940 +0x964
  …queue_end_test.go:469
Previous write at 0x00c00002b278 by goroutine 195:
  atsap-api/internal/telephony/domain.(*Call).AddParticipant()
      /src/api/internal/telephony/domain/transitions.go:49 +0xbd4
  atsap-api/internal/telephony/application.(*Service).connectArrived()
      /src/api/internal/telephony/application/service.go:463 +0x798
  atsap-api/internal/telephony/application.(*Service).routeIVR()
      /src/api/internal/telephony/application/ivr.go:467 +0x4e7
  atsap-api/internal/telephony/application.(*Service).followIVRResolution()
      /src/api/internal/telephony/application/ivr.go:437 +0x144
  atsap-api/internal/telephony/application.(*Service).Leave()
      /src/api/internal/telephony/application/queue.go:998 +0x572
--- FAIL: TestQueueMedia_LeaveRacingTheCallerHangingUp (0.04s)
    --- FAIL: TestQueueMedia_LeaveRacingTheCallerHangingUp/concurrently (0.02s)
        testing.go:1712: race detected during execution of test
```

**Product defect (task 4.2 code; the test is correct).** `Service.Leave` (`queue.go:985-998`) releases `queueMu` and
then runs `followIVRResolution` → `routeIVR` → `connectArrived`, which mutates the shared in-memory `*domain.Call`
(`call.AddParticipant`, `service.go:463`) on the pbx dispatcher's goroutine, while the ARI event goroutine's
`ParticipantLeft` reads `call.Participants` in `releaseArrivedSetupLegs` (`service.go:980`) with no common lock. Before
4.2 every IVR continuation ran on the ARI event goroutine, so the two were serialised. Five race reports, all on this
pair. Proposed fix: serialise the mutation of a live call between the event handler and `Leave`/`Refuse` (a per-call
mutex held around `followIVRResolution` and `ParticipantLeft`/`releaseArrivedSetupLegs`, or hand the continuation to the
call's event goroutine); a test-side change would only hide it.

**Verdict: slice-5 gate NOT GREEN** because of the race. R, B, C, I and E are green.

## Final verification after the race fix (4dbb73a), 2026-12-27, rig at HEAD 4dbb73a plus two test-only edits

The owner's baresip phones were not running. Spare ports only (5090-5093). Each rig command ran under the rig lock (`flock /tmp/atsapbx-rig.lock`).

| # | Command | Result (verbatim) | Verdict |
|---|---|---|---|
| 1 | `docker compose --env-file .env -f deploy/docker-compose.yml build app`; `up -d --no-deps --no-build app` | `build rc=0`, `up rc=0`; schema `35\|f`; `"licensing: entitlement in force","state":"Valid"`; `"telephony: startup sweep done","reason":"app_restart","channels_hung_up":0,"bridges_destroyed":0,"failures":0` | green |
| 2a | race, HANDOFF §6 container (`golang:1.26.12-bookworm`, `GOTOOLCHAIN=local`) `go test ./... -race -cover -count=1` | rc=1, 34 `ok`, `FAIL atsap-api/internal/telephony/application 2.746s`, 1 `WARNING: DATA RACE`: write `domain.(*Call).AddParticipant` ← `connectArrived` ← `Leave` (queue.go:1012) against **read `(*queueHarness).callerLeft()` queue_test.go:366**. The product pair from the slice-5 gate is gone | RED (test defect) |
| 2b | the race again with `-count=50 -run 'TestQueueMedia_LeaveRacingTheCallerHangingUp\|TestQueueMedia_LeaveAndHangupShareTheCallLock'`, after the fix below | `ok atsap-api/internal/telephony/application 7.248s` | green |
| 2c | race, the whole repo (as 2a) | rc=0, 35 `ok`, 0 FAIL, 0 `DATA RACE`; `ok atsap-api/internal/telephony/application 3.721s coverage: 87.9% of statements` | **green** |
| 3a | `make rig-restore`; then from `api/`: `E2E_PHONE_PORT=5090 E2E_CARRIER_PORT=5091 E2E_AGENT_A_PORT=5092 E2E_AGENT_B_PORT=5093 E2E_DISRUPTIVE=1 E2E_DATABASE_URL=…/atsapbx go test -tags e2e -count=1 -p 1 -timeout 60m -v ./...` | restore rc=0; rc=1, 37 `ok`, `FAIL atsap-api/internal/pbx/e2e 759.011s`, 1 SKIP (`TestTrustedKeys_InjectedBuildTrustsTwo`), `--- FAIL: TestQueues_LongestIdleDistributesToLongerIdleAgentFirst (28.86s)` `inbound_test.go:216 … expected: 200 actual: 500 … BYE must be answered` | RED (test defect) |
| 3b | the failed test alone, with `-count=3`, after the fix below | 3 × `--- PASS: TestQueues_LongestIdleDistributesToLongerIdleAgentFirst (39.6s)`, `ok atsap-api/internal/pbx/e2e 118.932s` | green |
| 3c | `make rig-restore`, then the full e2e command again (as 3a) | restore rc=0; rc=0, 38 `ok` (`ok atsap-api/internal/pbx/e2e 754.226s`), 2050 PASS, 0 FAIL, 1 SKIP (`TestTrustedKeys_InjectedBuildTrustsTwo`, as before) | **green** |
| 4 | from `console/`: `ATSAPBX_RIG_REQUIRED=1 npx playwright test --project=integration --workers=1` | `54 passed (4.1m)` | **green** |
| 5 | `golangci-lint run --build-tags integration,e2e ./...` (2.13.1), run before and after the edits | `0 issues.` rc=0 | **green** |
| 6a | I (extra: the fix changed telephony product code): `DATABASE_URL=…atsapbx_app…/atsapbx_test_claude ENGINE_DATABASE_URL=…atsapbx_app…/atsapbx_test_claude go test -tags integration -count=1 -p 1 -timeout 30m ./...` | rc=1, 44 `ok`, `FAIL atsap-api/internal/postgres 121.490s`: `TestLicensingSchema_EngineRoleCannotReadIt`, `TestPbxSchema_EngineRoleReadsOnlyTheProjection` (`An error is expected but got nil`). **My setup error:** ENGINE_DATABASE_URL used the app role, but COLLABORATION §4 says `asterisk_engine` | invalid run |
| 6b | the same, with `ENGINE_DATABASE_URL=postgres://asterisk_engine:…/atsapbx_test_claude` | rc=0, 45 `ok`, no FAIL, no "Dirty database version" | **green** |

**Test defects fixed (test only):**
- Race (2a): the harness's `callerLeft` read `q.call.Participants[0]`, and `q.call` is the service's live `*domain.Call`, with no lock while `Leave` appended to it. `queueHarness` now keeps `callerID`, read once in `queuedCaller` (`api/internal/telephony/application/queue_test.go`). `TestQueueMedia_LeaveAndHangupShareTheCallLock` already did this.
- E (3a): the agent UA's `hangupAnswered` picked the "most recent" dialog by the highest INVITE CSeq. The engine (pjsip) starts each dialog's CSeq at a random number, so on call 3 agent A could pick call 1's ended dialog: Asterisk answered the BYE with `500`, and the test cleanup then hung up call 3. The caller leg's SoftHangupRequest came at 22:53:42.469Z, right after the failed BYE and before the agent leg's. Dialogs are now ordered by the ACK that confirmed them (`uasDialog.confirmed`, in `api/internal/pbx/e2e/placement_test.go` and `inbound_test.go`).

After the disruptive tests: app, asterisk and postgres Up (healthy); schema `35|f`; licence `Valid`; `/healthz` 200; `0 active channels`; no `carrier-*` container; no rig-lock holder left. The restarted app logged `"startup sweep done","channels_hung_up":2,"bridges_destroyed":1,"failures":0`.

**Verdicts:** **3.7: GREEN.** The race tier is green, and E is green over every package. Slice-3/4 rows all pass in 3c. **5.3: GREEN.** Race, E, R, I and lint are green here. B and C were green at the slice-5 gate, and 4dbb73a and these edits touch no console code. Not ticked and not committed (QA).

## Change end (task 6.1), 2026-12-27, HEAD 4ab1b33 plus the test-only and doc edits below; rig app built at 4dbb73a

Product code has not changed since 4dbb73a (`git diff --stat 4dbb73a HEAD` lists only `*_test.go`, `coverage.md` and `tasks.md`), so the rig app from the final verification is this change's build. Tools were called directly, not through `mise exec`: a scratch shim ran `mise exec -- <cmd>` as `<cmd>`, with Go 1.26.12, Node 24.21.0 and the pinned gitleaks, osv-scanner and golangci-lint first on PATH. `make console-check` ran under the rig lock. `make quality` and `make coverage-ratchet` ran with `DATABASE_URL` and `ENGINE_DATABASE_URL` on `atsapbx_test_claude` as a guard; neither target touches a database (`coverage` is `TIERS="unit"`).

| # | Command | Result (verbatim) | Verdict |
|---|---|---|---|
| 1 | Go e2e, the full suite | Not rerun: recorded above at 4dbb73a ("Final verification after the race fix", row 3c): rc=0, 38 `ok` (`ok atsap-api/internal/pbx/e2e 754.226s`), 2050 PASS, 0 FAIL, 1 SKIP | **green** (recorded) |
| 2 | `make console-check` (lint, typecheck plus Vitest coverage, B, R, console UAT, audit, secrets) | oxlint: no findings; `Test Files  54 passed (54)`, `Tests  873 passed (873)`, `Statements   : 97.81% ( 4749/4855 )`, `Branches     : 91.71% ( 3000/3271 )`, `Functions    : 99.13% ( 1604/1618 )`, `Lines        : 98.76% ( 4086/4137 )`; B `94 passed (2.0m)`; R `54 passed (2.6m)`; UAT `3 passed (23.8s)`; `found 0 vulnerabilities`; `no leaks found`; rc=0 | **green** |
| 3a | `make quality` | `0 issues.`; `DONE 1966 tests, 1 skipped in 20.053s`; `Go coverage (unit): 85.6% of 8389 statements (floor 83.2%)`, `BELOW FLOOR: atsap-api/internal/identity/domain 93.5% < 95.5%`, `make: *** [Makefile:242: coverage] Error 1`, rc=2 | RED (test gap) |
| 3b | `make quality` again, after the test below | `0 issues.`; `DONE 1967 tests, 1 skipped in 20.533s`; `Go coverage (unit): 85.6% of 8389 statements (floor 83.2%)`; `Test Files  54 passed (54)`, `Tests  873 passed (873)`; osv-scanner `No vulnerabilities found.`; govulncheck `Your code is affected by 0 vulnerabilities.`; `no leaks found`; `found 0 vulnerabilities`; rc=0 | **green** |
| 4 | `make coverage-ratchet` (after 3b) | `go.unit floors ratcheted: total 85.5%`; `console floors: { statements: 97.8, branches: 91.7, functions: 99.1, lines: 98.7 }`; rc=0. `quality/coverage-floors.json`: unit total 83.2 → 85.5, identity/domain 95.5 → 95.6, pbx/domain 95.1 → 96.3; console 97.5/91.3/99/98.5 → 97.8/91.7/99.1/98.7. No floor lowered | **green** |
| 5 | `./scripts/check-docs.sh` (after `docs/uat/queues.md` and its link) | `== docs checks passed ==`, rc=0 | **green** |

**Test gap fixed (test only, 3a).** 37d4f9a added `LogValue` to `UserID`, `SessionID` and `IdentityProviderID` in `api/internal/identity/domain/account.go` with no test there. Only `shared/domain` had `TestIDs_LogAsTheirCanonicalString`. The new test `api/internal/identity/domain/account_log_test.go:TestIdentityIDs_LogAsTheirCanonicalString` asserts each identity ID logs as its canonical string through slog's JSON handler (the 3.7 gate's "IDs log as strings" fix). The package is back above its floor (ratcheted to 95.6).

**UAT procedure.** `docs/uat/queues.md` is written, with 15 steps, each with a pass/fail box. Steps 2-11 are the step numbers `acceptance.md` cites. It is linked from `docs/PROGRESS.md` (the UAT records list).

**Phone UATs run 2026-12-27 (owner consent given; owner phones confirmed off first; each under the rig lock, with `E2E_DATABASE_URL` set to the live rig URL, HANDOFF §4):**

| Command | Result |
|---|---|
| `make uat-auto` | First run failed at the Go e2e step with `relation "tenants" does not exist`: `E2E_DATABASE_URL` was unset, so the e2e defaulted to `atsapbx_test` (known trap, not a product defect). Rerun with it set: `ok  	atsap-api/internal/telephony/e2e	8.091s`; `phone 1000 media: tx=163 rx=162 packets, errors=0`; `phone 1001 media: tx=162 rx=163 packets, errors=0`; `UAT-AUTO: PASS: automated UAT green — signaling, records, events, and bidirectional media on real phones` |
| `make uat-placement` | `phone media: tx=305 rx=304 packets, errors=0`; `carrier media: tx=305 rx=305 packets, errors=0`; `UAT-PLACEMENT: PASS: a call placed through the public API crossed a carrier trunk between real phones, with media both ways` |
| `make uat-inbound` | desk-phone media tx=326 rx=326, carrier tx=329 rx=326; phone-to-phone tx=303 rx=304, carrier tx=306 rx=303, all errors=0; `UAT-INBOUND: PASS: a carrier's call to a DID, a desk phone's call out and a call between two phones all connected real phones with media both ways, were recorded with their direction and caller, and one hang-up released both` |

Rig after: schema 35 clean, sipua restarted, no baresip processes, UDP 5070/5071 free, owner phones left off.

**PENDING OWNER:** `docs/uat/queues.md` steps 1-15 on the owner's handsets 1001/1002 as agents; a caller through a trunk on a UDP port other than 5070/5071 (or a real carrier); four console identities (administrator, two agents, a supervisor). Step 13 stops a handset (consent).

**Verdict:** the automated change-end tiers are green (E recorded, console-check, quality, ratchet, docs). 6.1 stays open until the owner runs the handset procedure (the three phone UATs are green). Not ticked and not committed (QA).
