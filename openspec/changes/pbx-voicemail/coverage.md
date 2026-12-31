# Coverage: pbx-voicemail

This is the test plan written at propose time (D-93, `docs/TESTING.md`
§8). Every `#### Scenario` in this change's delta specs is mapped below:
`specs/pbx-core/voicemail/spec.md` (new),
`specs/platform/recording-storage/spec.md` (new) and
`specs/pbx-core/call-flows/spec.md` (modified). Each row names the tiers
that prove the scenario and the test each tier will contain. Tests are
written red before the task that makes them pass. The test name is the
contract, and the file is where it lives. *(new)* marks a file that does
not exist today.

**Tiers**

| Tier | What runs, and how |
|---|---|
| U | Go unit (`mise exec -- make test`), or console vitest on a pure function |
| I | Go integration, `//go:build integration`, **only on `atsapbx_test_claude`**: `cd api && DATABASE_URL=…/atsapbx_test_claude ENGINE_DATABASE_URL=postgres://asterisk_engine:…/atsapbx_test_claude go test -tags integration -p 1 ./...` |
| W | wire: the Connect handler over `httptest` (`api/internal/pbx/rpc/voicemail_handler_test.go` *(new)*); the media route in `api/internal/recordingstore/media_handler_test.go` *(new)* |
| E | Go e2e, `//go:build e2e`, on the rig after `mise exec -- make rig-restore`, under the rig lock; `api/internal/pbx/e2e/voicemail_test.go` *(new)* |
| C | console component (vitest + Testing Library + MSW) |
| B | Playwright `e2e` project, mocked transport (`console/e2e/*.spec.ts`); imports `test` from `./support/test` (axe, D-103) |
| R | Playwright `integration` project on the real API (`console/e2e/*.rig.spec.ts`); same import rule |
| A | UAT in `docs/uat/voicemail.md` *(new, task 7.1)* with handsets. Phones 1001/1002 need the owner's consent and are restarted afterwards; automated runs use spare ports 5090+ |

**Test-name conventions for new Go tests**

| File (`api/internal/pbx/domain/`) | Test names |
|---|---|
| `voicemail_mailbox_test.go` *(new)* | `TestMailboxConfig_*`, `TestVoicemailSettings_*` |
| `voicemail_pin_test.go` *(new)* | `TestValidatePin_*`, `TestPinAttempt_*` |
| `voicemail_deposit_test.go` *(new)* | `TestBuildDeposit_*`, `TestDepositSession_*` |
| `voicemail_retrieval_test.go` *(new)* | `TestRetrievalStep_*`, `TestMatchVoicemailCode_*` |
| `voicemail_access_test.go` *(new)* | `TestVoicemailAccess_*`, `TestMessageFolder_*`, `TestEmailLinkExpired_*` |
| `voicemail_notice_test.go` *(new)* | `TestNoticeRecipients_*`, `TestNoticeText_*`, `TestNotifyBackoff_*`, `TestRetentionDue_*` |
| `destination_test.go`, `queue_config_test.go` | `TestDestinationRegistry_Voicemail*`, `TestQueueConfig_VoicemailOverflow*` |

Recording store (`api/internal/recordingstore/`, all *(new)*):

| File | Test names | Tier |
|---|---|---|
| `recordingstoretest/contract.go` | `RunBackendContract` (sub-tests `AtomicPut`, `RangedGet`, `Stat`, `DeleteIsIdempotent`, `ListByPrefix`, `NotFound`), called by each adapter's test | U (`local`; `recording-store-s3` reuses it for `s3`) |
| `envelope/envelope_test.go`, `envelope/fuzz_test.go` | `TestEnvelope_*`, `FuzzEnvelopeHeader` | U |
| `local/local_test.go` | `TestLocal_Contract`, `TestLocal_*` | U |
| `postgres/*_integration_test.go` | `TestTenantKeys_*`, `TestHandoffStore_*` | I |
| `keys/keyring_test.go`, `keys/rewrap_integration_test.go` | `TestKeyring_*`, `TestKekStartupCheck_*`, `TestRewrap_*` | U, I |
| `handoff/handoff_test.go`, `handoff/*_integration_test.go` | `TestHandoff_*`, `TestSweep_*` | U, I |
| `token_test.go`, `media_handler_test.go` | `TestMediaToken_*`, `TestMediaRoute_*` | U, W |
| `api/internal/archtest/boundary_test.go` | `TestRecordingStoreImportsNoContext` (each of pbx, telephony, identity, reporting and licensing is reported) | U |

Go e2e: `api/internal/recordingstore/e2e/handoff_test.go` *(new)*. The
`s3`, bring-your-own-bucket and endpoint-rule tests are planned in
`recording-store-s3/coverage.md`.

On the telephony side: `api/internal/telephony/application/voicemail_session_test.go`
*(new)* as `TestVoicemailRunner_*`, and `noanswer_fallback_test.go`
*(new)* as `TestNoAnswerFallback_*`, over the fake ARI.

Integration files (`api/internal/pbx/`): `postgres/voicemail_store_integration_test.go`,
`application/mailboxes_integration_test.go`, `voicemail_deposit_integration_test.go`,
`voicemail_messages_integration_test.go`, `voicemail_mwi_integration_test.go`,
`voicemail_retrieval_integration_test.go`, `voicemail_notifier_integration_test.go`,
`voicemail_retention_integration_test.go`, `voicemail_recovery_integration_test.go`
(all *(new)*), and the existing `flows_integration_test.go`,
`queues_integration_test.go`, `service_integration_test.go`.

**Unit-test placement (F5 rule).** Untagged unit tests MUST NOT live in
`pbx/application` or `pbx/postgres`: those packages hold only
`//go:build integration` tests. Pure logic is in `pbx/domain` or
`pbx/ivrflow`. Where a row says U, the file is in `domain`, `ivrflow` or
`telephony/application`.

**Console specs** `voicemail.spec.ts` and `voicemail.rig.spec.ts`
*(new)*, plus additions to `flows.spec.ts`, `flows.rig.spec.ts`,
`queues.spec.ts`; component tests in `console/src/features/voicemail/`
*(new)*: `voicemail.test.tsx`, `mailbox-settings.test.tsx`,
`mailbox-admin.test.tsx`; and additions to
`console/src/features/flows/editor.test.tsx` and
`console/src/features/queues/queues.test.tsx`.

**Scenario count: 98.** (Two console rows added at 0.1 review.)

| Spec | Requirements | Scenarios |
|---|---|---|
| voicemail | 13 | 68 |
| recording-storage | 5 | 17 |
| call-flows: new or changed | 2 | 5 |
| call-flows: unchanged inside the modified requirements | 2 | 8 |

The 8 unchanged scenarios are proven by the archived
`pbx-ivr-flow-graph` and `pbx-queues` tests and are listed at the end as
regression rows. Every scenario has at least one automated tier. Every
UI-visible scenario has a C row and a B or R row.

