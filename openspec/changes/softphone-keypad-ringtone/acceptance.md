# Acceptance map: softphone-keypad-ringtone (D-93, D-94)

Authority: `docs/PRD.md` (EPIC-03 browser phone; accessibility §14),
`docs/hld/19-console-ui-architecture.md` §6, D-81, review 2026-11-07 R7.
Verdicts start `pending`; at change end: `accepted`, `rejected (reason)`.
Persona: **Employee** (extension holder with a browser phone). Story and
AC ids to be confirmed against the PRD by the product-owner at task 0.1.

| # | Delta-spec scenario | PRD story / AC | BRD / invariant | Catalogue | Persona | How it is accepted | Verdict |
|---|---|---|---|---|---|---|---|
| K1 | sessions: A pressed key sends one DTMF digit | EPIC-03 (US-03.12) | INV-03 | PB-07 | Employee | In a call, press 5; the digits sent show 5 and the far end receives one digit. | accepted (C, B); far-end tone is owner ears (UAT step 10) |
| K2 | sessions: A key typed in the keypad presses its button | EPIC-03 | — | PB-07 | Employee | Focus a key, type 7, `*`, `#`; each sends once. | accepted (C) |
| K3 | sessions: Keys elsewhere on the page send nothing | EPIC-03 | — | PB-07 | Employee | Type in the number field; no digit is sent. | accepted (C) |
| K4 | sessions: Digits reach an IVR menu | EPIC-03; IVR menu | INV-03 | PB-07 | Employee | Call a menu flow from the browser, press 1; the first option rings. | accepted (R: browser A presses 1 on the keypad, the IVR menu routes, browser B rings; keypad click removed fails) |
| K5 | sessions: No keypad without an established call | EPIC-03 | — | PB-07 | Employee | Idle, calling, ringing: no keypad. | accepted (C) |
| K6 | sessions: The keypad is labelled and quiet | PRD §14; D-103 | D-103 | PB-07 | Employee (screen reader) | Owner spot-check: group name read, a key press adds no extra speech. | accepted at B axe scan; screen-reader spot-check pending owner |
| R1 | sessions: An incoming call rings | EPIC-03 | — | PB-07 | Employee | Another phone calls the browser extension; the ring plays, stops on answer. | accepted (C, R audio spy); sound and volume pending owner ears (UAT step 11) |
| R2 | sessions: A muted ringtone is silent | EPIC-03 | — | PB-07 | Employee | Tick Mute ringtone; call; no sound, cue still shown. | accepted (C); owner ears (UAT step 12) |
| R3 | sessions: The mute preference is remembered | EPIC-03 | — | PB-07 | Employee | Reload; still muted. | accepted (C, B reload) |
| R4 | sessions: Audio not yet allowed never breaks the call | EPIC-03 | — | PB-07 | Employee | Fresh load, no click, incoming call: silent, answerable. | accepted (C); owner step 13 |
| R5 | sessions: Ringing stops with the call | EPIC-03 | — | PB-07 | Employee | Caller hangs up while ringing; sound stops. | accepted (C, R: answering silences the graph) |
| E1 | endpoint-projection: A WEBRTC endpoint uses RFC 4733 DTMF | — | HLD reconcile | — | Support engineer | Inspect the row on the rig. | accepted (U, I; rig rows `rfc4733|30`) |
| E2 | endpoint-projection: A stale DTMF mode is repaired | — | HLD reconcile | — | Support engineer | Alter the column; reconcile reports and fixes it. | accepted (I; reconcile reported and repaired 30 rows after deploy) |

Flow catalogue check: PB-07 gains keypad and ring steps. No new flow.
Owner decisions OQ-1..OQ-3 are open in `proposal.md`.
