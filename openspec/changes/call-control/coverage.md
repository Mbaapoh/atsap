# Coverage: call-control

This is the test plan written at propose time (D-93, `docs/TESTING.md`
§8). This repo keeps the test plan in `coverage.md`, so there is no
separate `test-plan.md`. Every `#### Scenario` in this change's delta
specs is mapped below. Each row names the tiers that prove the scenario
and the test each tier will contain. Tests are written red before the
task that makes them pass. The test name is the contract. All files
named are *new* unless marked *(existing)*. Task 0.1 reviews this file
against the final specs, and each gate task appends its result lines
under "Results".

**Tiers.** U, I, W, E, C, B, R, K, A and S are as `tasks.md` defines
them.
- E runs on the rig after `rig-restore`, under the rig lock, on the
  spare ports. Audio is proven by RTP energy per direction, as
  `TestIVR_CarrierWrongDigitHearsAnnouncementThenFallback` does.
- A and S are OWNER STEPs.

**Files.**

| Layer | Files |
|---|---|
| telephony domain (U) | `api/internal/telephony/domain/callcontrol_test.go`, `operations_test.go` |
| telephony application (U) | `api/internal/telephony/application/hold_test.go`, `blind_test.go`, `attended_test.go`, `adhoc_test.go`, `refer_test.go`, `reconcile_test.go` |
| telephony postgres (I) | `api/internal/telephony/postgres/operations_integration_test.go` |
| telephony e2e (E) | `api/internal/telephony/e2e/callcontrol_hold_test.go`, `callcontrol_blind_test.go`, `callcontrol_consult_test.go`, `callcontrol_conference_test.go`, `callcontrol_refer_test.go`, `callcontrol_faults_test.go` |
| pbx application (U, I) | `api/internal/pbx/application/callcontrol_test.go`, `callcontrol_integration_test.go`, `transfer_targets_integration_test.go`, `transfer_screening_integration_test.go` |
| pbx rpc (W) | `api/internal/pbx/rpc/callcontrol_handler_test.go`, `callcontrol_contract_test.go` |
| console (C) | `console/src/features/softphone/CallControls.test.tsx`, `TransferDialog.test.tsx`, `ConsultPanel.test.tsx`, `ConferenceList.test.tsx` |
| console (B, R) | `console/e2e/call-controls.spec.ts`, `console/e2e/call-controls.rig.spec.ts` (import `test` from `./support/test`, axe) |

**Scenario count: 101.**

| Spec | Requirements | Scenarios |
|---|---|---|
| telephony-core/call-control (new) | 9 | 45 |
| telephony-core/call-lifecycle (modified) | 2 | 8 (2 kept, 6 new) |
| pbx-core/call-control (new) | 6 | 23 |
| pbx-core/call-placement (added) | 2 | 8 |
| console/call-controls (new) | 6 | 17 |

Every scenario has at least one automated tier. Every scenario a person
sees has a C row and a B or R row. AC-03.2's "both directions between
browser, desk phone and external" is automated on the rig (E, with the
sipua UAs and the carrier simulator), then confirmed on handsets (A)
and on a real carrier (S).

## telephony-core/call-control

### Requirement: A party can be held and resumed without leaving the call

| Scenario | Tier | Test | Task |
|---|---|---|---|
| The far party is put on hold | U | `hold_test.go` : `TestHold_FarPartyOnHoldOneEvent` | 1.4 |
| | U | `callcontrol_test.go` : `TestCallHold_KeepsCallActive` | 1.1 |
| | E | `TestCallControl_APIHoldMOHOnHeldSilenceOnHolder` (RTP energy each way) | 1.7 |
| Resume restores the conversation with the same participant | U | `TestCallResume_KeepsParticipantAndAnsweredAt` | 1.1 |
| | I | `operations_integration_test.go` : `TestHoldResume_UsageUnbrokenAcrossHold` | 1.2 |
| | E | `TestCallControl_ResumeRestoresTwoWayAudio` | 1.7 |
| A ringing or transferring party cannot be held | U | `TestCallHold_RefusedUnlessConnected` (table: Invited, Ringing, Transferring) | 1.1 |
| | W | `callcontrol_handler_test.go` : `TestHoldCall_NotConnectedRefusalText` | 1.5 |
| Music on hold that fails to start leaves the call as it was | U | `TestHold_MOHFailureReaddsToBridge` (fake gateway) | 1.4 |
| The holder hears a reminder | U | `TestHold_ReminderAtIntervalAndOffAtZero` (fake clock) | 1.4 |

