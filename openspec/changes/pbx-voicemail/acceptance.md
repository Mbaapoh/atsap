# Acceptance map: pbx-voicemail

Written at propose time for the product owner (D-94, `docs/TESTING.md`
§8). Authority:

- `docs/BRD.md`: FBR-R1-01 (voicemail-to-email), FBR-R1-08 (audit),
  BR-04 (access to recordings is controlled and audited), BR-11
  (retention);
- `docs/PRD.md`: §5.1, EPIC-03 (US-03.5, **AC-03.20** adopted by D-106
  VQ-8), EPIC-10 (AC-10.5–10.9), principles 3, 4 and 5, and INV-01,
  INV-03, INV-05, INV-07 and INV-10;
- `docs/hld/20-call-flow-catalogue.md`: PB-19;
- `docs/DECISIONS.md`: D-01 and D-05 (partner-owned deployment, data
  residency), D-47, D-87, D-91, D-101, D-104 and D-106;
- `docs/lld/LLD-09-reporting.md` §2, §4.5 (the object store and its
  owner decision, settled by D-106 VQ-2, VQ-11, VQ-13);
- the owner's answers of 2026-12-27, recorded as D-106 VQ-2, VQ-11 and
  VQ-14, for the platform storage rows (V19–V22, V24), which have no
  PRD story of their own.

The S3 and bring-your-own-bucket rows (the former V20 S3 half and V23)
moved with the split (D-106 VQ-15) to
`openspec/changes/recording-store-s3/acceptance.md`.

The UAT procedure `docs/uat/voicemail.md` is written and run at task 7.1.
The product owner walks console and API steps (Playwright on
http://localhost:5173, `curl`, or the generated clients) and reads email
in Mailpit (http://localhost:8025). **Every step that needs a real call
is an OWNER STEP.** It uses the owner's baresip phones 1001/1002 (UDP
5070/5071), and an outside caller is the rig's carrier simulator (the
`uat-inbound` path) or a third handset. The main session must ask the
owner before the phones are stopped or used, and restart them afterwards.

Every Verdict starts as `pending`. At task 7.2 the values are `accepted`,
`rejected (reason)` or `blocked (OWNER STEP)`.

**Personas**

| Persona | What they do here |
|---|---|
| Employee (extension owner) | Receives messages, reads the email, plays, saves and deletes in the console and by phone, sets the PIN |
| Caller | Reaches an unanswered extension, a flow option or a queue overflow, and leaves a message |
| Tenant administrator | Configures mailboxes and tenant settings, routes a flow option to a mailbox, listens with a reason |
| Supervisor | Must not be able to listen to others' voicemail |
| Partner developer | Does the same over the API (INV-07) |
| Partner operator (PLATFORM_ADMIN) | Runs the installation: its storage volume and platform key, and rotates the key with `rewrap` |

## 1. Scenario map

