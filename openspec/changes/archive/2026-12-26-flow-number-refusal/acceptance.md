# Acceptance map: flow-number-refusal (D-93, D-94)

Authority: `docs/PRD.md` (EPIC-03, EPIC-10, AC-10.9, principle 5),
`docs/hld/20-call-flow-catalogue.md` (AD-06), finding F-A of
`openspec/changes/archive/2026-12-25-console-review-fixes/acceptance.md`.
Verdicts start `pending`; values at change end: `accepted`,
`rejected (reason)`. No step needs the owner's phones.

Persona: **Tenant administrator**.

| # | Delta-spec scenario | PRD story / AC | BRD / invariant | Catalogue | Persona | How it is accepted | Verdict |
|---|---|---|---|---|---|---|---|
| N1 | call-flows: A number already used is refused and named | US-10.8; AC-10.9, principle 5 | FBR-R1-06; INV-07 | AD-06 | Tenant administrator | Add a flow on a DID that is a flow, then on one that is an inbound number. Each time the Number field says what holds it, is focused and read by a screen reader, the dialog stays open and the input is kept. | accepted. Rig walk (Playwright, real API): Add flow on an inbound number's DID says "That number is already used by an inbound number."; on a flow's DID, "...by a call flow."; field aria-invalid, focused, aria-describedby, input kept, dialog open. Also C, B, I, W green. |
| N2 | call-flows: Adding an inbound number on a flow's number is named | US-10.8; AC-10.9 | FBR-R1-06 | AD-06 | Tenant administrator | Add an inbound number equal to a flow's number; the Number field says a call flow holds it. | accepted. Rig walk: Assign inbound number on a flow's DID shows "That number is already used by a call flow." on the Number field (raw 409 NumberTaken, usedByKind flow). C, W green. |
| N3 | call-flows: A number used by another tenant is not disclosed | AC-01.1 (isolation) | INV-10 | AD-06 | Partner engineer with two tenants | The same number adds in tenant B; no message or response names tenant A. Checked with curl on the raw response. | accepted. Rig walk: tenant B created a flow on tenant A's inbound DID (200); the raw 409 for tenant A names only the number and kind, and contains neither tenant B's id nor name. I, W green. |

Flow catalogue check: no new flow; AD-06 (administrator builds a flow on a
DID) gains a clear refusal at its first step.