### Requirement: A desk phone's own hold key is reflected in the call

| Scenario | Tier | Test | Task |
|---|---|---|---|
| A desk phone holds and unholds | U | `TestPhoneHold_ChannelHoldMarksPeerOnHold` | 1.4 |
| | E | `TestCallControl_SipuaReinviteHoldPeerHearsMOH` (SPIKE-CC-2 harness kept) | 0.3, 1.7 |
| | C | `CallControls.test.tsx` : it `"shows On hold from the phone without Resume"` | 1.6 |
| A phone hold in a three-party call mutes only the holder | U | `TestPhoneHold_ThreePartiesMutesHolderOnly` | 1.4 |
| | E | `TestCallControl_PhoneHoldInConferenceOthersTalk` | 4.5 |

### Requirement: A held party is never left with nobody behind it

| Scenario | Tier | Test | Task |
|---|---|---|---|
| The holder hangs up and answers the recall | U | `TestOrphanHold_RecallAnsweredResumes` | 1.4 |
| The recall is not answered and the holder has voicemail | U | `TestOrphanHold_NoAnswerGoesToVoicemail` | 1.4 |
| | E | `TestCallControl_HolderHangsUpRecallThenVoicemail` | 1.7 |
| The recall is not answered and there is no rule | U | `TestOrphanHold_NoRuleGoodbyeHoldAbandoned` | 1.4 |
| A held emergency call keeps recalling | U | `TestOrphanHold_EmergencyNeverEnded` | 1.4 |

### Requirement: A blind transfer moves the other party to a new destination in the same call

| Scenario | Tier | Test | Task |
|---|---|---|---|
| Blind transfer to an extension that answers | U | `blind_test.go` : `TestBlind_ExtensionAnswersSameCall` | 2.3 |
| | I | `TestBlind_UsageContinuousTransfereeNoDuplicate` | 2.3 |
| | E | `TestCallControl_BlindToExtension` (participants, `left_reason`, usage rows) | 2.7 |
| The target does not answer and has voicemail | U | `TestBlind_NoAnswerTargetRuleVoicemail` | 2.3 |
| | E | `TestCallControl_BlindNoAnswerReachesVoicemail` | 2.7 |
| The target has no rule and the transferor answers the recall | U | `TestBlind_NoRuleRecallsTransferor` | 2.3 |
| | E | `TestCallControl_BlindNoRuleRecallsTransferor` | 2.7 |
| Nobody answers and the transfer fails | U | `TestBlind_RecallUnansweredFails`, `TestBlind_EmergencyRecallsAgainNeverFails` | 2.3 |
| The transferee hangs up while the target rings | U | `TestBlind_TransfereeLeftCancelsTarget` | 2.3 |
| | E | `TestCallControl_BlindTransfereeHangsUpNoOrphanChannel` (`GET /channels`) | 2.7 |
| Blind transfer to voicemail, a queue or a call flow | U | `TestBlind_ProgramTargets` (matrix: arriving and originated × voicemail, queue, flow) | 2.3 |
| | E | `TestCallControl_BlindToVoicemail`, `…ToQueue`, `…ToFlow` | 2.7 |
| An originated party can be transferred | U | `TestBlind_OriginatedTransferee` | 2.3 |
| | E | `TestCallControl_BlindClickToCallOriginatedParty` | 2.7 |
| Two transfers on one call at once | U | `operations_test.go` : `TestOperation_OneOpenTransferPerCall` | 2.1 |
| | I | `TestOperations_ConcurrentTransfersOneWins` (unique index) | 1.2, 2.3 |

### Requirement: An announced transfer lets the transferor talk to the target first