## Requirement: Every extension has a mailbox configured through the public API

| Scenario | Tier | Test (file : name) | Task |
|---|---|---|---|
| A new extension has a mailbox | I | `mailboxes_integration_test.go` : `TestCreateExtension_CreatesItsMailboxInTheSameTransaction` (a refused extension create leaves no mailbox) | 1.2 |
| | W | `voicemail_handler_test.go` : `TestListMailboxes_Wire` (number, name, counts, `pin_set`, no hash or endpoint field) | 1.4 |
| | R | `voicemail.rig.spec.ts` : `"voicemail: an administrator sees a mailbox for every extension"` | 1.5 |
| Extensions that existed before voicemail have mailboxes | I | `voicemail_store_integration_test.go` : `TestMigration0036_BackfillsOneMailboxPerExtension` (down then up is idempotent) | 1.2 |
| The owner sets where notices are sent | I | `TestUpdateMailbox_OwnerSetsNotifyEmailAndItIsAudited` | 1.3 |
| | C | `mailbox-settings.test.tsx` : it `"saves the notify email and shows what the server returned"` | 1.5 |
| | B | `voicemail.spec.ts` : `"voicemail: the owner sets a notify email"` | 1.5 |
| The owner cannot change the limits | U | `voicemail_access_test.go` : `TestVoicemailAccess_OwnerMayChangeOnlyNotifyEmail` | 1.1 |
| | W | `TestUpdateMailbox_OwnerChangingLimitsIsPermissionDenied` | 1.4 |
| A value outside its range is refused | U | `TestMailboxConfig_RangesAndRefusalTexts` (10, 600, 9, 601; 10, 1000 messages) | 1.1 |
| | W | `TestUpdateMailbox_OutOfRangeIsInvalidArgumentWithText` | 1.4 |
| | C | `mailbox-admin.test.tsx` : it `"keeps the dialog open with 'Between 10 and 600 seconds'"` | 1.5 |
| A retention outside its range is refused | U | `TestVoicemailSettings_Ranges` | 1.1 |
| | W | `TestUpdateVoicemailSettings_RetentionOutOfRange` | 1.4 |
| | B | `voicemail.spec.ts` : `"voicemail: a retention of 3 days is refused in the dialog"` | 1.5 |
| Deleting an extension deletes its mailbox | I | `TestDeleteExtension_CascadesMailboxMessagesAndQueuesAudioForPurge` (audit rows `extension_deleted`) | 3.2 |
| Mailboxes are isolated per tenant | I | `voicemail_store_integration_test.go` : `TestMailboxStore_RLSHidesOtherTenants`; `TestMailboxStore_CompositeFKRefusesOtherTenantsExtension`; `TestMailboxStore_EngineRoleReadsNothing` | 1.2 |
| | W | `TestGetMailbox_OtherTenantIsNotFound` | 1.4 |

## Requirement: A phone PIN protects each mailbox

| Scenario | Tier | Test (file : name) | Task |
|---|---|---|---|
| An easy PIN is refused | U | `voicemail_pin_test.go` : `TestValidatePin_RefusesRunsRepeatsExtensionAndLength` (1234, 4321, 0000, the extension number, 3 and 11 digits; accepts 4–10 non-trivial) | 1.1 |
| | W | `TestSetPhonePin_EasyPinIsInvalidArgumentWithText` | 1.4 |
| | C | `mailbox-settings.test.tsx` : it `"shows 'Use 4–10 digits that are not easy to guess' in the PIN dialog"` | 1.5 |
| | R | `voicemail.rig.spec.ts` : `"voicemail: an easy PIN is refused and a good one is saved"` | 1.5 |
| A PIN is never shown again | I | `TestSetPhonePin_StoresArgon2idAndAuditRedactsValue` (hash verifies; audit before/after has `[redacted]`; no log line contains the PIN) | 1.3 |
| | W | `TestGetMailbox_HasPinSetAndNoPinOrHashField` (reflection over the response type) | 1.4 |
| A member cannot set someone else's PIN | W | `TestSetPhonePin_NonOwnerAgentIsPermissionDenied` | 1.4 |
| Three wrong PINs end the call | U | `voicemail_retrieval_test.go` : `TestRetrievalStep_ThirdWrongPinHangsUpPinFailed` | 5.1 |
| | E | `voicemail_test.go` : `TestVoicemail_ThreeWrongPinsEndTheCall` | 5.4 |
| Repeated failures lock the PIN | U | `TestPinAttempt_FiveIn15MinutesLocksAndLockLooksLikeWrongPin` | 1.1 |
| | I | `voicemail_retrieval_integration_test.go` : `TestVerifyPin_LockWindowIsOneConditionalUpdate` (two concurrent failures count twice; after 15 min unlocks) | 5.3 |
| | C | `mailbox-settings.test.tsx` : it `"shows the PIN as locked"` | 1.5 |
| An administrator resets a locked PIN | I | `mailboxes_integration_test.go` : `TestSetPhonePin_AdminResetClearsLockAndFailuresAndAuditsRedacted` (the new PIN verifies at once) | 1.3 |
| | W | `TestSetPhonePin_AdminOnLockedExtensionSavesAndUnlocks` | 1.4 |
| | C | `mailbox-admin.test.tsx` : it `"resets a locked PIN and shows it set and unlocked"` | 1.5 |

## Requirement: A caller leaves a message after the greeting

