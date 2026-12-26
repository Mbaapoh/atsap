# Acceptance map: ivr-caller-feedback (D-93, D-94)

Authority: `docs/PRD.md` (US-03.7, AC-03.7, EPIC-10, AC-10.9, principle 5),
`docs/hld/20-call-flow-catalogue.md`, findings F1 and F-A of
`openspec/changes/archive/2026-12-25-pbx-ivr-flow-graph/acceptance.md` and
`2025-12-25-console-review-fixes`. Verdicts start `pending`; values at
change end: `accepted`, `rejected (reason)`. Handset steps are owner steps.

| # | Delta-spec scenario | PRD story / AC | Persona | How it is accepted | Verdict |
|---|---|---|---|---|---|
| V1 | call-flows: A wrong key is announced before the re-prompt | US-03.7 (F1) | Caller | Call a flow DID, press a key with no option: hear "not a valid option", then the prompt again. OWNER STEP on a handset; carrier E meanwhile. | accepted (carrier E: the caller hears announcement + prompt as one 4.58 s stretch after a wrong key; handset hearing and the wording stay an OWNER STEP, uat step 21) |
| V2 | call-flows: A timeout re-prompts without the announcement | US-03.7 | Caller | Press nothing: prompt again, no announcement, then the no-input branch. | accepted (carrier E: re-prompt is 1.42 s, prompt only, then the no-input branch rings) |
| V3 | call-flows: The last miss falls back without the announcement | US-03.7 | Caller | After the last wrong key the call takes the invalid branch with no extra announcement. | accepted (U `TestStepMenu_LastMissNoAnnouncement`; carrier E: after the second wrong key the invalid branch rings, no further audio) |
| V4 | call-flows: A converted v1 menu is unchanged | D-90 | Caller | A converted menu's wrong key goes straight to its invalid branch. | accepted (U `TestStepMenu_RetriesZeroNoAnnouncement`, I converted-v1 test green in the full integration run) |
| V5 | call-flows: A refused prompt is shown on the node's field | AC-10.9, principle 5 | Tenant administrator | Publish a menu with the Prompt cleared: the Prompt field is focused, marked invalid and says what is wrong; dialog open, input kept. Walked in the real console. | accepted on C, B and R (R publishes a menu without a prompt on the real API; all green 2026-12-26); the walk in the real console is an OWNER STEP |

Flow catalogue check: no new flow.

Finding V-A (product defect, found by the carrier e2e at 1.3; FIXED by task 1.5, the timer now starts when the prompt ends; wrong-digit e2e re-run at the default 5 s timeout, green 2026-12-26): the
no-input timer starts when a prompt starts playing, not when it ends, so
a re-prompt longer than the menu timeout (announcement 3.2 s + prompt, with
the default timeout of 5 s) leaves the caller almost no time to answer
before the no-input branch is taken. See coverage.md.