| # | Delta-spec scenario(s) | PRD story / AC | BRD / invariant | Catalogue | Persona | How it is accepted | Verdict |
|---|---|---|---|---|---|---|---|
| V1 | A new extension has a mailbox; Extensions that existed before voicemail have mailboxes; Deleting an extension deletes its mailbox; Mailboxes are isolated per tenant | US-03.5 | INV-10 | PB-19 | Tenant administrator, Partner developer | `voicemail.md` step 1: after the upgrade every existing extension shows a mailbox in the console; a new extension 1005 gets one; deleting 1005 removes it. Signed in to a second tenant, the administrator sees none of the first tenant's mailboxes, and `curl` naming one of them gives "not found". | pending |
| V2 | The owner sets where notices are sent; The owner cannot change the limits; A value outside its range is refused; A retention outside its range is refused | US-03.5; AC-10.9 | FBR-R1-08; principle 3 | PB-19 | Employee, Tenant administrator | Step 2: the owner of 1001 sets a notify email; the limits are read-only for them. The administrator sets 5 s and 3 days and is refused in plain words inside the dialog with the input kept; valid values save and appear in the audit log. | pending |
| V3 | An easy PIN is refused; A PIN is never shown again; A member cannot set someone else's PIN; Repeated failures lock the PIN; An administrator resets a locked PIN | AC-03.20 ("with a PIN") | BR-04 spirit; FBR-R1-08; INV-10 | PB-19 | Employee, Tenant administrator, Partner developer | Step 2: 1234 is refused, a good PIN saves, the page then shows "PIN set" and never the digits. `curl` as an agent against another extension gives `PermissionDenied`. After five wrong PINs by phone the console shows the PIN locked (OWNER STEP for the phone part); the administrator then sets a new PIN for 1001, the console shows it set and not locked, the new PIN works by phone at once, and the audit log shows the reset with the value redacted. | pending |
| V4 | A caller hears the unavailable greeting and leaves a message; A caller who reached a busy extension hears the busy greeting; A temporary greeting overrides the others while set; Without a greeting the name is used; Without a greeting or a name the number is spoken; The greeting can be skipped; Recording stops at the maximum length | **AC-03.20** ("a message of up to the mailbox's maximum length (3 minutes by default)"); US-03.5 | principle 5 (never silent) | PB-19 | Caller, Employee | Step 3: a carrier call to 1001's DID rings 20 s, the caller hears "the person at extension 1001 is unavailable", a beep, speaks 10 s and hangs up. `#` during the greeting skips it. With a busy greeting recorded, a call while 1001 is busy hears it. With a temporary greeting recorded, both cases hear the temporary greeting instead; after the owner deletes it in the console, the usual greeting returns. The default 3-minute limit stops a long message (OWNER STEP). | pending |
| V5 | No answer reaches the mailbox; A busy extension reaches the mailbox with the busy greeting; An extension with no phone registered reaches the mailbox at once; A disabled mailbox keeps today's behaviour; A flow's extension destination falls back to the mailbox | **AC-03.20** ("unanswered or busy extension") | INV-03 | PB-19 | Caller | Steps 3–4: no answer, busy (1001 on a call with call-waiting off) and 1001 unregistered all reach the mailbox with the right greeting; with the mailbox disabled the call ends unanswered as before (OWNER STEP). | pending |
| V6 | A message shorter than 2 seconds is discarded; A caller who hangs up during the greeting leaves nothing; A full mailbox is announced; Two callers race for the last place | AC-03.20 | — | PB-19 | Caller | Hanging up during the greeting or 1 s after the beep leaves nothing in the console. With `max_messages` 10 filled, the caller hears "mailbox full". The race is judged from the I test. | pending |
| V7 | A queue can send waiting callers to a mailbox: The maximum wait ends in a mailbox; A queue's mailbox destination must exist | US-03.9 with US-03.5 | INV-03 | IC-04, PB-19 | Tenant administrator, Caller | Step 5: the queue "Support" overflows to mailbox 1001 after 30 s; a waiting caller reaches the greeting and leaves a message (OWNER STEP). | pending |
| V8 | The application restarts during a message; A replayed recording is stored once | AC-03.20 ("sees the message") | INV-03; HLD-09 | PB-19 | Caller, Employee | Judged from the E test; optional PO walk: restart the app 5 s into a message, then the partial message is listed once. | pending |
| V9 | The owner sees new and saved messages; The owner plays a message in the browser; Saving and marking new move a message; Deleting asks for confirmation; Voicemail is not offered to a member without an extension | **US-03.5**; **AC-03.20** ("sees the message in the console"); AC-10.7, AC-10.8 | — | PB-19 | Employee | Step 6: the owner opens Voicemail, sees the message under New with caller, time and length, plays it in the page, saves it (moves to Saved), marks it new, deletes it after confirming. An agent with no extension sees no Voicemail entry. | pending |
| V10 | A message link opens the message; An expired message link says so; A deleted message's URL stops playing | **US-03.5** ("receive voicemail by email"); AC-03.20 | BR-04 | PB-19 | Employee | Step 7: the email link opens the message after sign-in; with the tenant link expiry set to 1 day and the clock past it (or an old message), the page says "This link has expired; open Voicemail". A copied playback URL stops working after deletion or 5 minutes. | pending |
| V11 | An administrator without a reason is refused; An administrator with a reason is audited; A supervisor cannot listen; Another tenant's message is not found | AC-10.8 | **BR-04**; FBR-R1-08; INV-10 | — | Tenant administrator, Supervisor, Partner developer | Step 8: the administrator's Listen asks for a reason; with "customer complaint review" it plays and the audit log shows the entry with the reason. The supervisor sees no messages of others and `curl` gives `PermissionDenied`. Another tenant's message id gives "not found". | pending |
| V12 | A new message lights the lamp; The last new message read turns the lamp off; A missed update is corrected | **AC-03.20** ("message lamp … within 10 seconds") | — | PB-19 | Employee | Step 3 and step 9: handset 1001's lamp lights within 10 s of the deposit and goes out within 10 s after the message is saved or deleted; the browser phone shows the same (OWNER STEP). If SPIKE-V2 fell back, judged with note (design D8). | pending |
| V13 | The owner hears a new message with their PIN; The own phone may skip the PIN; Another phone always needs the PIN; Deleting from the phone; A greeting is recorded by phone; A temporary greeting is recorded and removed by phone; The menu keys match Asterisk's defaults; Without a PIN the phone says to use the console; A flow's voicemail menu asks for the mailbox | **AC-03.20** ("plays it from their phone with a PIN, unless the tenant lets the owner's own phone skip it") | INV-10 | PB-19 | Employee, Caller | Step 9: 1001 dials `*97`, enters the PIN, presses 1, hears the message, `7` deletes it, the lamp goes out (LLD-03 §3.4 test A). With the own-phone PIN requirement off, `*97` from 1001 opens the menu without a PIN. `*98 1001` from 1002 needs 1001's PIN. Options `0` `1` records an unavailable greeting the next caller hears; `0` `4` records a temporary greeting, the next `*97` says it is set, and `0` `4` `2` removes it; `0` `5` changes the PIN; `8` answers "invalid option". The PO checks each offered key against Asterisk's `VoiceMailMain` defaults (design D6 table) (OWNER STEP). | pending |
| V14 | Emergency still comes first; Three wrong PINs end the call | INV-01 | INV-01 | — | Employee | `112` from 1001 still places the emergency call (E test; no live emergency call in UAT). Three wrong PINs end the call (OWNER STEP). | pending |
| V15 | A notice arrives with a link and no audio; Processing a message twice sends one email; A failing mail server is retried, then given up; A mailbox with nobody to notify; A full mailbox is reported once a day | **US-03.5**; **AC-03.20** ("email notice with a console link within 1 minute") | BR-04 (link, not audio; OD-3) | PB-19 | Employee | Step 7: Mailpit receives one email within 60 s with caller, time, length and the link, and no attachment. The retry, no-recipient and once-a-day rules are judged from I tests. | pending |
| V16 | An expired message is deleted; Audio of a deleted extension is removed; A retention change applies to new messages | **AC-03.20** ("kept for the tenant's retention period, then deleted") | **BR-11**; FBR-R1-08 | PB-19 | Tenant administrator | Judged from I tests with a fake clock; the PO checks the audit log shows a `retention` deletion after a 7-day retention with a back-dated message (rig data step in `voicemail.md`). | pending |
| V17 | Responses and events carry ids only | AC-10.6 | principle 4 | — | Partner developer | No `vm-` name, `recording:` URI, spool path, channel or endpoint on any screen, refusal, API response, event payload or email. | pending |
| V18 | A menu option goes to a mailbox; A menu option opens the voicemail menu; A missing or disabled mailbox is refused; A mailbox disabled after publish ends the call with a stated reason; Deleting an extension whose mailbox a flow uses; regression: A menu option enters a second-level flow, A menu option enters a queue, An external destination obeys the outbound policy, An external destination refused at dial time ends the call with a stated reason, Deleting an extension a flow uses, Deleting a flow another flow enters, Deleting a schedule a flow uses, Deleting a queue a flow uses | US-03.7; AC-03.7; AC-10.5, AC-10.9 | FBR-R1-06; INV-12 spirit | AD-06, PB-19 | Tenant administrator, Caller | Step 4: in Call flows, option 3 goes to Voicemail 1001 and option 9 to Voicemail menu; publish. A carrier call pressing 3 leaves a message; 9 asks for a mailbox (OWNER STEP). Disabling the mailbox and republishing is refused naming the node; deleting extension 1001 while the option uses its mailbox is refused naming the flow. Ring group is still not offered. The eight unchanged call-flows scenarios (second-level flow, queue and external destinations; deletion refusals for an extension, a flow, a schedule and a queue) are judged as regression: the archived `pbx-ivr-flow-graph` and `pbx-queues` tests stay green and the UAT of those changes is not repeated. | pending |
| V19 | A stored voicemail is unreadable on the local disk; An altered recording is refused; A recording moved to another tenant cannot be read | AC-03.20 ("kept"); US-03.5; D-106 VQ-11 | **BR-04**; INV-10 | PB-19 | Partner operator | `voicemail.md` step 10: after a message is left, the operator copies the file from the `atsapbx-recordings` volume and confirms it does not play in any audio player, while the console plays it. One byte changed by the operator makes the console say "This message's audio could not be read". | pending |
| V20 | A new installation stores locally with no setup; A default backend that cannot be used stops start-up | — (no PRD story); authority: owner answer 2026-12-27, **D-106 VQ-2, VQ-11** | D-01; principle 3 | — | Partner operator | Step 10: a fresh rig with no storage settings keeps messages locally. An unknown `ATSAPBX_RECORDING_STORE` value, or a storage directory the API cannot write, stops start-up with a log line naming the backend and the reason. (The S3 default is judged in `recording-store-s3`.) | pending |
| V21 | The spool copy is removed after the message is stored; A crash during the hand-off stores the message once; Unreachable storage keeps the recording until it can be stored; A forgotten spool file is removed; An orphaned stored object is removed | AC-03.20 ("sees the message") | **BR-04** (never in clear); principle 5 | PB-19 | Caller, Partner operator | Step 11: after a message, the engine spool is empty. With the store made unwritable , a caller leaves a message without noticing; the administrator sees the storage alert after 15 minutes; once storage is back the message appears once and the spool is empty. Crash and sweep rules are judged from U, I and E tests (OWNER STEP for the call). | pending |
| V22 | The browser plays through the platform, never the storage backend; A phone plays a message without leaving a clear copy | AC-03.20; AC-10.6 | **BR-04**; principle 4 | PB-19 | Employee | Step 6 with the browser's network panel: the audio request goes to the console's own address and expires; nothing names a storage location, key or path. Step 9: after `*97` playback ends, the operator lists the `media-play` volume and finds no file (OWNER STEP for the call). | pending |
| V24 | Rewrap moves every tenant key to the new platform key; Both platform keys decrypt during the rotation window; After rewrap only the new platform key is needed; An interrupted rewrap resumes; The old platform key cannot be dropped early | — (no PRD story); authority: architecture review at propose, **D-106 VQ-11, VQ-14** | BR-04; FBR-R1-08 (audit) | — | Partner operator | Step 13 (`voicemail.md`): with two tenants holding messages, the operator configures a new platform key as current and the old one as previous, restarts, runs `atsap-api storage rewrap --dry-run` (counts), stops a real run part-way with Ctrl-C, runs it again to completion, and runs it a third time (nothing left). Messages of both tenants play throughout. Each tenant's audit log shows one re-wrap with key ids only. Restarting without the old key then works, and every message plays; restarting without the old key *before* the rewrap had been refused with the old key id and the count. | pending |