| Scenario | Tier | Test (file : name) | Task |
|---|---|---|---|
| A caller hears the unavailable greeting and leaves a message | U | `voicemail_deposit_test.go` : `TestBuildDeposit_UnavailableGreetingThenBeepThenRecord` | 3.1 |
| | U | `voicemail_session_test.go` : `TestVoicemailRunner_AnswerPlayRecordDeliversRecordingFinished` | 3.3 |
| | I | `voicemail_deposit_integration_test.go` : `TestDeposit_InsertsNewRowAndOutboxEventWithIdsOnly` | 3.2 |
| | E | `TestVoicemail_UnansweredCarrierCallLeavesAMessage` (row, outbox event) | 3.8 |
| A caller who reached a busy extension hears the busy greeting | U | `TestBuildDeposit_BusyGreetingWhenBusy` | 3.1 |
| | E | `TestVoicemail_BusyExtensionPlaysBusyGreeting` | 3.8 |
| A temporary greeting overrides the others while set | U | `TestBuildDeposit_TemporaryGreetingOverridesUnavailableAndBusy`; `TestBuildDeposit_RemovedTemporaryFallsBackToKindGreeting` | 3.1 |
| | I | `voicemail_messages_integration_test.go` : `TestDeleteMailboxGreeting_TemporaryQueuesAudioAndRestoresKindGreeting` | 4.2 |
| | C | `mailbox-settings.test.tsx` : it `"flags the temporary greeting as overriding and deletes it"` | 4.5 |
| | E | `TestVoicemail_TemporaryGreetingOverridesBusy` | 5.4 |
| Without a greeting the name is used | U | `TestBuildDeposit_NameThenIsUnavailableWhenNoGreeting`; `TestBuildDeposit_NameThenIsBusyWhenNoBusyGreeting` (LLD-03 §3.4 test U1) | 3.1 |
| Without a greeting or a name the number is spoken | U | `TestBuildDeposit_NumberSpokenAsDigitsWhenNothingRecorded` | 3.1 |
| | E | `TestVoicemail_UnansweredCarrierCallLeavesAMessage` (playbacks observed: `vm-theperson`, digits, `vm-isunavail`) | 3.8 |
| The greeting can be skipped | U | `TestDepositSession_HashDuringGreetingStopsPlaybackAndBeeps` | 3.1 |
| | U | `TestVoicemailRunner_StopPlaybackOnDigit` | 3.3 |
| A message shorter than 2 seconds is discarded | U | `TestDepositSession_UnderTwoSecondsIsDiscarded` | 3.1 |
| | I | `TestDeposit_UnderTwoSecondsStoresNothingAndDeletesAudio` (LLD-03 §3.4 test I1) | 3.2, 3.4 |
| | E | `TestVoicemail_ShortMessageIsDiscarded` | 3.8 |
| A caller who hangs up during the greeting leaves nothing | U | `TestVoicemailRunner_HangupDuringGreetingNeverRecords` | 3.3 |
| | I | `TestDepositSession_CallerLeftBeforeBeepWritesNoEvent` | 3.4 |
| Recording stops at the maximum length | U | `TestBuildDeposit_RecordUsesMailboxMaxSeconds` | 3.1 |
| | U | `TestVoicemailRunner_RecordingFinishedAtMaxHangsUp` | 3.3 |
| A full mailbox is announced | U | `TestBuildDeposit_FullMailboxPlaysFullAndHangsUp` | 3.1 |
| | I | `TestDeposit_FullMailboxRefusedAndCallEndsVoicemailFull` | 3.4 |
| Two callers race for the last place | I | `TestDeposit_TwoConcurrentIntoLastPlaceStoreExactlyOne` (LLD-03 §3.4 test I3) | 3.2 |

## Requirement: An extension call that is not answered goes to the extension's mailbox

| Scenario | Tier | Test (file : name) | Task |
|---|---|---|---|
| No answer reaches the mailbox | U | `noanswer_fallback_test.go` : `TestNoAnswerFallback_TimeoutContinuesToVoicemailUnavailable` | 3.5 |
| | I | `service_integration_test.go` : `TestResolveInbound_DIDToExtensionCarriesNoAnswerWhenMailboxEnabled` (`RingSeconds` 20) | 3.5 |
| | E | `TestVoicemail_UnansweredCarrierCallLeavesAMessage` | 3.8 |
| A busy extension reaches the mailbox with the busy greeting | U | `TestNoAnswerFallback_Busy486UsesBusyGreeting` | 3.5 |
| | E | `TestVoicemail_BusyExtensionPlaysBusyGreeting` | 3.8 |
| An extension with no phone registered reaches the mailbox at once | U | `TestNoAnswerFallback_UnreachableGoesStraightToVoicemail` | 3.5 |
| | I | `TestResolveInbound_UnregisteredExtensionWithMailboxResolvesVoicemail` | 3.5 |
| A disabled mailbox keeps today's behaviour | I | `TestResolveInbound_DisabledMailboxCarriesNoFallback` | 3.5 |
| | E | `TestVoicemail_DisabledMailboxEndsUnansweredAsBefore` | 3.8 |
| A flow's extension destination falls back to the mailbox | I | `TestIVRResolve_ExtensionResolutionCarriesNoAnswer` | 3.5 |
| | U | `TestNoAnswerFallback_IVRExtensionLegFallsBack` | 3.5 |

The caller hanging up while ringing is `TestNoAnswerFallback_CallerHangupWhileRingingLeavesNothing` (U, 3.5).

## Requirement: A queue can send waiting callers to a mailbox

| Scenario | Tier | Test (file : name) | Task |
|---|---|---|---|
| The maximum wait ends in a mailbox | U | `queue_config_test.go` : `TestQueueConfig_VoicemailOverflowAccepted` | 3.1 |
| | E | `TestVoicemail_QueueMaxWaitEndsInMailbox` (`EXITWITHTIMEOUT` row, message stored) | 3.8 |
| | C | `queues.test.tsx` : it `"offers Voicemail in the overflow picker"` | 3.7 |
| | B | `queues.spec.ts` : `"queues: overflow to a mailbox is saved"` | 3.7 |
| A queue's mailbox destination must exist | I | `queues_integration_test.go` : `TestSaveQueue_MissingOrOtherTenantMailboxRefusedNamingField` | 3.4 |

## Requirement: A message being left survives a restart

| Scenario | Tier | Test (file : name) | Task |
|---|---|---|---|
| The application restarts during a message | I | `voicemail_recovery_integration_test.go` : `TestRecovery_FinishedRecordingWithoutRowIsDeposited` (a `recording` hand-off left by a restart; ≥ 2 s stored, < 2 s discarded) | 3.6 |
| | E | `TestVoicemail_AppRestartDuringMessageStoresIt` (FL-04 = end calls; LLD-03 §3.4 test E3) | 3.8 |
| A replayed recording is stored once | I | `TestRecovery_ReplayIsIdempotentOnStorageKey` | 3.6 |

The "storage unavailable is never announced" rule is covered by
`TestVoicemailRunner_StoreErrorStillPlaysNothingToCaller` (U, 3.3) and
by the recording-storage rows "Unreachable storage keeps the recording
until it can be stored" below. LLD-03 §3.4 test E2 (object store
stopped) is `TestVoicemail_StorageDownDuringMessageStoresItLater` (E,
3.8) on `local` (and on MinIO in `recording-store-s3`).

## Requirement: The owner reads and manages messages in the console

