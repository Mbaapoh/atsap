# Acceptance map: ivr-caller-feedback (D-93, D-94)

Authority: `docs/PRD.md` (US-03.7, AC-03.7, EPIC-10, AC-10.9, principle 5),
`docs/hld/20-call-flow-catalogue.md`, findings F1 and F-A of
`openspec/changes/archive/2026-12-25-pbx-ivr-flow-graph/acceptance.md` and
`2025-12-25-console-review-fixes`. Verdicts start `pending`; values at
change end: `accepted`, `rejected (reason)`. Handset steps are owner steps.

| # | Delta-spec scenario | PRD story / AC | Persona | How it is accepted | Verdict |
|---|---|---|---|---|---|
| V1 | call-flows: A wrong key is announced before the re-prompt | US-03.7 (F1) | Caller | Call a flow DID, press a key with no option: hear "not a valid option", then the prompt again. OWNER STEP on a handset; carrier E meanwhile. | pending |
| V2 | call-flows: A timeout re-prompts without the announcement | US-03.7 | Caller | Press nothing: prompt again, no announcement, then the no-input branch. | pending |
| V3 | call-flows: The last miss falls back without the announcement | US-03.7 | Caller | After the last wrong key the call takes the invalid branch with no extra announcement. | pending |
| V4 | call-flows: A converted v1 menu is unchanged | D-90 | Caller | A converted menu's wrong key goes straight to its invalid branch. | pending |
| V5 | call-flows: A refused prompt is shown on the node's field | AC-10.9, principle 5 | Tenant administrator | Publish a menu with the Prompt cleared: the Prompt field is focused, marked invalid and says what is wrong; dialog open, input kept. Walked in the real console. | pending |

Flow catalogue check: no new flow.
