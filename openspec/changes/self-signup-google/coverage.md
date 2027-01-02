# Coverage: self-signup-google

This is the test plan written at propose time (D-93, `docs/TESTING.md`
§8). Every `#### Scenario` in this change's delta specs is mapped below.
Each row names the tiers that prove the scenario and the test each tier
will contain. Tests are written red before the task that makes them
pass. The test name is the contract. *(new)* marks a file that does not
exist today. Task 0.1 reviews this file against the final specs.

**Tiers**

| Tier | What runs, and how |
|---|---|
| U | Go unit (`mise exec -- make test`), or console vitest on a pure function |
| I | Go integration, `//go:build integration`, **only on the scratch database** `atsapbx_test_<agent>` (COLLABORATION.md §4) |
| W | wire: the Connect handlers over `httptest` (`api/internal/identity/rpc/signup_handler_test.go` *(new)*, `trials_handler_test.go` *(new)*) |
| E | Go e2e on the rig after `rig-restore`, under the rig lock: `api/internal/identity/e2e/signup_test.go` *(new)*, against the local OIDC test issuer the D-83 adapter tests use |
| C | console component (vitest + Testing Library + MSW) |
| B | Playwright mocked transport (`console/e2e/signup.spec.ts`, `trials.spec.ts` *(new)*); imports `test` from `./support/test` (axe, D-103) |
| R | Playwright on the rig API (`signup.rig.spec.ts`, `trials.rig.spec.ts`) |
| K | `cscli hubtest` in CI's ephemeral job (`deploy/crowdsec/tests/atsapbx-signup-abuse/` *(new)*) |
| A | UAT `docs/uat/self-signup.md` *(new, task 5.1)* with live Google on staging |

**Unit-test placement.** Pure logic is in `identity/domain`
(`signup_policy_test.go`, `mailbox_test.go`, `trial_state_test.go`
*(new)*). Application tests over memstore and a fake
`GoogleAuthenticator` are in `identity/application/signup_test.go` and
`trials_test.go` *(new)*. Postgres tests are integration only.

**Scenario count: 58.**

| Spec | Requirements | Scenarios |
|---|---|---|
| identity/self-signup | 8 | 26 |
| identity/trial-tenants | 4 | 17 |
| identity/authentication (modified) | 1 | 3 (2 unchanged, 1 new) |
| pbx-core/extension-management (added) | 1 | 3 |
| pbx-core/call-placement (added) | 1 | 5 |
| telephony-core/call-lifecycle (added) | 1 | 4 |

Every scenario has at least one automated tier. Every UI-visible
scenario has a C row and a B or R row. Live Google is A only (D-83
consequence): every Google behaviour is automated against the local
issuer.

## identity/self-signup

### Requirement: Self sign-up is an installation setting that is off by default

| Scenario | Tier | Test (file : name) | Task |
|---|---|---|---|
| A new installation does not offer sign-up | I | `postgres/signup_store_integration_test.go` : `TestSignUpSettings_DefaultRowIsOff` | 1.2 |
| | W | `TestGetSignInOptions_SignUpOffByDefault`, `TestBeginGoogleSignUp_OffIsUnavailable` | 1.4 |
| | C | `features/auth/signup.test.tsx` : it `"hides Sign up with Google when sign-up is off"` | 1.5 |
| | E | `TestSignUp_OffRefused` | 1.6 |
| Turning sign-up on offers it | U | `signup_test.go` : `TestSignUp_EnabledWithGoogleIsOffered` | 1.3 |
| | R | `signup.rig.spec.ts` : `"platform admin turns sign-up on and the sign-in page offers it"` | 1.5 |
| Sign-up needs Google | U | `TestSignUp_EnabledWithoutGoogleIsUnavailable` | 1.3 |
| | W | `TestGetSignInOptions_SignUpNeedsGoogle` | 1.4 |
| A tenant administrator cannot change the setting | W | `TestUpdateSignUpSettings_TenantAdminDenied` | 1.4 |
| | C | it `"does not show Settings → Sign-up to a tenant administrator"` | 1.5 |

### Requirement: A verified, unknown Google account creates a trial company with its administrator