| Scenario | Tier | Test (file : name) | Task |
|---|---|---|---|
| The owner sees new and saved messages | I | `voicemail_messages_integration_test.go` : `TestListVoicemails_FolderFilterNewestFirst` | 4.2 |
| | W | `TestListVoicemails_Wire` | 4.4 |
| | C | `voicemail.test.tsx` : it `"lists New and Saved with caller, time and length"` (LLD-03 §3.4 test C) | 4.5 |
| | R | `voicemail.rig.spec.ts` : `"voicemail: the owner sees the message left on the rig"` | 4.5 |
| The owner plays a message in the browser | U | `voicemail_token_test.go` : `TestMediaToken_SignVerifyExpiryScopeAndOpaque` (`recordingstore/token_test.go`) | 4.1 |
| | W | `recordingstore/media_handler_test.go` : `TestMediaRoute_ValidTokenStreamsDecryptedWavWithRange` | 4.2 |
| | C | `voicemail.test.tsx` : it `"plays through an audio element and re-mints an expired URL"` | 4.5 |
| | R | `voicemail.rig.spec.ts` : `"voicemail: the owner plays a message"` (audio element reaches `canplay`) | 4.5 |
| Saving and marking new move a message | U | `voicemail_access_test.go` : `TestMessageFolder_Transitions` | 4.1 |
| | I | `TestMarkVoicemail_MovesFolderEmitsEventAndPublishesMWI` | 4.2, 4.3 |
| | B | `voicemail.spec.ts` : `"voicemail: save and mark new move the message"` | 4.5 |
| Deleting asks for confirmation | I | `TestDeleteVoicemail_RemovesRowQueuesAudioAndAuditsUser` | 4.2 |
| | C | `voicemail.test.tsx` : it `"deletes only after the confirm dialog"` | 4.5 |
| | R | `voicemail.rig.spec.ts` : `"voicemail: delete with confirmation"` | 4.5 |
| A message link opens the message | W | `TestGetVoicemail_Wire` | 4.4 |
| | B | `voicemail.spec.ts` : `"voicemail: /voicemail/:id opens the message after sign-in"` | 4.5 |
| | R | `voicemail.rig.spec.ts` : `"voicemail: the link from the Mailpit notice opens the message"` | 6.4 |
| An expired message link says so | U | `TestEmailLinkExpired_UsesTenantDays` | 4.1 |
| | C | `voicemail.test.tsx` : it `"shows 'This link has expired; open Voicemail'"` | 4.5 |
| | B | `voicemail.spec.ts` : `"voicemail: an expired link says so"` | 6.4 |
| A deleted message's URL stops playing | W | `TestMediaRoute_TamperedExpiredOrDeletedIsNotFound` | 4.2 |
| Voicemail is not offered to a member without an extension | C | `voicemail.test.tsx` : it `"is not in the navigation without an owned extension"` | 1.5 |
| | B | `voicemail.spec.ts` : `"voicemail: an agent with no extension sees no mailbox"` | 1.5 |

## Requirement: Listening to someone else's voicemail needs permission and a reason

| Scenario | Tier | Test (file : name) | Task |
|---|---|---|---|
| An administrator without a reason is refused | U | `TestVoicemailAccess_NonOwnerNeedsReadAnyAndReason` | 4.1 |
| | W | `TestGetVoicemailPlaybackURL_NonOwnerWithoutReasonIsInvalidArgument` (LLD-03 §3.4 test W) | 4.4 |
| | C | `voicemail.test.tsx` : it `"asks for a reason before Listen"` | 4.5 |
| An administrator with a reason is audited | I | `TestGetVoicemailPlaybackURL_ReasonWritesOneAuditRow` (owner play writes none) | 4.2 |
| | C | `voicemail.test.tsx` : it `"sends the reason with Listen and plays"` | 4.5 |
| | R | `voicemail.rig.spec.ts` : `"voicemail: the administrator listens with a reason and it is audited"` | 4.5 |
| A supervisor cannot listen | W | `TestListVoicemails_SupervisorNonOwnerIsPermissionDenied` | 4.4 |
| Another tenant's message is not found | I | `TestVoicemailMessages_RLSOtherTenantIsNotFound` (LLD-03 §3.4 test I2) | 4.2 |
| | W | `TestGetVoicemail_OtherTenantIsNotFound` | 4.4 |

## Requirement: A phone's message lamp shows waiting messages

| Scenario | Tier | Test (file : name) | Task |
|---|---|---|---|
| A new message lights the lamp | I | `voicemail_mwi_integration_test.go` : `TestMWI_DepositPublishesCountsAfterCommit` (fake publisher; never inside the transaction) | 4.3 |
| | E | `TestVoicemail_DepositSetsEngineMailboxCounts` (ARI `GET /mailboxes/vm_<hex>`) | 4.6 |
| | A | `voicemail.md` step 3: the lamp on handset 1001 lights (OWNER STEP) | 7.1 |
| The last new message read turns the lamp off | I | `TestMWI_SaveAndDeletePublishZeroNew` | 4.3 |
| | E | `TestVoicemail_SavingClearsNewCount` | 4.6 |
| A missed update is corrected | I | `TestMWIReconciler_RepublishesChangedMailboxesWithin60s` (publisher fails once) | 4.3 |

The projection half (the endpoint carries its mailbox) is
`TestProjector_WritesEndpointMailboxes` (I, existing
`pbx/acl/asterisk` projector tests, 4.3).

## Requirement: Messages are retrieved from a phone

| Scenario | Tier | Test (file : name) | Task |
|---|---|---|---|
| The owner hears a new message with their PIN | U | `TestRetrievalStep_PinThenOnePlaysNewestNew`; `TestRetrievalStep_PlayedToEndSaves` | 5.1 |
| | I | `TestRetrievalSession_PlayedToEndMarksSavedAndPublishesMWI` | 5.3 |
| | E | `TestVoicemail_Star97WithPinPlaysAndSaves` | 5.4 |
| The own phone may skip the PIN | U | `TestRetrievalStep_OwnPhoneWithoutPinRequirementSkipsPin` | 5.1 |
| | E | `TestVoicemail_Star97OwnPhoneNoPinWhenSettingOff` | 5.4 |
| Another phone always needs the PIN | U | `TestRetrievalStep_Star98AsksNumberThenPin` | 5.1 |
| | E | `TestVoicemail_Star98FromOtherPhoneNeedsPin` | 5.4 |
| A flow's voicemail menu asks for the mailbox | I | `flows_integration_test.go` : `TestIVRResolve_VoicemailMainReturnsRetrievalSession` | 5.3 |
| | E | `TestVoicemail_FlowVoicemailMenuAsksForMailbox` | 5.4 |
| Deleting from the phone | U | `TestRetrievalStep_SevenDeletesAndPlaysNext` (LLD-03 §3.4 test U2) | 5.1 |
| | E | `TestVoicemail_Star97SevenDeletes` | 5.4 |
| A greeting is recorded by phone | U | `TestRetrievalStep_OptionsRecordAcceptReRecordCancel` | 5.1 |
| | I | `TestRetrievalSession_GreetingReplaceQueuesOldAudio` | 5.3 |
| A temporary greeting is recorded and removed by phone | U | `TestRetrievalStep_OptionsFourRecordsTemporaryThenOneReRecordTwoRemoves`; `TestRetrievalStep_MainMenuWarnsWhenTemporaryGreetingSet` | 5.1 |
| | I | `TestRetrievalSession_TemporaryGreetingSaveAndRemoveQueuesAudio` | 5.3 |
| | E | `TestVoicemail_TemporaryGreetingOverridesBusy` (recorded and removed by `*97` 0 4) | 5.4 |
| The menu keys match Asterisk's defaults | U | `TestRetrievalStep_KeyMapMatchesVoiceMailMainDefaults` (table: every offered function's key; 3, 8 and folders 2–4 answer `vm-invalid`; `*`/`#` rewind and skip 3 s during playback) | 5.1 |
| | E | `TestVoicemail_Star97OptionsFiveChangesPin` | 5.4 |
| Without a PIN the phone says to use the console | U | `TestRetrievalStep_NoPinSetPlaysConsoleMessageAndHangsUp` | 5.1 |
| | E | `TestVoicemail_Star97WithoutPinPlaysConsoleMessage` | 5.4 |
| Emergency still comes first | U | `TestMatchVoicemailCode_NeverMatchesEmergencyNumbers` | 5.1 |
| | E | `TestVoicemail_EmergencyStillFirstFromSamePhone` (`112` places the emergency call) | 5.4 |