| Scenario | Tier | Test | Task |
|---|---|---|---|
| Consult, then complete | U | `attended_test.go` : `TestConsult_CompleteSameMainBridge` | 3.2 |
| | E | `TestCallControl_ConsultComplete` | 3.5 |
| Swap between the parties | U | `TestConsult_SwapTogglesActiveSide` | 3.2 |
| | E | `TestCallControl_ConsultSwapMOHAlternates` | 3.5 |
| Cancel the consultation | U | `TestConsult_CancelBackToCaller` | 3.2 |
| The target does not answer or refuses | U | `TestConsult_TargetNoAnswerOrRejectAutoResumes` | 3.2 |
| | E | `TestCallControl_ConsultNoAnswerAutoResume` | 3.5 |
| The target hangs up during the consultation | U | `TestConsult_TargetLeftAutoResumes` | 3.2 |
| | E | `TestCallControl_ConsultTargetHangsUp` | 3.5 |
| The transferee hangs up during the consultation | U | `TestConsult_TransfereeLeftContinuesBC` | 3.2 |
| | W | `TestCompleteTransfer_AfterCallerLeftRefusalText` | 3.3 |
| | E | `TestCallControl_ConsultCallerHangsUp` | 3.5 |
| The transferor hangs up while talking to the target | U | `TestConsult_TransferorLeftCompletes` | 3.2 |
| | E | `TestCallControl_ConsultTransferorHangsUpCompletes` | 3.5 |
| The transferor hangs up while the target rings | U | `operations_test.go` : `TestOperation_ConvertToBlindOneStep`; `TestConsult_TransferorLeftWhileRingingBecomesBlind` | 3.1, 3.2 |
| | E | `TestCallControl_ConsultTransferorHangsUpWhileRinging` | 3.5 |

### Requirement: A third party can be added to a call

| Scenario | Tier | Test | Task |
|---|---|---|---|
| Add a third party who answers | U | `adhoc_test.go` : `TestAdd_AnswerJoinsMainBridge` | 4.2 |
| | E | `TestCallControl_ThreeWayBrowserSipuaCarrier` (energy each direction) | 4.5 |
| The added party does not answer | U | `TestAdd_NoAnswerCallUntouchedCapacityReleased` | 4.2 |
| | E | `TestCallControl_AddUnanswered` | 4.5 |
| The initiator hangs up while the new party rings | U | `TestAdd_InitiatorLeftTargetStillJoins` | 4.2 |
| Everyone else leaves while the new party rings | U | `TestAdd_AllLeftCancels` | 4.2 |
| The conference is full | U | `TestAddCap_RefusesBeyondLimit` (default 3, configured 5) | 4.1 |
| | W | `TestAddToCall_FullRefusalText` | 4.3 |
| | E | `TestCallControl_CapRefusesFourth` | 4.5 |
| A party is removed | U | `TestRemove_KickedOthersContinue`, `TestRemove_LastPartyRefused` | 4.2 |
| | E | `TestCallControl_RemoveParty` | 4.5 |
| The initiator leaves the conference | U | `TestEndDecision_ConferenceContinuesWithTwo` | 4.1 |
| | E | `TestCallControl_InitiatorLeavesOthersContinue` | 4.5 |

### Requirement: Call-control operations are recorded, one at a time per party

| Scenario | Tier | Test | Task |
|---|---|---|---|
| A second operation on the same party is refused | I | `TestOperations_OpenSubjectUnique` | 1.2 |
| | U | `TestCallControl_HoldAndTransferRaceOneWins` (call lock) | 2.3 |
| An ended operation is immutable | I | `TestOperations_TerminalOutcomeImmutable` | 1.2 |
| Events carry no engine identifier | U | `TestCallControlEvents_NoEngineIdentifier` (scans every payload) | 1.4, 2.3, 3.2, 4.2 |
| | W | `callcontrol_contract_test.go` : `TestCallControlContract_NoEngineFieldInAnyResponse` | 1.0c |

### Requirement: A desk phone's transfer key performs the same transfer as the console

| Scenario | Tier | Test | Task |
|---|---|---|---|
| A desk phone blind-transfers with its transfer key | U | `refer_test.go` : `TestRefer_BlindRunsSameTransfer` | 5.2 |
| | E | `TestCallControl_SipuaBlindRefer` | 5.5 |
| A desk phone completes an announced transfer | U | `TestRefer_AttendedReplacesRehomes` | 5.2 |
| | I | `TestRehome_UsageContinuousAcrossMerge` | 5.2 |
| | E | `TestCallControl_SipuaAttendedReferReplaces` | 5.5 |
| A REFER to a number the extension may not dial | U | `TestRefer_RefusedTargetDeclined` | 5.2 |
| | E | `TestCallControl_ReferClassRefusedDeclined` | 5.5 |
| A REFER naming another tenant's call | U | `TestRefer_ForeignReplacesRefused` | 5.2 |

### Requirement: No call-control failure drops a conversation