| Scenario | Tier | Test | Task |
|---|---|---|---|
| A new person signs up | U | `TestSignUp_NewSubjectCreatesTrialTenant` | 1.3 |
| | I | `TestCreateTrialTenant_CreatesAllRecords` (tenant, user without credential, link, principal, TENANT_ADMIN binding, trial, outbound policy, audit) | 1.2 |
| | W | `TestCompleteGoogleSignIn_SignUpOutcomeTenantCreated` (membership with trial fields) | 1.4 |
| | B | `signup.spec.ts` : `"sign-up opens the console with the trial banner"` | 1.5 |
| | E | `TestSignUp_NewSubjectGetsTenantAndToken` | 1.6 |
| | A | UAT case 1 | 5.1 |
| An unverified Google email is refused | U | `TestSignUp_UnverifiedEmailRefused` | 1.3 |
| The company name is required and bounded | U | `signup_policy_test.go` : `TestSignUpPolicy_CompanyName` (table: empty, spaces, 100, 101 runes) | 1.1 |
| | C | it `"shows the company-name error in the form"` | 1.5 |
| The terms must be accepted | U | `TestSignUpPolicy_TermsVersionMustMatch` | 1.1 |
| | W | `TestBeginGoogleSignUp_TermsNotAccepted` | 1.4 |
| | C | it `"keeps the button disabled until the terms are ticked"` | 1.5 |
| Creation is all or nothing | I | `TestCreateTrialTenant_FaultAfterPrincipalLeavesNothing` | 1.2 |
| | C | it `"shows 'We couldn't create your company' on an internal error"` | 1.5 |
| A replayed sign-up callback creates nothing | U | `TestSignUp_ReplayedStateRefused` | 1.3 |
| | E | `TestSignUp_ReplayCreatesNoSecondTenant` | 1.6 |

### Requirement: Signing up never duplicates a person or a company

| Scenario | Tier | Test | Task |
|---|---|---|---|
| A linked person who signs up is signed in | U | `TestSignUp_LinkedSubjectSignsIn` | 1.3 |
| | W | `TestCompleteGoogleSignIn_SignUpOutcomeExistingAccount` | 1.4 |
| | B | `"existing account is signed in with the notice"` | 1.5 |
| | E | `TestSignUp_SameSubjectSignsIn` | 1.6 |
| An existing email is told to sign in | U | `TestSignUp_ExistingEmailRefusedWithoutLink` (asserts no `federated_identities` row) | 1.3 |
| | I | `TestCreateTrialTenant_ConcurrentSameEmailOneWins` | 1.2 |
| | C | it `"tells an existing email to sign in and link"` | 1.5 |
| | E | `TestSignUp_ExistingEmailRefused` | 1.6 |
| One trial per mailbox | U | `mailbox_test.go` : `TestCanonicalMailbox` (table: case, `+tag`, Gmail dots, googlemail); `TestSignUp_SameMailboxSecondSubjectRefused` | 1.1, 1.3 |
| | I | `TestTenantTrials_DigestsUniqueAcrossTenants` | 1.2 |
| | A | UAT case 3 | 5.1 |
| An expired trial cannot be restarted by signing up again | U | `TestSignUp_ExpiredTrialAdminToldTrialEnded` | 3.3 |
| | C | it `"shows the trial-ended page with the contact"` | 3.5 |

### Requirement: Sign-up respects the installation's licence

| Scenario | Tier | Test | Task |
|---|---|---|---|
| The tenant cap closes sign-up | U | `TestSignUp_TenantCapClosed` | 1.3 |
| | I | `TestCreateTrialTenant_SharesCapLockWithCreateTenant` | 1.2 |
| | C | it `"shows 'Sign-up is closed right now'"` | 1.5 |
| No sign-up before a licence | U | `TestSignUp_SetupStateClosed` | 1.3 |

### Requirement: Sign-up is rate limited per source and across the installation

| Scenario | Tier | Test | Task |
|---|---|---|---|
| One address is throttled | U | `TestSignUp_PerAddressBeginLimit` | 1.3 |
| | I | `postgres/signup_throttle_integration_test.go` : `TestSignUpThrottle_WindowCounts` | 1.2 |
| | W | `TestBeginGoogleSignUp_ThrottledHasRetryAfter` | 1.4 |
| | C | it `"shows 'Too many sign-up attempts' with the retry time"` | 1.5 |
| The installation-wide limit holds | U | `TestSignUp_GlobalHourlyLimitAlertsOnce` | 1.3 |
| Throttle state holds no personal data | I | `TestSignUpThrottle_StoresDigestsOnly` | 1.2 |