The PIN-change path is `TestRetrievalStep_ChangePinTwiceAppliesValidatePin` (U, 5.1); the `Collect` command is `TestVoicemailRunner_CollectTerminatorInterDigitAndTimeout` (U, 5.2).

## Requirement: The owner is emailed a link for each new message

| Scenario | Tier | Test (file : name) | Task |
|---|---|---|---|
| A notice arrives with a link and no audio | U | `voicemail_notice_test.go` : `TestNoticeRecipients_NotifyEmailThenOwner`; `TestNoticeText_HasLinkAndNoAudioTokenOrStorageKey` | 6.1 |
| | I | `voicemail_notifier_integration_test.go` : `TestNotifier_SendsOnceAndSetsNotifiedAt` | 6.2 |
| | E | `TestVoicemail_EmailReachesMailpitWithinSixtySeconds` (no attachment; link path `/voicemail/<id>`) | 6.4 |
| Processing a message twice sends one email | I | `TestNotifier_RedeliveryAndTwoWorkersSendOneEmail` | 6.2 |
| A failing mail server is retried, then given up | U | `TestNotifyBackoff_Schedule` | 6.1 |
| | I | `TestNotifier_RefusingMailerBacksOffThenMarksNotifyFailed` (fake clock) | 6.2 |
| A mailbox with nobody to notify | U | `TestNoticeRecipients_NoneIsNoRecipient` | 6.1 |
| | I | `TestNotifier_NoRecipientMarksNotifyFailed` | 6.2 |
| A full mailbox is reported once a day | I | `TestNotifier_MailboxFullTwiceInADaySendsOne` (tenant-zone date) | 6.2 |

## Requirement: Messages are kept for the tenant's retention period

| Scenario | Tier | Test (file : name) | Task |
|---|---|---|---|
| An expired message is deleted | U | `TestRetentionDue_ExpiresAtReceivedPlusDays` | 6.1 |
| | I | `voicemail_retention_integration_test.go` : `TestRetention_ExpiredRowAndAudioDeletedAuditedAndMWI` (fake clock) | 6.3 |
| Audio of a deleted extension is removed | I | `TestRetention_PurgeQueueDeletesAudioOfCascadedMessages`; `TestRetention_MissingObjectIsNotAnError` | 6.3 |
| A retention change applies to new messages | I | `TestDeposit_ExpiresAtUsesRetentionAtDepositTime` | 3.2 |

## Requirement: Voicemail never reveals engine or storage details

| Scenario | Tier | Test (file : name) | Task |
|---|---|---|---|
| Responses and events carry ids only | W | `TestVoicemailResponses_HaveNoEngineOrStorageFields` (reflection over every voicemail response message: no `name`/`path`/`key`/`endpoint`/`channel` field holding a media name) | 1.4, 4.4 |
| | I | `TestDeposit_InsertsNewRowAndOutboxEventWithIdsOnly` (payload keys) | 3.2 |
| | U | `TestNoticeText_HasLinkAndNoAudioTokenOrStorageKey` | 6.1 |
| | R | `voicemail.rig.spec.ts` : `"voicemail: no vm- name or engine path appears on any screen"` (DOM text scan) | 4.5 |

## Requirement (recording-storage): Recordings are encrypted at rest on every storage backend

| Scenario | Tier | Test (file : name) | Task |
|---|---|---|---|
| A stored voicemail is unreadable on the local disk | U | `envelope_test.go` : `TestEnvelope_RoundTripAtChunkBoundaries`; `TestEnvelope_CiphertextHasNoWavHeader` | 2.1 |
| | I | `postgres/store_integration_test.go` : `TestStore_LocalFileIsNotWavAndDecryptsThroughStore` | 2.3 |
| | E | `recordingstore/e2e/handoff_test.go` : `TestHandoff_RigRecordingStoredEncryptedSpoolGone` | 2.7 |
| An altered recording is refused | U | `TestEnvelope_FlippedBitTruncationAndReorderAreErrCorrupt` (no plaintext from the bad chunk) | 2.1 |
| | W | `media_handler_test.go` : `TestMediaRoute_CorruptObjectStopsWithText` | 4.2 |
| | C | `voicemail.test.tsx` : it `"shows 'This message's audio could not be read' when playback fails"` | 4.5 |
| A recording moved to another tenant cannot be read | U | `TestEnvelope_ObjectUnderAnotherTenantOrKeyFails` | 2.1 |
| | I | `TestTenantKeys_WrappedKeyDoesNotUnwrapForAnotherTenant` | 2.3 |

## Requirement (recording-storage): Recordings are stored in the installation's default backend and keep the backend they were written to