## 2. PRD criteria in scope without their own scenario (judged at UAT)

| AC / rule | Persona | How it is accepted | Verdict |
|---|---|---|---|
| **AC-03.20** *(adopted, D-106 VQ-8; LLD-03 OD-11 with the product review's wording)*: "A caller who reaches an unanswered or busy extension can leave a message of up to the mailbox's maximum length (3 minutes by default); the owner receives an email notice with a console link within 1 minute, sees the message in the console, plays it from their phone with a PIN, unless the tenant lets the owner's own phone skip it, and the phone's message lamp shows unread messages within 10 seconds and turns off within 10 seconds once none is unread. Messages are kept for the tenant's retention period, then deleted." | Employee, Caller | Judged from V4, V5, V9, V12, V13, V15 and V16 together at 7.2 | pending |
| **US-03.5** "I receive voicemail by email and see my call history with recordings" | Employee | The voicemail half: V9, V10, V15. **"Call history with recordings"** is call recording, which is recording governance (LLD-09), not this change: judged there (X1) | pending |
| AC-10.5 complete deployment in the console (voicemail part) | Tenant administrator | Mailbox settings, tenant settings and the flow option to a mailbox done entirely in the console, with no file and no command | pending |
| AC-10.6 nothing reveals Asterisk | all | V17 | pending |
| AC-10.7 every console action is in the API | Partner developer | Every step of V2, V3, V9, V11 and V18, repeated with `curl` | pending |
| AC-10.8 permissions server-side and reflected | Employee, Supervisor | V3, V9, V11 | pending |
| AC-10.9 never report success that is not live | Employee, Tenant administrator | After every save, mark and delete the console shows what the server returned; a PIN shows "set", never digits | pending |
| INV-01 emergency first | — | V14 | pending |
| INV-03 no voicemail rule ends a connected call | — | The fallback runs only on an unanswered leg; a connected call is never moved to voicemail (U, E) | pending |
| INV-05 works with no AI | — | Nothing in the change touches AI; no transcription | pending |
| PRD accessibility (WCAG 2.2 AA) | Employee, Tenant administrator | axe in every B and R spec (D-103), plus a keyboard-only walk of the Voicemail page (play, save, delete with confirm, delete a greeting) with a screen reader announcing the folder change | pending |
| BR-04 at rest (owner answer B, 2026-12-27) | Partner operator | V19, V21, V22 and V24 together: no recording at rest in clear on the local backend, clear audio only transiently in the spool and in RAM, and a platform key that can be rotated | pending |

## 3. Misses, contradictions and deferrals (for the main session)

- **X1. US-03.5 "see my call history with recordings"** is call
  recording, not voicemail. It goes to recording governance (LLD-09),
  the next change (HANDOFF §1 row 2). US-03.5 is fully met only then.
- **X2. US-03.5 had no AC (A23).** Resolved by D-106 VQ-8: AC-03.20 is
  added to the PRD by task 0.2 and judged at 7.2.
- **X3. AC-03.20 "busy extension"** relies on the phone answering 486.
  A phone with call-waiting on rings instead, and the caller reaches the
  mailbox after 20 s with the unavailable greeting. Recorded in
  `voicemail.md`; configurable busy handling is `pbx-extension-routing`.
- **X4. Encryption at rest** is in scope (owner answer B, 2026-12-27;
  D-106 VQ-11) with platform key rotation (VQ-14), so the PO judges
  BR-04 on access control, audit **and** storage (V19–V22, V24). The S3
  backend and bring-your-own-bucket moved to `recording-store-s3`
  (VQ-15), which depends on the owner's approval of `minio-go` v7 and
  the MinIO image (VQ-13) and has its own acceptance map.
- **X7. Clear audio in transit inside the platform.** The engine spool
  holds a recording in clear until the hand-off commits, and tmpfs RAM
  holds a message while a phone plays it. This is stated, not hidden;
  it is the same terminating-media limitation DECISIONS records for
  calls. The PO accepts V21/V22 on the sweep and clean-up evidence.
- **X8. Real S3 providers** are `recording-store-s3`'s (its X-notes).
- **X5. Shared mailboxes (VQ-6)** and **greeting upload (VQ-4)** are
  deferred; neither is in US-03.5 or AC-03.20.
- **X6. Hot-desk lamps and AC-03.21** belong to `pbx-hot-desk`.
- **X9. "Press 0 for the operator"** during the greeting or after
  "mailbox full" is deferred to `pbx-extension-routing` (proposal "Out
  of scope"). Until then a caller who does not want to leave a message
  hangs up; principle 5 is still met (the caller always hears a
  greeting or "mailbox full", never silence).
- **X10. Forwarding a message to another mailbox and undelete** are
  deferred (proposal "Out of scope"); their Asterisk keys (8, 7-again)
  answer "invalid option".
- **X11. Temporary greeting** is in scope (D-106 VQ-16): V4 and V13.

## 4. Product owner review at propose (2026-12-27): CHANGES SUGGESTED

- **P1.** The options key map says it is the Asterisk `VoiceMailMain` map,
  but in Asterisk options 4 is the temporary greeting and 5 changes the
  password. Either use 4 = temporary greeting and 5 = PIN, or stop
  claiming the map is the same.
- **P2. Temporary greeting** (3CX and VitalPBX both have one; it overrides
  the others until it is removed) is missing and not deferred. Add it, or
  list it under Out of scope with the change that will own it.
- **P3. Caller presses 0 for the operator** during the greeting or on
  "mailbox full" is missing. Callers expect it, and principle 5 says the
  caller should never be left with nowhere to go. Defer it to
  `pbx-extension-routing` by name, or add it.
- **P4.** The "administrator set or reset any extension's PIN" requirement
  has no scenario and no row. Add a scenario: the administrator resets the
  PIN, the lock is cleared and the reset is audited.
- **P5. Rows missing from the map:** "Mailboxes are isolated per tenant"
  should go in V1, and "A caller who reached a busy extension hears the
  busy greeting" should go in V4.
- **P6. AC-03.20 wording.** Replace "up to 3 minutes" with "up to the
  mailbox's maximum length (3 minutes by default)". Replace "with a PIN"
  with "with a PIN, unless the tenant lets the owner's own phone skip it".
  Add "and turns the lamp off within 10 seconds once none is unread".
- **P7.** Message forwarding to another mailbox, and undelete within the
  session, are absent. Record them as deferred.
- **P8.** V20 and V23 have no PRD anchor. Cite the owner's answer of
  2026-12-27 (D-106 VQ-2, VQ-11, VQ-12) as their authority.

**Applied 2026-12-27** (proposal revision after the architecture and
product reviews): P1 the key map is Asterisk's default for every offered
function (design D6; V13); P2 temporary greeting added (VQ-16; V4,
V13); P3 deferred by name to `pbx-extension-routing` (X9); P4 scenario
"An administrator resets a locked PIN" (V3); P5 isolation in V1, busy
greeting in V4; P6 AC-03.20 wording (VQ-8, §2); P7 forward and undelete
deferred (X10); P8 V20 anchored to D-106 VQ-2, VQ-11, and V23 moved to
`recording-store-s3` anchored to VQ-2, VQ-12.
