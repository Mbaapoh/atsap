# UAT — IVR menu (D-90)

1. Create two extensions and a flow on a spare DID with prompt
   `sound:demo-congrats`, menu `1=<first>`, `2=<second>`, timeout 5,
   no-input and invalid to the first extension. Publish.
2. Call the DID from a desk phone. Expect the prompt, then press `1`;
   the first extension rings and answers with audio both ways.
3. Repeat and press `2`; the second extension rings.
4. Press no digit; after the timeout the no-input destination rings.
5. Press `9`; the invalid destination rings.
6. Set the flow closed for now (or test on a holiday); the closed
   destination rings and no prompt is played.
7. Roll back to the previous revision during a new call; the live call
   keeps its menu, the next call uses the old revision.
8. A playback failure (remove the sound file) ends the call with a stable
   reason and never rings a random extension.
9. Republish without edits (console-review-fixes, R5). In the console,
   open Call flows, choose **Publish…** on the flow from step 1 and
   submit it without changing a field. Expect:
   - the Versions dialog lists both versions, the new one active, and
     both show the same prompt, menu, timeout and no-input and invalid
     destinations;
   - calling the DID again plays the prompt, and pressing `1` rings the
     first extension with audio both ways (the menu still routes digit
     1).

## Call flow graph (pbx-ivr-flow-graph)

Setup: in the console as the tenant administrator, with three extensions
(A, B, C), a spare DID and a desk phone. Steps 10 to 19 use the tree
editor under **Call flows** and **Schedules**.

10. Build a two-level menu in the tree editor. Create a flow with a menu
    node (prompt `sound:demo-congrats`, `1` to a second menu node, `2` to
    extension A). The second menu has `1` to B and `2` to C. Publish.
    Expect the dialog to close and the Versions list to show the revision
    active.
11. Call the DID, press `1`, then `2`. Extension C rings and answers with
    audio both ways. Repeat with `1`, `1` (B rings) and with `2` (A rings).
12. Create a schedule in the Schedules page: tenant zone `Africa/Douala`,
    Monday to Friday 08:00 to 17:00. Expect times listed in that zone.
    Add a schedule node to the flow (open to the menu, closed to
    extension C) and publish. Call inside hours (menu plays) and outside
    hours or on a weekend (C rings, no prompt).
13. Override: on the schedule choose "closed until next". Call; C rings
    and no menu plays. The page shows when the override ends. Clear it;
    the next call reaches the menu.
14. Re-prompt then fallback: set retries 2 on the first menu with a
    no-input destination. Press nothing. The prompt plays again after
    each timeout and the no-input destination rings after the last one.
    Press `9` instead; it re-prompts the same way, then the invalid
    destination rings.
15. Direct dial: turn direct dial on in the first menu. Key extension B's
    number; B rings once the number is whole (or after `#`, or after 2 s
    without a digit). Key an unknown number; it re-prompts like an invalid
    digit.
16. Star and hash: add options `*` (to A) and `#` (to B). Press `*`, then
    on another call `#`. Each rings its extension.
17. Delete an extension that a published flow uses (A). Expect a refusal
    that names the flow, and A remains.
18. Delete the flow that another active flow enters. Expect a refusal
    naming the referring flow, and the flow remains.
19. Delete the schedule the flow uses. Expect a refusal naming the flow,
    and the schedule remains. Unpublish or replace the flow, then each
    delete succeeds.
20. Add a flow on a number that an inbound number already uses. Expect the
    Number field, not a banner, to say "That number is already used by an
    inbound number.", focused, with your input kept. Repeat on a number
    that is another flow ("a call flow").

21. The invalid-key announcement (ivr-caller-feedback). On the flow from
    step 14 (retries 2, a no-input and an invalid destination), call the
    DID from a handset and press `9`. Expect to hear "not a valid option"
    (or similar) and then the prompt again, with the announcement before
    the prompt and not after. Press nothing instead: the prompt repeats
    with no announcement. After the last wrong key the invalid
    destination rings with no extra announcement. Confirm the wording is
    acceptable to a caller. The no-input timer starts when the prompt
    ends (ivr-caller-feedback 1.5), so the default timeout is fine.

## Executed record

