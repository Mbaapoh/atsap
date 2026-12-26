# Acceptance map: softphone-call-presence (D-93, D-94)

Authority: `docs/PRD.md` (US-03.12, AC-03.10, AC-03.12; EPIC-03 browser
phone; accessibility §14), `docs/hld/19-console-ui-architecture.md` §6,
D-81, finding F-B of
`openspec/changes/archive/2026-12-25-console-review-fixes/acceptance.md`.
Verdicts start `pending`; values at change end: `accepted`,
`rejected (reason)`. Steps use two browsers on the rig with fake media or
two real tabs; the owner's phones are not touched.

Persona: **Employee** (extension holder with a browser phone).

| # | Delta-spec scenario | PRD story / AC | BRD / invariant | Catalogue | Persona | How it is accepted | Verdict |
|---|---|---|---|---|---|---|---|
| P1 | sessions: A call stays visible after navigating away | US-03.12 | INV-03 | PB-07 | Employee | In a call, open Reports. The page shows who the call is with, a running timer, Return to call and Hang up. | accepted (R: region on Reports with the other party and Return to call) |
| P2 | sessions: Hanging up from another page ends the call | US-03.12 | INV-03 | PB-07 | Employee | Choose Hang up on Reports; the far end drops and the region goes. | accepted (R: Hang up on Reports; far end sees Call ended) |
| P3 | sessions: The region is operable and announced | AC-03.10; PRD §14 | D-103 | PB-07 | Employee (keyboard, screen reader) | Tab to Return to call and Hang up and activate each with Enter or Space; the screen reader reads the region name and state once. Owner spot-check. | pending (owner keyboard and screen-reader spot-check; axe scan clean in B/R) |
| P4 | sessions: Reloading the page during a call releases the far end | AC-03.12 | INV-03 | PB-07 | Employee | Reload mid-call; the other party is out of the call in 3 s or less. | accepted (R: reload and close release the far end in under 3 s) |
| P5 | sessions: A page unload with no call sends nothing | AC-03.12 | — | PB-07 | Employee | Reload while registered and idle; no call ends, the phone shows disconnected (password forgotten). | accepted (C: no BYE sent with no call; not walked on a rig) |
| P6 | sessions: Nothing is shown without a call | US-03.12 | — | PB-07 | Employee | Idle or unconnected phone: no region on any page. | accepted (C: renders nothing idle, unconnected or on /phone) |
| P7 | endpoint-projection: A browser that vanishes mid-call releases the far end | AC-03.12 | INV-03 | PB-07 | Support engineer | Take the browser offline mid-call and close the tab; the far end ends within the media timeout. | accepted (R: renderer crash, no BYE; Asterisk hung up 30.3 s later) |
| P8 | endpoint-projection: A stale media timeout is repaired | — | HLD reconcile | — | Support engineer | Clear the column on the rig; reconcile reports and fixes it. | accepted (I: stale columns reported and repaired; rig: reconcile --fix repaired 33 items) |

Flow catalogue check: PB-07 (browser phone) gains an in-call presence step
and a defined behaviour on unload. No new flow. Owner decisions OQ-1
(media timeout value) and OQ-2 (bfcache) are open in `proposal.md`.