### Requirement: Email domains can be allowed or blocked

| Scenario | Tier | Test | Task |
|---|---|---|---|
| A disposable domain is refused | U | `TestSignUpPolicy_SeededDisposableBlocked`; `TestDisposableList_NeverHoldsMajorProviders` | 1.1 |
| | C | it `"shows the temporary-email refusal"` | 1.5 |
| | A | UAT case 4 | 5.1 |
| An allow-list restricts sign-up | U | `TestSignUpPolicy_AllowListFirst` | 1.1 |
| A subdomain matches its parent | U | `TestSignUpPolicy_ParentDomainMatches` | 1.1 |

### Requirement: Every sign-up attempt is audited

| Scenario | Tier | Test | Task |
|---|---|---|---|
| A successful sign-up is audited in the new tenant | I | `TestCreateTrialTenant_OneSignupAuditEntry` | 1.2 |
| | U | `TestSignUp_AuditCarriesNoSecrets` | 1.3 |
| A refused sign-up leaves an event | U | `TestSignUp_RefusalWritesAuthEventWithoutEmail` | 1.3 |

### Requirement: The sign-up endpoint is watched at the edge

| Scenario | Tier | Test | Task |
|---|---|---|---|
| A burst of sign-up requests is banned | K | `scripts/server/test/crowdsec_signup_test.sh` (`crowdsecurity/crowdsec:v1.6.11-slim` container replay via `make ops-check`: 21 requests → 1 `ban` decision for `atsapbx/signup-abuse`) | 4.1 |
| Normal use is not banned | K | `scripts/server/test/crowdsec_signup_test.sh` (20 requests → 0 alerts; 21 requests from `127.0.0.1` → 0 alerts, whitelisted; D-113 CM allowlist exempts scenario) | 4.1 |

## identity/trial-tenants

### Requirement: A trial has a length, limits and a visible end

| Scenario | Tier | Test | Task |
|---|---|---|---|
| Defaults apply to a new trial | U | `TestTrialTerms_Defaults` | 1.1 |
| | I | `TestCreateTrialTenant_TrialDefaults` | 1.2 |
| A licence below the trial's limit wins | I | `pbx/application/extensions_trial_integration_test.go` *(new)* : `TestCreateExtension_InstallationCapBelowTrialWins` | 2.2 |
| Members see the trial's end | W | `TestSignIn_MembershipCarriesTrial` | 1.4 |
| | C | it `"shows 'Trial: 5 days left'"` | 1.5 |
| | R | `signup.rig.spec.ts` : `"trial banner shows days left"` | 1.5 |
| A setting change does not alter existing trials | I | `TestTenantTrials_SettingChangeDoesNotRewrite` | 1.2 |

### Requirement: A trial is reminded before it ends and suspended when it ends

| Scenario | Tier | Test | Task |
|---|---|---|---|
| A reminder is sent once | U | `trial_state_test.go` : `TestDueEvents_RemindOnce` | 3.1 |
| | I | `TestTrialSweep_TwoSweepersOneReminder` | 3.3 |
| | E | `TestTrialGate_Slice3Lifecycle` (ReminderMailInMailpit) | 3.6 |
| The trial ends | U | `TestNextTrialState_Expire` | 3.1 |
| | I | `TestTrialSweep_ExpirySuspendsAndAudits` | 3.3 |
| | E | `TestTrialGate_Slice3Lifecycle` (ExpirySuspends) | 3.6 |
| A call in progress survives expiry | I | `TestTrialSweep_ActiveCallRowUntouched` | 3.3 |
| | E | `api/internal/pbx/e2e/trial_lifecycle_gate_test.go` : `TestTrial_ExpiryKeepsActiveCall` (green on rig 2027-01-02, spare ports 5090/5091) | 3.7 |
| Signing in to an ended trial explains itself | U | `TestSignIn_EndedTrialAnswersTrialEnded` | 3.3 |
| | W | `identity/rpc/trials_test.go` : `TestTrialWire_EndedTrialSignInAnswersTrialEnded` (SignIn, CompleteGoogleSignIn, RefreshSession) | 3.4 |
| | C | `features/trials/trials.test.tsx` : `"Your trial has ended"` (Google, password, restore) | 3.5 |
| | B | `trials.spec.ts` : `"trials: signing in to an ended trial opens 'Your trial has ended' with the contact"` | 3.5 |