| Scenario | Tier | Test | Task |
|---|---|---|---|
| A step fails before anything changed | U | `TestBlind_FirstStepTimeoutNothingChanged` (fake gateway timeout) | 2.3 |
| The target answered during an event-stream gap | U | `reconcile_test.go` : `TestReconcile_BlindTargetUpNotInBridgeCompletes` | 5.3 |
| | E | `TestCallControl_WebsocketGapTargetAnswered` (`E2E_DISRUPTIVE=1`) | 5.5 |
| The engine restarts with calls on hold and in consultation | U | `TestReconcile_EngineRestartLostReleasesCapacity` | 5.3 |
| | E | `TestCallControl_EngineRestartHeldAndConsulting` (`E2E_DISRUPTIVE=1`) | 5.5 |
| The application restarts mid-consultation | U | `startup_sweep_test.go` *(existing)* : `TestStartupSweep_ClosesOpenOperationsLost` | 1.4 |
| | E | `TestCallControl_AppRestartMidConsultNoAtsaResidue` | 5.5 |

## telephony-core/call-lifecycle (modified)

### Requirement: Per-participant, per-second usage while connected

| Scenario | Tier | Test | Task |
|---|---|---|---|
| Continuous ticking with no duplication *(kept)* | U | `usage_test.go` *(existing)* | — |
| Time on hold is counted | U | `TestUsage_HoldCountedSixtyTicks` | 1.1 |
| | I | `TestHoldResume_UsageUnbrokenAcrossHold` | 1.2 |
| A transferee's usage is unbroken across a transfer | I | `TestBlind_UsageContinuousTransfereeNoDuplicate` | 2.3 |
| | E | `TestCallControl_BlindToExtension` (usage rows) | 2.7 |

### Requirement: Call ends when the last connected participant leaves

| Scenario | Tier | Test | Task |
|---|---|---|---|
| Either party hangs up *(kept)* | U | `transitions_test.go` *(existing)*, plus `TestEndDecision_TwoPartyHangupEnds` | 1.1 |
| One party hanging up releases the other *(kept)* | U, E | existing tests *(existing)*, plus the full e2e suite at 1.7 | 1.7 |
| A held party keeps the call alive | U | `TestEndDecision_HeldPartyKeepsCall` | 1.1 |
| A transferee waiting for a target keeps the call alive | U | `TestEndDecision_PendingTargetKeepsCall` | 2.1 |
| An emergency call is not ended by a call-control timer | U | `TestEndDecision_EmergencyNeverByTimer` | 1.1 |

## pbx-core/call-control

### Requirement: Call control is offered through the public API to a call's parties and to tenant supervisors

| Scenario | Tier | Test | Task |
|---|---|---|---|
| A party controls their own call | U | `callcontrol_test.go` : `TestAuthorize_LivePartyMayControl` | 1.5 |
| | W | `TestHoldCall_PartyOK` | 1.5 |
| | R | `call-controls.rig.spec.ts` : `"hold and resume between two browser phones"` | 1.7 |
| A colleague who is not on the call cannot control it | W | `TestHoldCall_NonPartyNotFoundSameAsUnknown` | 1.5 |
| A supervisor controls a call they are not on, and it is audited | I | `callcontrol_integration_test.go` : `TestCallControl_SupervisorAuditedOnce` | 1.5 |
| Another tenant's call is invisible | I | `TestCallControl_ForeignCallNotFound` | 1.5 |
| A role without the permission is refused | U | `TestDefaultPermissions_CallControlMatrix` (identity) | 1.5 |
| | W | `TestHoldCall_NoPermissionText` | 1.5 |

### Requirement: A destination is resolved inside the tenant like a dialled number

| Scenario | Tier | Test | Task |
|---|---|---|---|
| Transfer to an extension by its number | U | `TestResolveTransfer_NumberToExtension` | 2.2 |
| An unknown or foreign destination | I | `TestResolveTransfer_DeletedOrForeignNotFound` | 2.2 |
| A consultation with voicemail, a queue or a flow is refused | W | `TestStartConsult_ApplicationKindRefusalText` | 3.3 |
| A transfer to oneself is refused | U | `TestResolveTransfer_SelfRefused` | 2.2 |
| No transfer during a conference | U | `TestBlind_ConferenceRefused` | 2.1 |
| | W | `TestBlindTransfer_ConferenceRefusalText` | 2.5 |

### Requirement: Call-control refusals carry stated codes and texts