| Step | Date | Who | Result |
|---|---|---|---|
| 9. Republish without edits; the menu still routes digit 1 | | Owner, on a real handset | **OWNER STEP, pending.** The automated tiers prove the data path: the C test "republishes a flow with a menu unchanged", the B and R specs in `console/e2e/flows*.spec.ts`, and the Go integration test `TestFlowStore_VersionsKeepMenuTimeoutAndFallbacks`. Pressing `1` on a handset has not been run |
| 9. Republish without edits; the Versions data (console half) | 2026-12-25 | Product owner (console-review-fixes 6.2), Playwright on the rig | **Passed (console half).** As the tenant administrator, Publish… opened prefilled with `1=<first>, 2=<second>` and timeout 7; submitting unchanged made v2 active, and ListFlowVersions returned a v2 config equal to v1 (prompt, menu, timeout, no-input, invalid). The handset half above stays **OWNER STEP, pending**; it is non-blocking for acceptance because the C, B, R and Go integration tests listed above cover the data path from the dialog to the stored revision |
| 10. Two-level menu through the tree editor | | Owner, console | **OWNER STEP, pending.** Data path proven by C `flows.test.tsx` describe "tree editor", B `console/e2e/flows.spec.ts`, R `console/e2e/flows.rig.spec.ts`, and I `TestPublishFlow_DepthCountsFlowHops` |
| 11. Digits `1` then `2` reach the second level | | Owner, real handset | **OWNER STEP, pending.** E `TestIVR_CarrierCallThroughTwoLevelFlow` (RFC 4733 digits from the carrier container; green at the slice-3/4 gate), U `TestStep_MenuDigitStopsPlaybackAndTimerAndFollowsOption` |
| 12. Schedule in a time zone; open and closed calls | | Owner, real handset | **OWNER STEP, pending.** U `TestSchedule_TimeZoneDecidesLocalTime`, I `TestSchedules_DefaultZoneIsTheTenantZone`, C "sets the tenant time zone and shows schedule times in it", R `schedules.rig.spec.ts`, E `TestIVR_CallOnAnUncoveredWeekdayTakesClosedBranch` and `TestIVR_CarrierCallInsideHoursRingsOpenExtension` |
| 13. Override closed until next, then clear | | Owner, real handset | **OWNER STEP, pending.** U `TestSchedule_OverrideStates`, I `TestSetScheduleOverride_IsAudited`, W `TestSchedules_Wire`, B "schedules: force closed until next, see when it ends, then clear it" |
| 14. Re-prompt then fallback | | Owner, real handset | **OWNER STEP, pending.** U `TestStep_MenuTimeoutReplaysPromptWhileAttemptsRemain`, `TestStep_MenuFallbacksAfterRetries`, `TestCallArrived_IVRNoInputRepromptsThenFallsBack`, `TestCallArrived_IVRInvalidRepromptsThenFallsBack`; I `TestFlowStore_GraphRoundTripsRetriesAndDirectDial` (no E for the re-prompt, gap recorded) |
| 15. Direct dial | | Owner, real handset | **OWNER STEP, pending.** E `TestIVR_CarrierCallDirectDialsAnExtension`, U `TestStep_DirectDialCollectsExtensionNumber`, `TestCallArrived_IVRDirectDialRingsExtension`, I `TestResolveDirectDial_DialledNumberResolvesUnderTenantScope`, B "direct dial and star and hash options are sent in the publish" |
| 16. `*` and `#` keys | | Owner, real handset | **OWNER STEP, pending.** U `TestCallArrived_IVRStarAndHashRouteToTheirOptions`, `TestEventLoop_DTMFStarAndHashReachTheSession`, `TestStep_DirectDialStarAndHashAreOptions` |
| 17. Delete an extension in use is refused naming the flow | 2026-12-25 | QA, rig | **Automated pass, no handset needed.** I `TestDeleteExtension_RefusedWhileAnActiveRevisionTargetsIt`, W `TestDeleteExtension_InUseIsFailedPreconditionNamingFlows`, C `extensions.test.tsx`, R `extensions.rig.spec.ts` (green in the slice gates). The console walk by the owner is **OWNER STEP, pending** |
| 18. Delete a flow another flow enters is refused | 2026-12-25 | QA, rig | **Automated pass.** I `TestDeleteFlow_RefusedWhileAnotherActiveRevisionEntersIt`, W `TestDeleteFlow_InUseIsFailedPreconditionNamingFlows`, C, R `flows.rig.spec.ts`. Owner console walk **OWNER STEP, pending** |
| 19. Delete a schedule a flow uses is refused | 2026-12-25 | QA, rig | **Automated pass.** I `TestDeleteSchedule_RefusedWhileAnActiveRevisionUsesIt`, W `TestDeleteSchedule_InUseIsFailedPreconditionNamingFlows`, C, R `schedules.rig.spec.ts`. Owner console walk **OWNER STEP, pending** |
| 20. A taken number is named on the Number field | 2026-12-26 | QA, rig | **Passed.** Playwright walk on the rig as a tenant administrator: Add flow on an inbound number's DID and on a flow's DID each show the message on the field, focused, `aria-invalid`, input kept; Assign inbound number on a flow's DID says "a call flow"; tenant B adds the same number. Automated: see `flow-number-refusal/coverage.md` |
| Carrier call through a DID to a real phone, regression (step 2 on v2) | 2026-12-25 | QA, rig | `make uat-inbound` PASS at the slice-3/4 gate; `make uat-auto` and `make uat-placement` PASS at the change end (see coverage.md "Change end (6.1)") |
| 21. A wrong key is announced before the re-prompt | 2026-12-26 | QA, rig | **Automated pass; handset half OWNER STEP, pending.** E `TestIVR_CarrierWrongDigitHearsAnnouncementThenFallback` (caller hears announcement + prompt, 4.58 s, then the invalid branch rings) and `TestIVR_CarrierNoDigitRepromptsThenFallback` (no announcement on a timeout). Hearing the words on a handset is not run |