| Scenario | Tier | Test (file : name) | Task |
|---|---|---|---|
| A new installation stores locally with no setup | U | `local_test.go` : `TestLocal_Contract` (2.0c suite); `TestLocal_KeyCannotEscapeRoot`; `TestLocal_CrashBeforeRenameLeavesNoObject` | 2.2 |
| | I | `TestStore_DefaultIsPlatformLocalAndRowRecordsStoreRef` (reads and deletes go by the row's `store_ref`) | 2.3 |
| A default backend that cannot be used stops start-up | U | `config_test.go` : `TestRecordingStoreConfig_UnknownOrMissingFailsStart` (`s3` is unknown until `recording-store-s3`) | 2.3 |
| | I | `TestStore_StartupProbeFailureNamesBackendNotSecret` | 2.3 |

## Requirement (recording-storage): Clear audio is removed from the engine spool after hand-off

| Scenario | Tier | Test (file : name) | Task |
|---|---|---|---|
| The spool copy is removed after the message is stored | U | `handoff_test.go` : `TestHandoff_HappyPathDeletesSpoolAfterCommit` | 2.4 |
| | E | `TestHandoff_RigRecordingStoredEncryptedSpoolGone`; `TestVoicemail_UnansweredCarrierCallLeavesAMessage` (spool empty) | 2.7, 3.8 |
| A crash during the hand-off stores the message once | U | `TestHandoff_CrashAfterEachStateResumesToOneObjectOneComplete` | 2.4 |
| | I | `TestHandoff_TwoWorkersUploadOnce`; `TestRecovery_ReplayIsIdempotentOnStorageKey` | 2.4, 3.6 |
| | E | `TestHandoff_RigApiStoppedAfterUploadStoresOnce` | 2.7 |
| Unreachable storage keeps the recording until it can be stored | U | `TestHandoff_UnavailableBacksOffNeverDeletesSpoolAlertsAfter15Min` | 2.4 |
| | E | `TestVoicemail_StorageDownDuringMessageStoresItLater` (`local` unwritable) | 3.8 |
| A forgotten spool file is removed | I | `TestSweep_UnknownSpoolFileOlderThanOneHourDeleted` | 2.5 |
| An orphaned stored object is removed | I | `TestSweep_OrphanObjectOlderThan24hDeletedOwnedAndForeignKept`; `TestSweep_OwnershipQueryIsPerTenantUnderRLS` (the voicemail `KeyOwner` registered in 3.2 joins in) | 2.5, 3.2 |

The spool free-space guard is `TestHandoff_LowSpoolRefusesNewDeposit` (U, 2.4).

## Requirement (recording-storage): Playback is decrypted by the platform through short-lived links

| Scenario | Tier | Test (file : name) | Task |
|---|---|---|---|
| The browser plays through the platform, never the storage backend | U | `token_test.go` : `TestMediaToken_SignVerifyExpiryScopeAndOpaque` (TTL capped at 5 min) | 4.1 |
| | W | `TestGetVoicemailPlaybackURL_IsPlatformOriginOpaqueAndExpiring`; `TestVoicemailResponses_HaveNoEngineOrStorageFields` | 4.4 |
| | R | `voicemail.rig.spec.ts` : `"voicemail: the owner plays a message"` (request host is the console's) | 4.5 |
| A phone plays a message without leaving a clear copy | U | `voicemail_session_test.go` : `TestVoicemailRunner_StagedFileReleasedOnEveryEnding` (finish, stop, `7`, caller left, hang-up) and `stager_test.go` : `TestTmpfsMediaStager_DeadlineSweepAndCleanAll` (deadline, sweep, start-up clean-up) | 3.3 |
| | E | `TestVoicemail_Star97PlaybackLeavesNoPlayFile` | 5.4 |

## Requirement (recording-storage): The platform key can be rotated by re-wrapping every tenant key

| Scenario | Tier | Test (file : name) | Task |
|---|---|---|---|
| Rewrap moves every tenant key to the new platform key | I | `keys/rewrap_integration_test.go` : `TestRewrap_RewrapsEveryTenantKeyAuditsPerTenantRewritesNoObject` (two tenants; audit rows carry key ids only; object bytes unchanged) | 2.6 |
| | E | `recordingstore/e2e/handoff_test.go` : `TestRewrap_RigRotationKeepsRecordingPlayable` | 2.7 |
| Both platform keys decrypt during the rotation window | U | `keys/keyring_test.go` : `TestKeyring_UnwrapsByKekIDWrapsWithCurrent` | 2.1 |
| | I | `TestRewrap_BothKeksDecryptDuringWindowOnlyNewAfter` (window half: one tenant rewrapped, both tenants' recordings decrypt, new writes use the current key) | 2.6 |
| After rewrap only the new platform key is needed | I | `TestRewrap_BothKeksDecryptDuringWindowOnlyNewAfter` (after half: a keyring of the new key alone decrypts everything; a keyring of the old key alone unwraps no DEK) | 2.6 |
| | E | `TestRewrap_RigRotationKeepsRecordingPlayable` (restart without the old key) | 2.7 |
| An interrupted rewrap resumes | I | `TestRewrap_InterruptedRunResumesEachKeyOnce`; `TestRewrap_RunAfterCompletionChangesNothing`; `TestRewrap_TwoConcurrentRunsRewrapEachKeyOnce`; `TestRewrapFunctions_ReturnIdsOnlyAndClearFlag` | 2.6 |
| The old platform key cannot be dropped early | U | `TestKekStartupCheck_UnknownKekIDInUseRefusesWithIdAndCountNoKeyMaterial` | 2.6 |
| | E | `TestRewrap_RigStartWithoutOldKeyBeforeRewrapIsRefused` | 2.7 |

## Requirement (call-flows, modified): Flow nodes route to typed destinations

| Scenario | Tier | Test (file : name) | Task |
|---|---|---|---|
| A menu option goes to a mailbox **(new)** | U | `destination_test.go` : `TestDestinationRegistry_VoicemailRefParsed` | 3.1 |
| | E | `TestVoicemail_FlowOptionToMailboxDeposits` | 3.8 |
| | C | `editor.test.tsx` : it `"offers Voicemail with a mailbox chooser"` | 3.7 |
| | R | `flows.rig.spec.ts` : `"flows: publish an option to a mailbox"` | 3.7 |
| A menu option opens the voicemail menu **(new)** | U | `TestDestinationRegistry_VoicemailMainNeedsNoRef` | 3.1 |
| | E | `TestVoicemail_FlowVoicemailMenuAsksForMailbox` | 5.4 |
| | B | `flows.spec.ts` : `"flows: Voicemail menu is offered"` | 3.7 |
| A missing or disabled mailbox is refused **(new)** | I | `flows_integration_test.go` : `TestPublish_MissingDisabledOrOtherTenantMailboxRefusedNamingNode` (`FOR KEY SHARE` held) | 3.4 |
| | C | `editor.test.tsx` : it `"offers Voicemail menu without a ref, keeps an unlisted mailbox, and places mailbox refusals"` | 3.7 |
| | B | `flows.spec.ts` : `"flows: a disabled mailbox refusal stays in the dialog"` | 3.7 |
| A mailbox disabled after publish ends the call with a stated reason **(new)** | I | `TestIVRResolve_DisabledMailboxIsRefusedVoicemailUnavailable` | 3.4 |
| | U | `TestVoicemailRunner_RefusedAfterAnswerBusyToneThenHangup` | 3.3 |
| A menu option enters a second-level flow | — | regression: `pbx-ivr-flow-graph` tests stay green | — |
| A menu option enters a queue | — | regression: `pbx-queues` tests stay green | — |
| An external destination obeys the outbound policy | — | regression | — |
| An external destination refused at dial time ends the call with a stated reason | — | regression | — |

## Requirement (call-flows, modified): An object used by a flow cannot be deleted silently

| Scenario | Tier | Test (file : name) | Task |
|---|---|---|---|
| Deleting an extension whose mailbox a flow uses **(new)** | I | `flows_integration_test.go` : `TestDeleteExtension_RefusedWhileAFlowNamesItsMailbox` (`MailboxInUse` lists the flow) | 3.4 |
| | W | `TestDeleteExtension_MailboxInUseDetailNamesFlow` | 3.4 |
| Deleting an extension a flow uses | — | regression | — |
| Deleting a flow another flow enters | — | regression | — |
| Deleting a schedule a flow uses | — | regression | — |
| Deleting a queue a flow uses | — | regression | — |

## Gaps (with reasons)

- **AC-03.20 "lamp within 10 seconds" on a real desk phone** is proven
  by E against the engine's mailbox state and by A on a handset (owner
  step). If SPIKE-V2 fails, the lamp rows become "known limitation" and
  are judged with note (design D8).
- **The spool and store volumes surviving a container re-creation**
  are checked once at the slice-3 gate by hand (`docker compose up -d
  --force-recreate asterisk app`, the message still plays) and recorded;
  it is infrastructure, not behaviour.
- **S3, bring your own bucket and the endpoint rules** are not in this
  change (VQ-15); their scenarios and tests are in
  `recording-store-s3/coverage.md`.

## Gate results

*(Filled at each slice gate and at 7.1, verbatim, as in `pbx-queues`.)*

### Task 3.5 (No-answer fallback: `NoAnswer`/`RingSeconds`, narrowed `InboundRouter.Continue`, timeout/486/480 -> voicemail deposit — U, I)

- `golangci-lint run --build-tags=integration,e2e ./internal/telephony/... ./internal/pbx/...` → `0 issues.`
- `go test -count=1 ./internal/telephony/... ./internal/pbx/domain/... ./internal/pbx/ivrflow/...` → PASS (`TestNoAnswerFallback_TimeoutContinuesToVoicemailUnavailable`, `TestNoAnswerFallback_Busy486UsesBusyGreeting`, `TestNoAnswerFallback_UnreachableGoesStraightToVoicemail`, `TestNoAnswerFallback_IVRExtensionLegFallsBack`, `TestNoAnswerFallback_CallerHangupWhileRingingLeavesNothing`, `TestNoAnswerFallback_AnsweredCallNeverTriggersFallbackOnHangup`, `TestEventLoop_ChannelDestroyedCauseForwarded`)
- `go test -tags=integration -p 1 -count=1 -v -run 'TestResolveInbound_DIDToExtensionCarriesNoAnswerWhenMailboxEnabled|TestResolveInbound_UnregisteredExtensionWithMailboxResolvesVoicemail|TestResolveInbound_DisabledMailboxCarriesNoFallback|TestIVRResolve_ExtensionResolutionCarriesNoAnswer|TestRouter_TrunkCallToAssignedDIDRingsExtension|TestRouter_DeskPhoneDialPlan' ./internal/pbx/application/...` (scratch DB `atsapbx_test_antigravity`) → PASS
- Container `-race` (`golang:1.26.12-bookworm`): `go test -race -count=1 ./internal/telephony/... ./internal/pbx/domain/... ./internal/pbx/ivrflow/...` → PASS

### Task 3.4 (deposit session, media stager wiring, flow/queue mailbox validation & extension delete guard)

- `golangci-lint run --allow-parallel-runners --build-tags=integration,e2e ./internal/pbx/... ./internal/recordingstore/... ./cmd/atsap-api/...` → `0 issues.`
- `go test -race -count=1 ./internal/pbx/... ./internal/recordingstore/... ./cmd/atsap-api/...` (container `golang:1.26.12-bookworm`) → all packages PASS (`domain`, `ivrflow`, `rpc`, `recordingstore/...`, `cmd/atsap-api/internal/wiring`; includes `TestFlowGraph_RoutesToMailbox`, `TestQueueConfig_SendsToMailbox`, `TestGraphValidator_MailboxMissingOrDisabledRefused`, `TestDeleteExtension_MailboxInUseDetailNamesFlow`).
- `./scripts/coverage-go.sh` → `Go coverage (unit): 85.6% of 11351 statements (floor 85.5%)`.
- `go test -tags=integration -count=1 -v ./internal/pbx/application -run 'TestDeposit|TestPublish_MissingDisabledOrOtherTenantMailboxRefusedNamingNode|TestIVRResolve_DisabledMailboxIsRefusedVoicemailUnavailable|TestDeleteExtension_RefusedWhileAFlowNamesItsMailbox|TestSaveQueue_MissingOrOtherTenantMailboxRefusedNamingField'` (scratch DB `atsapbx_test_antigravity`, plus `TestDepositSession_RedactsSpoolAndGreetingKeyFromWarnLogs` which needs no DB and passes in ~40ms under `//go:build integration` per F5) → 9/9 PASS.

### Task 3.7 (console pickers — C, B; R authored for slice-3 gate)

- `cd console && npm run typecheck` — PASS (`tsc --noEmit`)
- `cd console && npm run lint` — PASS (`oxlint --type-aware --deny-warnings src e2e`: 0 warnings, 0 errors)
- `cd console && npx vitest run --coverage --maxWorkers=2` — PASS (`62 passed (62)`, `992 passed (992)`; Statements `98.01%` >= `97.8%`, Branches `92.25%` >= `91.7%`, Functions `99.23%` >= `99.1%`, Lines `98.94%` >= `98.7%`)
- `cd console && npx playwright test --project=e2e e2e/flows.spec.ts e2e/queues.spec.ts` — PASS (`32 passed`, axe clean)
- `e2e/flows.rig.spec.ts` (`"flows: publish an option to a mailbox"`) — authored; runs in `3.8` once `3.4` enables `voicemail` on the rig.

### Task 4.4 (slice-4 ConnectRPC handlers, /media/rec/{token} mount, and OpenBao app/media_signing)

- `golangci-lint run --build-tags=integration,e2e ./internal/pbx/... ./cmd/atsap-api/...` → `0 issues.`
- `go test -race -count=1 ./internal/pbx/... ./cmd/atsap-api/...` (container `golang:1.26.12-bookworm`) → all packages PASS (including `TestListVoicemails_Wire`, `TestGetVoicemail_Wire`, `TestGetVoicemailPlaybackURL_NonOwnerWithoutReasonIsInvalidArgument`, `TestGetVoicemailPlaybackURL_IsPlatformOriginOpaqueAndExpiring`, `TestListVoicemails_SupervisorNonOwnerIsPermissionDenied`, `TestGetVoicemail_OtherTenantIsNotFound`, `TestVoicemailResponses_HaveNoEngineOrStorageFields`, `TestVoicemailMessagesRPC_MarkDeleteGreetingAndErrorMapping`).
- Server K tests: `shellcheck` + `scripts/server/test/bao_agent_test.sh` (12 cases) + `deploy_test.sh` (21 cases) + `compose_test.sh` (23 cases) + `app_env_test.sh` (13 cases) + `audit_test.sh` → all PASS.

### Task 4.5 (console Voicemail page messages, greetings delete, deep link, admin Listen)

- `npx tsc --noEmit`: PASS
- `npm run lint` (oxlint `--type-aware --deny-warnings`): `0 warnings, 0 errors` (264 files)
- `npx vitest run --coverage --maxWorkers=2`: `62 passed (62), 1014 passed (1014)` (Statements `98.02%` >= `97.8%`, Branches `92.10%` >= `91.7%`, Functions `99.27%` >= `99.1%`, Lines `99.01%` >= `98.7%` — every floor held; includes bounded playback re-mint rule + mid-stream corrupt-audio C tests in `voicemail.test.tsx`, `mailbox-settings.test.tsx`, and `boundary.test.ts`).
- `npx playwright test --project=e2e e2e/voicemail.spec.ts`: `7 passed (7)` (including `"voicemail: save and mark new move the message"`, `"voicemail: /voicemail/:id opens the message after sign-in"`, and axe checks).
- R specs strengthened in `console/e2e/voicemail.rig.spec.ts` (asserting real `ListVoicemails` rows, `audio.readyState >= 3`, delete verification, audit trail check; skipping only while `ListVoicemails` answers `unimplemented` or KEK is unset). Runs live at the 4.6 gate once 4.4 lands.

### Task 4.3 (MWI publisher, endpoint projection migration 0051, and 60 s reconciler)

- `golangci-lint run --build-tags=integration,e2e ./internal/pbx/... ./internal/telephony/... ./cmd/atsap-api/... ./internal/postgres/...` → `0 issues.`
- `go test -race -count=1 ./internal/pbx/... ./internal/telephony/... ./cmd/atsap-api/...` (container `golang:1.26.12-bookworm`) → all packages PASS (`ari/mailboxes_test.go`, `acl/mailbox_publisher_test.go`, `pbx/domain/...`).
- `go test -tags=integration -count=1 -v ./internal/postgres -run TestMigration0051_BackfillsEndpointMailboxes` (scratch DB `atsapbx_test_antigravity`, running as `atsapbx_app` with `NOBYPASSRLS`: seeds 2 tenants pre-0051, migrates up to 51 verifying `ps_endpoints` + `ps_aors` backfilled and `voicemail_mailboxes` keeps `FORCE ROW LEVEL SECURITY`, migrates down to 48 verifying cleanup, migrates up to 51 verifying idempotency) → PASS.
- `go test -tags=integration -count=1 -v ./internal/pbx/acl/asterisk -run 'TestProjector_WritesEndpointMailboxes|TestReconcile'` and `./internal/pbx/application -run 'TestMWI'` (scratch DB `atsapbx_test_antigravity`) → all PASS.

### Task 5.3 (Phone retrieval session, serialized `VerifyPhonePin` lock window, `*97`/`*98`, `voicemail_main`, audit/outbox, `cmd/` wiring — I)

- `golangci-lint run --allow-parallel-runners --build-tags=integration,e2e ./internal/pbx/... ./internal/recordingstore/... ./cmd/atsap-api/...` → `0 issues.`
- `./scripts/coverage-go.sh` → `Go coverage (unit): 85.6% of 11352 statements (floor 85.5%)` (`2290 tests, 1 skipped`).
- Container `-race` (`golang:1.26.12-bookworm`): `go test -race -count=1 ./internal/pbx/... ./internal/recordingstore/... ./cmd/atsap-api/...` → all packages PASS.
- Scratch-DB integration (`atsapbx_test_antigravity`): `go test -tags=integration -p 1 -count=1 -v -run "TestVerifyPin|TestRetrievalSession|TestDeskPhone_Star9|TestIVRResolve_VoicemailMain|TestDeposit|TestPublish_MissingDisabledOrOtherTenantMailboxRefusedNamingNode" ./internal/pbx/application` → `ok atsap-api/internal/pbx/application 60.308s` (14/14 PASS, including `TestVerifyPin_LockWindowIsOneConditionalUpdate`, `TestRetrievalSession_PlayedToEndMarksSavedAndPublishesMWI`, `TestRetrievalSession_GreetingReplaceQueuesOldAudio`, `TestRetrievalSession_TemporaryGreetingSaveAndRemoveQueuesAudio`, `TestRetrievalSession_CallerLeftMidGreetingCleansUpHandoffAndSpool`, `TestRetrievalSession_Star97NoPinSettingStar98NeedsPinAndEmergencyFirst`, `TestRetrievalSession_CrossTenantIsolationNoHandoffRefusalAndD11Redaction`, `TestIVRResolve_VoicemailMainReturnsRetrievalSession`).
- `./scripts/check-docs.sh` & `./scripts/check-collab.sh` → PASS.

### Task 4.2 (VoicemailMessageService, `/media/rec/{token}` handler, `ATSAPBX_MEDIA_SIGNING_KEY` — I, W, K)

*(Task 4.1 domain + `TokenSigner` landed in PR #39; its non-malleable signature fix and purpose claim are verified below.)*

- `golangci-lint run --build-tags=integration,e2e ./internal/recordingstore/... ./internal/config/... ./internal/pbx/...` — `0 issues.`
- `go test -count=1 ./internal/recordingstore/... ./internal/config/... ./internal/pbx/...` — `ok atsap-api/internal/recordingstore 0.028s`, `ok atsap-api/internal/config 0.033s`, `ok atsap-api/internal/pbx/domain 1.602s`, `ok atsap-api/internal/pbx/rpc 0.130s`
- `go test -count=100 -run 'TestTokenSigner_SignVerifyExpiryAndTamper|TestMediaRoute_' ./internal/recordingstore/...` — `ok atsap-api/internal/recordingstore 0.420s` (100/100 pass, deterministic payload + signature tampering and all 63 last-char padding-bit variants refused)
- `DATABASE_URL=.../atsapbx_test_antigravity ENGINE_DATABASE_URL=.../atsapbx_test_antigravity go test -tags=integration -p 1 -count=1 -v -run 'TestListVoicemails_|TestMarkVoicemail_|TestDeleteVoicemail_|TestGetVoicemailPlaybackURL_|TestDeleteMailboxGreeting_|TestVoicemailMessages_' ./internal/pbx/application/...` — `ok atsap-api/internal/pbx/application 45.560s` (7/7 pass; note full `pbx/application` package takes >10 min on a shared loaded host so pass `-timeout 20m` for full-package runs)
- Container `-race` (`golang:1.26.12-bookworm`): `go test -race -count=1 ./internal/recordingstore/... ./internal/config/... ./internal/pbx/...` — `ok atsap-api/internal/recordingstore 1.162s`, `ok atsap-api/internal/config 1.053s`, `ok atsap-api/internal/pbx/domain 10.153s`, `ok atsap-api/internal/pbx/rpc 1.392s`
- Server K tests: `scripts/server/test/deploy_test.sh` (`20 passed, 0 failed`), `scripts/server/test/app_env_test.sh` (`13 passed, 0 failed`), `scripts/server/test/audit_test.sh` (`19 passed, 0 failed`)