| Scenario | Tier | Test | Task |
|---|---|---|---|
| A hold of a party already held from the phone | W | `TestResumeCall_PhoneHoldRefusalText` | 1.5 |
| A swap before the target answers | W | `TestSwapConsult_BeforeAnswerRefusalText` | 3.3 |
| Two people change the call at once | U | `TestCallControl_RaceAborted` | 1.5 |
| | W | `TestCallControl_AbortedText` | 1.5 |
| The engine is not ready | W | `TestCallControl_UnavailableText` (readiness false) | 1.5 |
| | C | `CallControls.test.tsx` : it `"shows the unavailable text and keeps the call connected"` | 1.6 |
| *(all texts)* | W | `TestCallControl_RefusalTableMatchesDesign` (table-driven over design D12) | 1.5, 2.5, 3.3, 4.3 |

### Requirement: Repeating a control request does not repeat the action

| Scenario | Tier | Test | Task |
|---|---|---|---|
| A retried blind transfer | I | `TestBlindTransfer_RequestIDReturnsFirstAnswer` (target rung once) | 2.5 |
| Complete sent twice | U | `TestConsult_CompleteIdempotentNoSecondEvent` | 3.2 |
| | W | `TestCompleteTransfer_Twice` | 3.3 |
| Hold sent twice | U | `TestHold_AlreadyAPIHeldReturnsSameOperation` | 1.4 |
| | W | `TestHoldCall_TwiceSameOperation` | 1.5 |

### Requirement: A person sees their own live calls with their control state

| Scenario | Tier | Test | Task |
|---|---|---|---|
| A browser-phone call appears with the person's own participant | W | `TestListMyCalls_SelfParticipantNoEngineID` | 1.5 |
| | R | `"browser phone call is listed as mine"` | 1.7 |
| Someone else's call is not listed | I | `TestListMyCalls_ExcludesColleaguesCalls` | 1.5 |
| An open consultation is visible | W | `TestGetLiveCall_ConsultingOperationShown` | 3.3 |

### Requirement: Transfer targets show who is available

| Scenario | Tier | Test | Task |
|---|---|---|---|
| Availability follows the extension's state | I | `transfer_targets_integration_test.go` : `TestTransferTargets_AvailabilityMatrix` | 2.5 |
| A change shows within 3 seconds | E | `TestCallControl_TargetAvailabilityWithin3s` | 2.7 |
| | C | `TransferDialog.test.tsx` : it `"refreshes availability every 2 seconds while open"` | 2.6 |
| Only the tenant's own entries | I | `TestTransferTargets_TenantOnly` | 2.5 |

## pbx-core/call-placement (added)

### Requirement: An external number reached by transfer or by adding a party is screened like a placed call

| Scenario | Tier | Test | Task |
|---|---|---|---|
| A transfer to a number outside the transferor's class | I | `transfer_screening_integration_test.go` : `TestTransferScreening_ClassRefusedNoLegReserved` | 2.2 |
| | E | `TestCallControl_BlindExternalClassRefusedCallUntouched` | 2.7 |
| A transfer while outbound calling is suspended | I | `TestTransferScreening_FraudSuspendedRefused` | 2.2 |
| An unapproved trial cannot transfer to a paid destination | I | `TestTransferScreening_UnapprovedTrialRefused` | 2.2 |
| A transfer to an emergency number is never refused | I | `TestTransferScreening_EmergencyBypassesEverything` | 2.2 |
| | U | `archtest` *(existing)*: `BypassScreening` set only in `pbx/application` | 2.2 |
| No trunk channel is free | I | `TestTransferScreening_TrunkFullResourceExhausted` | 2.2 |
| The transferred caller's number is not presented | U | `TestTransferPresentation_TransferorIdentityNotCaller` | 2.2 |
| | E | `TestCallControl_BlindExternalPresentsTransferorIdentity` (carrier simulator reads `From`/`P-Asserted-Identity`) | 2.7 |

### Requirement: An external transfer leg is rated and released on its own

| Scenario | Tier | Test | Task |
|---|---|---|---|
| Only the external leg's time is rated | I | `TestTransferSpend_OnlyExternalLegRated` | 2.4 |
| | E | `TestCallControl_BlindExternalSpendFromLegAnswer` | 2.7 |
| A cancelled external consultation frees its trunk channel | I | `TestTransferLeg_ReleasedWhenParticipantLeaves` | 2.4 |
| | E | `TestCallControl_ConsultExternalCancelledFreesChannel` | 3.5 |

## console/call-controls

### Requirement: In-call controls follow the call's server state