### Requirement: An ended trial is kept for 30 days and then marked for purge

| Scenario | Tier | Test | Task |
|---|---|---|---|
| Thirty days after expiry | U | `TestNextTrialState_PurgeDue` | 3.1 |
| | I | `TestTrialSweep_PurgeDueDeletesNothing` | 3.3 |
| Reactivation clears the purge mark | U | `TestNextTrialState_ExtendFromPurgeDue` | 3.1 |

### Requirement: A platform administrator manages trials

| Scenario | Tier | Test | Task |
|---|---|---|---|
| The Trials view lists every trial | I | `postgres/trial_scan_integration_test.go` *(new)* : `TestTrialScan_FlagGatedAndCleared` | 3.2 |
| | W | `TestTrialWire_ListShowsTheTrialForPlatformAdministratorsOnly`; I: `TestTrialListings_EveryTrialWithNameAndAdminEmail` | 3.4 |
| | C | `features/trials/trials.test.tsx` : `"lists every trial with state, days left, extensions used of the limit, outbound approval and the purge-due count"` | 3.5 |
| | B | `trials.spec.ts` : `"trials: a platform administrator sees every trial and the purge-due count"` | 3.5 |
| | R | `trials.rig.spec.ts` : `"platform admin lists trials"` | 3.5 |
| Approving outbound calling | U | `TestNextTrialState_ApproveOutbound` | 3.1 |
| | I | `TestApproveTrialOutbound_Audited` | 3.3 |
| | E | `TestTrialGate_Slice3Lifecycle` (ApprovedInternationalReachesCarrier) | 3.6 |
| | R | `trials.rig.spec.ts` : `"platform admin approves outbound and extends a trial from the Trials view"` | 3.5 |
| Extending a trial | U | `TestNextTrialState_ExtendFromExpired` | 3.1 |
| | E | `TestTrialGate_Slice3Lifecycle` (ExtendReactivates) | 3.6 |
| | R | `trials.rig.spec.ts` : `"platform admin approves outbound and extends a trial from the Trials view"` | 3.5 |
| An extension beyond the bound is refused | U | `TestNextTrialState_ExtendBounds` | 3.1 |
| | W | `TestTrialWire_LifecycleThroughTheRPCs` (0, 31 and -1 days) | 3.4 |
| Converting a trial | U | `TestNextTrialState_Convert` | 3.1 |
| | E | `TestTrialGate_Slice3Lifecycle` (ConvertLiftsExtensionLimit) | 3.6 |
| A tenant administrator cannot approve their own trial | W | `TestTrialWire_TrialAdministratorIsRefusedAndNothingChanges` (the four mutations) | 3.4 |
| Trial operations are audited | I | `TestTrialOperations_OneAuditEntryEach` | 3.3 |

## identity/authentication (modified)

| Scenario | Tier | Test | Task |
|---|---|---|---|
| A linked person signs in | U, W | existing `google_test.go` tests stay green (regression) | 1.3 |
| An unlinked Google account is refused | U | existing test, plus `TestCompleteGoogleSignIn_UnlinkedWithSignUpOnStillRefused` | 1.3 |
| Sign-in does not turn into sign-up | U | `TestCompleteGoogleSignIn_SignInStateNeverSignsUp` | 1.3 |
| | E | `TestSignUp_SignInStateUnknownSubjectRefused` | 1.6 |

## pbx-core/extension-management (added)

| Scenario | Tier | Test | Task |
|---|---|---|---|
| The sixth extension of a trial is refused | I | `TestCreateExtension_TrialLimitRefused` | 2.2 |
| | C | `features/extensions` : it `"says a trial's extension limit, not the licence text (self-signup-google 2.5)"` | 2.5 |
| | E | `TestTrial_SixthExtensionRefused` | 2.6 |
| Two concurrent creations cannot exceed the limit | I | `TestCreateExtension_TrialLimitConcurrent` | 2.2 |
| Conversion lifts the trial limit | I | `TestCreateExtension_ConvertedTrialUsesInstallationCap` | 2.2 |
| | E | `TestTrialGate_Slice3Lifecycle` (ConvertLiftsExtensionLimit) | 3.6 |

