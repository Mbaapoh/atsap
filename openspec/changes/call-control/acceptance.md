# Acceptance map: call-control

Written at propose time for the product owner (D-94, `docs/TESTING.md`
§8). Authority:
- `docs/BRD.md`: FBR-R1-01 ("hold, blind and announced transfer …
  conference"), BR-06 (only owned numbers are presented);
- `docs/PRD.md`: EPIC-03 US-03.2 and US-03.3; AC-03.2, AC-03.3 and
  AC-03.16; T-5; INV-01, INV-03, INV-06, INV-08 and INV-10; AC-10.7,
  AC-10.8 and AC-10.9; AC-08.3;
- `docs/DECISIONS.md`: D-17, D-18, D-27, D-45, D-79, D-82, D-85, D-88,
  D-95, D-97, D-99, D-103, D-107 and D-111, plus the D-number recording
  the owner's answers (task 0.2);
- LLD-01 §11–§15, §18 and §22.

No new PRD acceptance criterion is proposed. AC-03.2 already states the
outcome ("Transfer, conference and hold work in both directions between
browser, desk phone and external parties"). The rows below make it
testable per persona. US-03.2 also names **mute**. The browser phone's
mute already ships (`softphone`), and a desk phone mutes itself, so mute
is accepted on the existing behaviour, with no new work.

The UAT `docs/uat/call-control.md` is written at task 6.1. The handset
steps (A) and the carrier steps on staging (S) are **OWNER STEPs**: they
use the owner's phones and number only with the owner's consent.

Every Verdict starts as `pending`. At task 6.2 the values are
`accepted`, `rejected (reason)` or `blocked (OWNER STEP)`.

**Personas**

| Persona | Role | What they do here |
|---|---|---|
| Receptionist (Rita) | AGENT on a browser phone | answers carrier calls, holds, checks who is free, transfers blind or announced |
| Office employee (Ben) | AGENT on a desk phone | holds and transfers with the phone's own keys; uses the console for the same call |
| Contact-centre agent (Ama) | AGENT logged in to a queue | consults a supervisor, adds a third party, transfers to another queue |
| Supervisor (Sam) | SUPERVISOR | controls only calls he is a party to in R1.0 (D-112; no take-over until `pbx-supervision`) |
| Tenant administrator (Tess) | TENANT_ADMIN | checks Reports and spend after transfers |

## S1. Hold (US-03.2, AC-03.2)

| # | Criterion as the persona sees it | Scenarios | Proof | Verdict |
|---|---|---|---|---|
| 1.1 | Rita puts a carrier caller on hold from the browser. The caller hears music, Rita hears silence and sees a hold timer. Resume brings them back. | far party on hold; resume restores; hold and resume from the browser phone | E, R, C, A, S | pending |
| 1.2 | Ben holds with his desk phone's key. The caller hears music, and the console shows "On hold from the phone". | desk phone holds and unholds; desk-phone hold shown without Resume | E (spike harness), C, A | pending |
| 1.3 | If Rita hangs up while a caller is on hold, her phone rings back, and then the caller goes to her voicemail. The caller is never left on music with nobody there. | the three orphan scenarios | U, E, A | pending |
| 1.4 | A held emergency call is never ended by the platform (INV-01). | held emergency call keeps recalling; emergency not ended by a timer | U | pending |
| 1.5 | Holding never cuts or splits the caller's billed time (T-5). | time on hold is counted; resume keeps the participant | U, I | pending |

## S2. Blind transfer (US-03.2, US-03.3, AC-03.2, AC-03.3, T-5)

| # | Criterion | Scenarios | Proof | Verdict |
|---|---|---|---|---|
| 2.1 | Rita opens Transfer, sees colleagues as Available, On a call, Away or Offline (text, not colour alone), and the labels change within 3 s. | availability follows state; change within 3 s; availability changes while the dialog is open | I, E, C | pending |
| 2.2 | Rita transfers now to an available colleague. The caller talks to the colleague, and the call leaves Rita's screen with "Transferred to …". | blind to an extension that answers; pick and transfer now | E, B, R, A | pending |
| 2.3 | If the colleague does not answer, the caller reaches the colleague's voicemail. If the colleague has none, Rita's phone rings back. | the no-answer, no-rule and fail scenarios | E, U | pending (answer to OQ-2) |
| 2.4 | Rita sends a caller straight to a colleague's voicemail, to a queue, or to a menu. | blind to voicemail, a queue or a call flow | E | pending |
| 2.5 | Rita transfers a caller to a mobile number. It works when her calling permissions allow it. Otherwise "You can't transfer to that number." is shown and she is still with the caller. | class refusal; suspension; trial; transfer to a typed external number; refused external transfer | I, E, C, B, S | pending (answer to OQ-4) |
| 2.6 | The mobile sees the company's identity, not the original caller's number (BR-06, AC-03.16). | the transferred caller's number is not presented | U, E, S | pending |
| 2.7 | Tess sees one call in Reports with three participants. The caller's time is unbroken, Rita's stops at the transfer, and the mobile leg is charged only from its own answer. | blind to an extension (usage); only the external leg is rated | I, E, S | pending |
| 2.8 | A transfer to an emergency number always goes through, whatever the tenant's state (INV-01, AC-08.3). | transfer to an emergency number is never refused | I | pending |

## S3. Announced transfer (US-03.2, AC-03.2)

| # | Criterion | Scenarios | Proof | Verdict |
|---|---|---|---|---|
| 3.1 | Ama chooses "Talk first". The caller hears music while she talks to the supervisor. She can swap back and forth, then complete. | consult then complete; swap | E, B, R, A | pending |
| 3.2 | If the supervisor does not answer, refuses or hangs up, Ama is back with the caller without doing anything. | target no answer or refuses; target hangs up; target does not answer (console) | E, C | pending |
| 3.3 | If the caller hangs up during the consultation, Ama is told, and keeps talking to the supervisor. | the transferee hangs up during the consultation; the caller hangs up (console) | E, W, C | pending |
| 3.4 | If Ama hangs up during the consultation, the caller is connected to the supervisor (drop-completes). | transferor hangs up while talking, and while ringing | E | pending |
| 3.5 | If no line is free for the consultation, Ama is told, and the caller is still on the line. | the licence-at-capacity row of 3.5 E | U, I, E | pending (answer to OQ-1) |

## S4. 3-way conference (US-03.2, AC-03.2)

| # | Criterion | Scenarios | Proof | Verdict |
|---|---|---|---|---|
| 4.1 | Ama adds a third person (a colleague or a number). All three hear each other, whichever of browser, desk phone and carrier each is on. | add a third party who answers; add and remove | E (energy per direction), B, R, A, S | pending |
| 4.2 | If the added person does not answer, the original call carries on untouched. | the added party does not answer | E, U | pending |
| 4.3 | Ama removes a party, or leaves, and the others keep talking. A fourth person is refused with a clear message (cap 3, OQ-3). | removal; the initiator leaves; full | E, C | pending (answer to OQ-3) |

## S5. Desk-phone keys (AC-03.2)

| # | Criterion | Scenarios | Proof | Verdict |
|---|---|---|---|---|
| 5.1 | Ben's transfer key (blind and attended) gives the same result and the same record as a console transfer. | the four REFER scenarios | E, I, A | pending (after SPIKE-CC-1) |
| 5.2 | Ben's call shows in the console with the same controls. | the slice-5 R spec | R | pending |

## S6. Control, safety and honesty (AC-10.7, AC-10.8, AC-10.9, INV-03, INV-10)

| # | Criterion | Scenarios | Proof | Verdict |
|---|---|---|---|---|
| 6.1 | Everything above is done through the public API (AC-10.7). | each console row's network assertion | B, W | pending |
| 6.2 | An agent cannot control a colleague's call, and cannot learn it exists. Nor can Sam, the supervisor, in R1.0 (D-112). | the five authorization scenarios | W, I | pending |
| 6.3 | A control the role lacks is not shown, and is refused by the API (AC-10.8). | no permission, no control; a role without the permission is refused | C, R, W | pending |
| 6.4 | The console shows a change only when the platform has made it, and a refusal leaves the call as it was (AC-10.9, INV-03). | the refusal and unavailable scenarios; the step fails before anything changed | C, B, U | pending |
| 6.5 | An engine or app restart, or a dropped event stream, never leaves a stuck "on hold" or a ghost leg. Every in-flight action is closed in the record. | the four failure scenarios | E (`E2E_DISRUPTIVE=1`), U | pending |
| 6.6 | Everything is usable by keyboard and screen reader (WCAG 2.2 AA, D-103). | keyboard only; state announced; axe on every B and R spec | B, R, C | pending |

## Scenario coverage check

Every scenario of the five delta specs appears in at least one row above
or in `coverage.md`. The task 0.1 script checks the 101 scenario names
against both files.