| Scenario | Tier | Test | Task |
|---|---|---|---|
| Hold and resume from the browser phone | C | `CallControls.test.tsx` : it `"hold then resume follow the server state with a timer"` | 1.6 |
| | B | `call-controls.spec.ts` : `"hold and resume"` | 1.6 |
| | R | `"hold and resume between two browser phones"` | 1.7 |
| A desk-phone hold is shown without Resume | C | it `"shows On hold from the phone without Resume"` | 1.6 |
| The browser phone never sends a SIP hold | C | `client.test.ts` *(existing file)* : it `"never calls SIP.js hold or refer"` | 1.6 |

### Requirement: The transfer dialog shows who is available and offers both kinds of transfer

| Scenario | Tier | Test | Task |
|---|---|---|---|
| Pick an available colleague and transfer now | C | `TransferDialog.test.tsx` : it `"transfer now on an available colleague"` | 2.6 |
| | B | `"blind transfer from the picker"` | 2.6 |
| | R | `"browser to browser blind transfer"` | 2.7 |
| Availability changes while the dialog is open | C | it `"refreshes availability every 2 seconds while open"` | 2.6 |
| Talk first is not offered for a queue | C | it `"disables Talk first for queues, flows and voicemail with the reason"` | 3.4 |
| Transfer to a typed external number | C | it `"offers a typed number as a destination"` | 2.6 |
| | B | `"blind transfer to a typed number"` | 2.6 |

### Requirement: The consultation panel drives an announced transfer

| Scenario | Tier | Test | Task |
|---|---|---|---|
| Consult, swap and complete | C | `ConsultPanel.test.tsx` : it `"consult, swap twice and complete"` | 3.4 |
| | B | `"announced transfer"` | 3.4 |
| | R | `"browser consult, swap and complete"` | 3.5 |
| The target does not answer | C | it `"returns to the caller with the didn't-answer text"` | 3.4 |
| The caller hangs up during the consultation | C | it `"shows the caller hung up text"` | 3.4 |

### Requirement: The conference list shows every party and lets the person remove one

| Scenario | Tier | Test | Task |
|---|---|---|---|
| Add a third party and remove them | C | `ConferenceList.test.tsx` : it `"adds, lists three, removes one"` | 4.4 |
| | B | `"add and remove a party"` | 4.4 |
| | R | `"browser adds and removes"` | 4.5 |
| A full conference | C | it `"disables Add person at the cap with the text"` | 4.4 |

### Requirement: Call-control refusals are shown in place and success only when real

| Scenario | Tier | Test | Task |
|---|---|---|---|
| A refused external transfer | C | `TransferDialog.test.tsx` : it `"shows the refusal as an alert and stays open"` | 2.6 |
| | B | `"refused transfer stays in the dialog"` | 2.6 |
| The engine is unavailable | C | it `"shows the unavailable text and keeps the call connected"` | 1.6 |

### Requirement: Call controls are accessible and follow permissions

| Scenario | Tier | Test | Task |
|---|---|---|---|
| Transfer by keyboard only | B | `"keyboard-only transfer"` (axe) | 5.4 |
| State changes are announced | C | it `"announces Call on hold in the live region"` | 1.6 |
| No permission, no control | C | it `"hides Hold, Transfer and Add person without call.control"` | 1.6 |
| | R | `"a role without call.control sees no controls"` | 5.4 |

## Owner and staging steps (not automated)

| What | Tier | Task |
|---|---|---|
| AC-03.2 matrix on real handsets (browser, the owner's baresip, a Yealink, Grandstream or Fanvil if available): hold, blind, announced, conference, the desk-phone hold key and the transfer key, both directions | A | 6.2 |
| The same with a real carrier caller and an external target on staging, with the spend ledger checked | S | 6.2 |

## Gaps (with reasons)

- **Reports does not show why a participant left** ("transferred"). The
  participants and seconds are correct, and a disposition is
  `reporting-cdr-ledger`'s (D-92). An I test pins the participant rows.
- **App restart closes operations but not call rows.** This is an
  existing PROGRESS gap (pbx-queues 3.7). FL-04 decides re-adoption.
- **No tenant MOH class.** Hold uses `default` until `pbx-moh-classes`.
  E checks that MOH is audible, not which class plays.
- **Ring groups and conference rooms as targets** are not testable until
  those kinds ship. The registry refusal is tested instead
  (`TestResolveTransfer_DisabledKindNotFound`, 2.2).

## Results

*(Appended by each gate task: command, date, pass and fail counts, and
the commit on the rig.)*