## pbx-core/call-placement (added)

| Scenario | Tier | Test | Task |
|---|---|---|---|
| An international call from an unapproved trial is refused | U | `pbx/domain` : `TestTrialOutbound_InternationalRefused` | 2.4 |
| | I | `TestPlaceCall_UnapprovedTrialInternationalRefusedBeforeReserve`, `TestPlaceCall_UnapprovedTrialRuleRunsBeforeTheClass`; desk phone `TestRouter_DeskPhoneUnapprovedTrialRefusedBeforeReserve`; flow `TestPlaceCall_FlowExternalUnapprovedTrialRefused` | 2.4 |
| | C | `features/calls` : it `"says an unapproved trial's outbound refusal in the dialog (self-signup-google 2.5)"` | 2.5 |
| | E | `TestTrial_InternationalRefusedBeforeEngine` | 2.6 |
| A paid national route is refused | U | `TestTrialOutbound_PaidRouteRefused`, `TestTrialOutbound_FreeRouteKeptPaidSkipped` | 2.4 |
| | I | `TestPlaceCall_UnapprovedTrialPaidRouteRefused`, `TestPlaceCall_UnapprovedTrialSkipsPaidForFreeRoute` | 2.4 |
| Internal and emergency calls still work | U | `TestTrialOutbound_InternalAndEmergencyExempt`; I `TestPlaceCall_UnapprovedTrialInternalAndEmergencyPlaced`, `TestRouter_DeskPhoneUnapprovedTrialEmergencyPlaced` | 2.4 |
| | E | `TestTrial_InternalAndEmergencyConnect` | 2.6 |
| A trial cannot add a carrier trunk | I | `TestCreateTrunk_UnapprovedTrialRefused`; W `TestCreateTrunk_UnapprovedTrialRefusalText` | 2.4 |
| | C | `features/telephony` : it `"hides Add trunk for an unapproved trial and says why (self-signup-google 2.5)"`, it `"says the trial's trunk refusal in the dialog (self-signup-google 2.5)"`; banner: `features/auth/signup.test.tsx` it `"adds 'Outbound calls need approval' only while unapproved (self-signup-google 2.5)"` | 2.5 |
| | B | `signup.spec.ts` : `"signup: an unapproved trial sees why outbound and trunks are closed (2.5)"` (axe by the shared fixture) | 2.5 |
| | R | `signup.rig.spec.ts` : `"trial banner shows days left"` (now also asserts the outbound note and Trunks' reason) | 2.5 |
| Approval opens the outbound policy | I | `TestPlaceCall_ApprovedTrialUsesPolicyOnly` | 2.4 |

## telephony-core/call-lifecycle (added)

| Scenario | Tier | Test | Task |
|---|---|---|---|
| The third concurrent call of a trial is refused | U | `telephony/application` : `TestScreen_TenantLimitRefusesWithoutReservation`, inbound `TestCallArrived_TenantLimitRefusesUnavailable` | 2.3 |
| | E | `TestTrial_ThirdConcurrentCallRefused` | 2.6 |
| Concurrent setups cannot exceed the limit | I | `TestScreen_TenantLimitConcurrentSetups`, `TestAdmitUnderLimit_WaitsForTheTenantLock`; a restart or failed setup never holds a slot: `TestAdmitUnderLimit_RestartFreesUnclosedSlots`, `TestScreen_TenantLimitFailureAfterAdmissionReleasesTheSlot` | 2.3 |
| An emergency call ignores the tenant limit | U | `TestScreen_TenantLimitEmergencyExempt` (placement), `TestCallArrived_TenantLimitEmergencyExempt` (a desk phone dialling an emergency number) | 2.3 |
| A tenant without a limit is unaffected | U | `TestScreen_NoLimitSkipsLock` | 2.3 |
| | I | existing Screening and placement integration tests stay green | 2.3 |

## Gaps, with reasons

- **Live Google** is A only, because CI has no client secret (D-83). The
  local issuer covers the protocol.
- **A live CrowdSec ban** is never automated (D-109 DT-8). K replays
  logs, and staging shows `cscli explain` (owner step, 4.2).
- **The reminder and expiry clock** in E needs a time source on the rig.
  3.6 sets `ends_at` through the store from the e2e harness rather than
  waiting 14 days.
