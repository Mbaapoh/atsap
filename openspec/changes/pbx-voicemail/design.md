# Design: voicemail

Context: LLD-03 §3.4 (and §3.5, §3.13, §3.16 OD-3, OD-11), LLD-01 §11
(Program runner, `MediaStore`, `MailboxPublisher`), LLD-09 §4.5 (object
store), HLD-04 §10 (dependency graph), D-47, D-87, D-91, D-100, D-101,
D-104, and for storage LLD-09 §2, §4.5, §4.7, §6, D-01 and D-05. Read
those first. This file records only what the change decides on top of
the LLD and where it departs from it. A departure is marked
**Departure** with its reason. The decisions VQ-1 to VQ-16 are in
`proposal.md` and become D-106 (task 0.2). Storage is D11 to D14; the
voicemail design D1 to D10 uses it through the `RecordingStore` port.
The `s3` adapter, bring your own bucket and the storage endpoint rules
are the follow-up change `recording-store-s3` (D15 here points at it;
VQ-15); the industry comparison below is shared by both changes.

## D1. Scope substitutions (VQ-1)

LLD-03 §3.16 orders voicemail after `pbx-number-inventory`,
`pbx-extension-routing`, `pbx-presence` and `pbx-ring-groups`. None is
built. Voicemail depends on them only at three points, each substituted
here and taken over by the owning change later:

| LLD dependency | Substitute in this change | Taken over by |
|---|---|---|
| §3.6 step 8 (no answer → voicemail), DND, busy forward | A fixed fallback on extension calls: no answer in `VoicemailNoAnswerSeconds = 20`, busy (486), or no registered device (today's 480) → the extension's own mailbox when it is enabled (D3) | `pbx-extension-routing`: `extension_routing.no_answer_seconds` and the evaluation order replace the constant |
| §3.13 `feature_codes` table | `*97` and `*98` are fixed in `pbx/domain` as `DefaultVoicemailOwnCode`/`DefaultVoicemailAnyCode`, matched after the emergency matcher and before extensions (INV-01 order unchanged) | §3.13: the table makes them configurable; the constants become its defaults |
| §3.7 ring groups, §3.10 park fallback | Not reachable yet; the `voicemail` terminal shape is ready for them | their changes |

The **number** of a mailbox is the extension number. **Departure:** the
§3.5.5 numbering plan is not built; with no shared mailboxes (VQ-6) a
mailbox number never collides with anything but its own extension.

## D2. Data model (migrations 0036, 0038; storage 0037 in D11)

**0036** creates, as LLD-03 §3.4 item 5, with these narrowings:

- `voicemail_mailboxes`: `id`, `tenant_id`, `extension_id NOT NULL`
  (no shared mailboxes, VQ-6), `number`, `name`, `enabled`,
  `notify_email`, `max_messages`, `max_message_seconds`,
  `full_notified_on`, `last_mwi_at`. `UNIQUE (tenant_id, id)`,
  `UNIQUE (tenant_id, number)`, `UNIQUE (tenant_id, extension_id)`,
  `FOREIGN KEY (tenant_id, extension_id) REFERENCES extensions (tenant_id,
  id) ON DELETE CASCADE`.
  **Not created:** `attach_audio` (VQ-5), `pin_hash`, `pin_failures`,
  `pin_window_started_at`, `pin_locked_until` (shared-mailbox PIN, VQ-6),
  and `voicemail_mailbox_members` (VQ-6). A column with no behaviour is
  not shipped (the `pbx-queues` D3 rule).
- `voicemail_greetings` (`unavailable`, `busy`, `name` and `temporary`,
  one of each kind per mailbox; `storage_key` and `store_ref` instead of
  `object_key`, D4, D11). **Addition to the LLD:** the `temporary` kind
  (3CX, VitalPBX and Asterisk all have it; D6).
- `tenant_voicemail_settings` (`retention_days`, `email_link_days`,
  `require_pin_own_device`), created lazily on first read or write.
- `extension_pins` exactly as the LLD (Argon2id hash, `failures`,
  `window_started_at`, `locked_until`, `changed_at`).
- The **backfill**: one enabled mailbox per existing extension, named
  after the extension's display name. `CreateExtension` inserts the
  mailbox in its own transaction from now on; `UpdateExtension` keeps the
  mailbox number and name in step with the extension's.

**0037** is the recording store's (D11, slice 2). **0038** creates:

- `voicemail_messages` as the LLD, with `storage_key` (the
  `RecordingStore` key, D11) and `store_ref` (which backend it was
  written to) instead of `object_key`, plus `notify_attempts INT NOT NULL DEFAULT 0` and
  `next_notify_at TIMESTAMPTZ` (D7), and a partial index on
  `next_notify_at WHERE notified_at IS NULL AND NOT notify_failed`.
  `UNIQUE (tenant_id, storage_key)` makes the hand-off's replay
  idempotent (D12).
- `voicemail_purge_queue (tenant_id, storage_key, store_ref, reason,
  enqueued_at)`,
  filled by `AFTER DELETE` triggers on `voicemail_messages` and
  `voicemail_greetings`, so a cascade from a deleted extension still
  queues its audio for deletion (LLD: "objects removed by the retention
  sweeper within 1 h"). The sweeper deletes the object through
  `RecordingStore.Delete`, then the row.
- Four D-101 functions (flag-gated `FOR SELECT` policies, `REVOKE ALL
  FROM PUBLIC`, EXECUTE to `atsapbx_app`), each returning ids only:
  `voicemail_due_notices(limit)`, `voicemail_expired(limit)`,
  `voicemail_purge_due(limit)`, `voicemail_mwi_changed(since)`.

Every table: `ENABLE` + `FORCE ROW LEVEL SECURITY`, the
`app.tenant_id` policy and the grant to `atsapbx_app`; the engine role
gets nothing. The composite foreign keys enforce INV-10 in the schema.

## D3. How a caller reaches a mailbox

**The `voicemail` kind.** At start-up the application calls
`DestinationRegistry.Enable(FlowDestVoicemail)` and
`Enable(FlowDestVoicemailMain)`. Refs:

- `voicemail`: the JSON `{"mailbox_id": "<uuid>"}` in
  `FlowDestination.Ref`, parsed by `ParseVoicemailRef`
  (`ErrDestinationRefInvalid` on a bad UUID). The greeting played is
  `unavailable`.
- `voicemail_main`: no ref (like `hangup`); `Check` accepts an empty
  ref and refuses a non-empty one.

`GraphValidator` refuses a mailbox that is missing, disabled or another
tenant's ("not found" under RLS), naming the node, and locks it
`FOR KEY SHARE` at publish as it does extensions and queues. The D-91 D7
delete guard: `DeleteExtension` already refuses while an active revision
names the extension; it now also refuses while one names the
extension's mailbox (`MailboxInUse`, listing the flows). Disabling a
mailbox a flow uses is allowed (a call there ends as below), matching
how a disabled queue is treated at call time.

**Queue overflow.** `pbx/domain` adds `FlowDestVoicemail` to the queue
overflow kinds (`queue.go` allowed set). Telephony's `Leave` already
continues "as the IVR session does for that resolution", so it gains the
voicemail branch with no queue change.

**The no-answer fallback (VQ-1).** `IVRDestination` and
`InboundDecision` gain `NoAnswer *IVRTarget` and `RingSeconds int`.
pbx-core sets them when the destination is an extension whose mailbox is
enabled (direct DID, desk phone to extension, and the IVR adapter's
`extension` resolution): `RingSeconds = 20`, `NoAnswer = {Kind:
voicemail, Ref: {mailbox_id, greeting}}`. Telephony originates the leg
with that alerting timeout and, when the leg ends without answer
(timeout, 486 → greeting `busy`, 480/unregistered), calls
`InboundRouter.Continue(ctx, ContinueRequest{TenantID, CallID, Target,
Cause})`, which returns an `IVRResolution`. **Departure:** LLD-03
§3.5.1's `Continue` returns a full decision with a `RingPlan`; this
change narrows it to the resolution the IVR already understands, and
`telephony-call-control` widens it. A caller that hangs up first ends
the call as today. The caller leg is answered only when the voicemail
session starts (no answer → no billing change before it).

A `voicemail` target whose mailbox is missing or disabled at call time
resolves to `Refused: "voicemail_unavailable"` (480 before answer;
after answer, 3 s busy tone then hang-up), never silence.

## D4. Recording and the hand-off to the store (VQ-2, SPIKE-V1)

Telephony records with ARI `POST /channels/{id}/record` (`format=wav`,
`maxDurationSeconds`, `maxSilenceSeconds=10`, `terminateOn=#`,
`ifExists=fail`, `beep=false`, `name=vm-<random 128-bit hex>`). The
finished file is an engine **stored recording** in the engine spool, on
a new persistent compose volume `asterisk-spool` mounted at
`/var/spool/asterisk/recording` (today the spool is inside the container
and would be lost on re-creation). The spool is the **only** place a
recording exists in clear, and only until the hand-off (D12) has stored
it encrypted and committed its message.

Before the record command, pbx-core allocates the message id and the
storage key `<tenant>/voicemail/<mailbox>/<message>` and opens a hand-off
journal row (D12) naming the spool name, the key and the purpose
`voicemail`. On `RecordingFinished` the hand-off encrypts the spool file
into the `RecordingStore`, then calls `VoicemailService.Deposit` with the
key, then deletes the spool file. **Departure:** LLD-03 step 3's
`MediaStore.Store(engineName, objectKey)` becomes this journaled
hand-off, shared with call recording (LLD-09 §4.5 "Clean only after the
outbox commit" is the same rule).

Telephony owns two narrow ports; neither knows what voicemail is:

```go
type EngineSpool interface { // telephony/ports; ACL over ARI stored recordings
    Open(ctx context.Context, name string) (io.ReadCloser, int64, error) // GET /recordings/stored/{name}/file
    Delete(ctx context.Context, name string) error                       // DELETE /recordings/stored/{name}; idempotent
    List(ctx context.Context, prefix string, olderThan time.Time) ([]SpoolEntry, error) // sweeps and recovery
}
type MediaStager interface { // telephony/ports; a stored recording made playable to the engine (D14)
    Stage(ctx context.Context, tenant TenantID, key string) (mediaURI string, release func(), err error)
}
```

`EngineSpool` reads through ARI, so it works whether or not the engine
shares a file system with the API (D-08 media nodes). pbx-core stores
only `storage_key` and `store_ref`. No key, spool name, URI or path
reaches an API response, event or log line above debug (PRD principle 4).

**SPIKE-V1 (task 0.3)** decides `MediaStager` (design D14):

| Option | Test | Fallback |
|---|---|---|
| (a) the API decrypts into `play-<random>.wav` on a **shared tmpfs volume** `media-play` (RAM only) mounted in both containers; the engine plays `sound:<path>`; the file is removed on release | play a 30 s message to a baresip phone and to the browser phone; skip, stop and DTMF mid-playback; confirm the file is gone after `PlaybackFinished`, stop and hang-up; measure start latency | — |
| (b) `sound:http://app:8080/internal/media/<one-use token>` through the engine's HTTP media cache, the engine cache directory on tmpfs | as (a); confirm the cache entry is purged or expires and is on tmpfs | used if (a) fails, and for a media node without the shared volume |

Also measured: `ChannelRecordingFinished` arrives after `#`, silence,
max and hang-up (LLD: it follows `ChannelHangupRequest`) with a
duration; `ifExists=fail` refuses a reused name; `GET
/recordings/stored/{name}/file` streams a finished file. Results and the
option taken are recorded under "Spike results" before slice 1.

## D5. Browser playback (VQ-9)

`GetVoicemailPlaybackURL{id, reason?}` checks access (D9), writes the
access record and returns `{url, expires_at}` from
`RecordingStore.SignedURL(tenant, storage_key, 5 min)` (D13): `url` is
`/media/rec/<token>` on the platform's own origin, where `token` is
`base64url(tenant|key|exp|nonce) + "." + HMAC-SHA256` keyed by the new
installation secret `ATSAPBX_MEDIA_SIGNING_KEY` (generated by the
installer and `make env` like the other secrets; the app refuses to
start without it when the store is wired). The token never leaves the
platform in a form that names the key: the payload is sealed with
AES-256-GCM under a key derived from the same secret, so the URL is
opaque. The HTTP handler verifies the signature and expiry in constant
time, asks the namespace's registered authoriser whether the key may
still be played (voicemail: the message row exists for that tenant under
RLS, so a deleted message stops playing at once), and streams
`RecordingStore.Get` decrypted, as `audio/wav`, with `Range` support and
`Cache-Control: private, no-store`. The token names one recording and
expires after at most 5 minutes; it is not tied to the session cookie,
so the `<audio>` element can fetch it, which is the presigned-URL
pattern. **A bucket's own presigned URL is never used:** it would hand
the browser ciphertext it cannot decrypt (D13). No new dependency
(stdlib `crypto/hmac`, `crypto/aes`, `crypto/cipher`).

## D6. Sessions on the call: deposit and retrieval

Telephony gets a **Program runner subset** (LLD-01 §11) behind a port it
owns and pbx-core implements:

```go
type VoicemailSession interface { // telephony/ports; one per call while in voicemail
    Start(ctx context.Context) ([]MediaCommand, error)
    On(ctx context.Context, ev MediaEvent) ([]MediaCommand, error)
}
// MediaCommand: Answer | Play{Media []string} | PlayStored{Key} | StopPlayback | Collect{Max, Terminator, InterDigit, Timeout}
//             | Record{MaxSeconds, MaxSilence, TerminateOn} | Hangup{Reason, BusyTone}
// MediaEvent:   Digit | Collected{Digits} | PlaybackFinished | PlaybackFailed
//             | RecordingFinished{Name, Duration, Cause} | RecordingFailed | Timeout | CallerLeft
```

`IVRResolution` gains `Voicemail VoicemailSession`; `InboundDecision`
gains the same field for `*97`/`*98`. Telephony executes commands in
order over `MediaGateway`, feeds events back, and never interprets
voicemail. pbx-core's sessions are thin: they call the pure
`BuildDeposit` and `RetrievalStep` and do the I/O those ask for
(deposit row, PIN check, message list, mark, delete, greeting save).

- **Deposit** (LLD-03 §3.4 item 3): `Answer` → `Play(greeting)` →
  `Play(beep)` → `Record`. Greeting precedence: the `temporary` greeting
  when one is set, whatever the reason the call arrived (as Asterisk's
  `temp` greeting); else the mailbox's greeting of the requested kind;
  else the `name` greeting + `vm-isunavail` or `vm-isonphone`; else
  `vm-theperson` + the number as digits + the same.
  `#` during the greeting skips to the beep. Full mailbox: `vm-mailboxfull`
  then `Hangup{voicemail_full}`. A recorded greeting is played with
  `PlayStored{Key}`, which telephony stages through `MediaStager` and
  releases when the playback ends (D14). On `RecordingFinished` (any
  cause, including the caller hanging up) the session marks the hand-off
  finished (D12), which stores the audio and calls
  `VoicemailService.Deposit`; under 2 s the spool file is deleted and
  nothing is stored.
- **Retrieval**: `RetrievalStep(state, ev) → (state, commands)` is pure.
  **The key map is Asterisk `VoiceMailMain`'s default for every function
  offered** (product review P1; Asterisk's `app_voicemail` documentation
  and its `vm-*` prompts), so desk-phone users need no retraining:

  | Level | Keys |
  |---|---|
  | Main menu | 1 play new messages; 2 change folder, then 0 New, 1 Saved (Asterisk's INBOX and Old); 0 mailbox options; `*` help; `#` exit |
  | A message | 4 previous; 5 repeat; 6 next; 7 delete; 9 save; `*` help; `#` exit. While it plays: `*` rewind 3 s, `#` skip ahead 3 s (Asterisk `skipms` default) |
  | Mailbox options | 1 unavailable greeting; 2 busy greeting; 3 name; 4 temporary greeting (none set: record one; one set: 1 re-record, 2 remove); 5 change the PIN; `*` back |

  Not offered, and so answered with `vm-invalid` and the menu again: 3
  advanced options (reply, call back, envelope, outgoing call), 8
  forward to another mailbox (deferred, proposal "Out of scope"), and
  the folders Work, Family and Friends. Two simplifications, stated:
  9 saves straight to Saved (Asterisk asks for a folder; there is one),
  and 7 deletes at once (Asterisk marks the message and 7 again undoes
  it until exit; undelete is deferred). When a temporary greeting is
  set, the main menu starts with `vm-tempgreetactive`, as Asterisk's
  `tempgreetwarn`. Playing a message to its end moves it
  `NEW → SAVED`. `7` deletes and moves to the next. Greeting recording
  uses `Record{max 60 s}` then `1` accept, `2` re-record, `*` cancel; an
  accepted greeting goes through the same hand-off under
  `<tenant>/voicemail/<mailbox>/greeting-<kind>-<id>`, and the replaced
  one is queued for purge; removing the temporary greeting queues its
  audio for purge the same way. Messages play with `PlayStored`.
  Changing the PIN collects it twice and applies `ValidatePin`.
- **Collect** is new to telephony's media path (the IVR's direct-dial
  collect is inside the IVR session): `Collect{Max, Terminator '#',
  InterDigit 3 s, Timeout}` buffers digits and returns `Collected`.

**Greetings by phone only (VQ-4).** `DeleteMailboxGreeting` (any kind,
including `temporary`) is the only console greeting action. **Departure:** LLD-03 `SetMailboxGreeting`
(upload) is deferred to the prompt library.

## D7. Deposit, notifier and the mailbox-full email (VQ-3)

`VoicemailService.Deposit(cmd)` runs one transaction: `SELECT … FOR
UPDATE` on the mailbox; refuse when disabled; count messages and refuse
`ErrMailboxFull` at `max_messages` (the concurrent loser hears
`vm-mailboxfull`); insert the `NEW` row with `expires_at = received_at
+ retention_days` and `next_notify_at = now()`; append the outbox
`pbx.voicemail_deposited` event; commit; then publish MWI (D8).
Idempotent on `storage_key` (hand-off replay, D12). A full mailbox found
at deposit time (the concurrent loser) deletes the stored object.

**Notifier. Departure (VQ-3):** LLD-03 step 6 uses a NATS durable
consumer `pbx-voicemail-notify`. Here a worker polls every 5 s through
`voicemail_due_notices` (D-101), then per tenant under RLS: lock the row
`FOR UPDATE SKIP LOCKED`, skip if `notified_at` is set, pick recipients
(`notify_email`, else the extension owner's sign-in email through
identity's `PrincipalReader`; none → mark `notify_failed`, reason
`no_recipient`), send through the narrow `VoicemailMailer` port (wired in
`cmd/` to `internal/mail`), then set `notified_at`. On a send error:
`notify_attempts + 1`, `next_notify_at` at 30 s, 2 min, 10 min, 1 h, then
`notify_failed = true`. At-least-once with a row lock means one email
per message across instances. Target: sent within 60 s of the deposit.

The notice is plain text: the caller number and name, received time in
the tenant's time zone, length, the mailbox number, and the link
`<console>/voicemail/<message id>`. It carries **no audio, token, storage
key or engine identifier**. The link needs a sign-in; the console shows
"This link has expired; open Voicemail" when `received_at +
email_link_days` has passed, and the message itself stays listed.

**Mailbox full**: the LLD conditional update on `full_notified_on`
(tenant-zone date); a returned row sends one email that day.

## D8. Message waiting lamps (VQ-10, SPIKE-V2)

> **Amended by SPIKE-V2 (2026-12-27):** the engine also enables `res_ari_mailboxes`; the projector writes the mailbox to both `ps_endpoints.mailboxes` and `ps_aors.mailboxes` and sets `ps_endpoints.mwi_subscribe_replaces_unsolicited = 'yes'` (a new realtime column in this change's migration, engine read grant, reconciled). See "Spike results (0.3 SPIKE-V1, 0.4 SPIKE-V2)". Playback to a phone uses option (a): a tmpfs volume shared by the API and engine (API uid / engine gid, mode 2750, files 0640, 8 kHz mono WAV, removed only after playback ends).

- **Engine.** The Dockerfile runs `menuselect/menuselect --enable
  res_mwi_external --disable app_voicemail
  --disable app_minivm` before `make`. ARI `PUT /mailboxes/{name}` then
  owns the counts (`res_ari_mailboxes`).
- **Projection.** The extension projector writes `ps_endpoints.mailboxes
  = 'vm_<mailbox id hex>'` (the column already exists, migration 0004)
  so the endpoint sends unsolicited NOTIFYs. The browser endpoint gets
  the same. Mailbox names carry no tenant name or number.
- **Publisher.** Telephony port `MailboxPublisher.Set(ctx, name, new,
  old)` and `Delete(ctx, name)` (LLD-03 §3.5.1). pbx-core calls it after
  every commit that changes counts (deposit, mark, delete, retention,
  phone play), outside the transaction; a failure is logged.
- **Reconciler.** Every 60 s, `voicemail_mwi_changed(now − 10 min)`
  republishes mailboxes whose counts changed; on start, every mailbox.
  `last_mwi_at` records the last publish.

**SPIKE-V2 (task 0.4)**, on the rig: rebuild the engine with the
menuselect line; confirm the engine starts with realtime PJSIP, `PUT
/mailboxes/vm_x?newMessages=1&oldMessages=0` makes baresip show a
waiting message and the browser endpoint receive a NOTIFY
(`Messages-Waiting: yes`), and `0` clears it, within 10 s (AC-03.20).
**Fallback:** if `res_mwi_external` cannot drive realtime endpoints,
lamps are recorded as a known limitation in `docs/uat/voicemail.md`, the
console counts still show, and slice 4's MWI task is reduced to the
console badge; AC-03.20's lamp clause is then judged "accepted with
note".

## D9. Access, privacy and audit (VQ-7)

| Who | List and play | Mark, delete | Mailbox settings | PIN |
|---|---|---|---|---|
| The extension's owner (D-87 `ExtensionAssignment`), `pbx.self.voicemail` | own mailbox | own | notify email | own extension |
| TENANT_ADMIN, `pbx.voicemail.read_any` | any mailbox **with a reason** for playback; the list shows caller, time and length only | `pbx.voicemail.write` | all fields, enabled, limits; tenant settings | reset any (`pbx.voicemail.write`); a reset clears `failures`, `window_started_at` and `locked_until` in the same `UPDATE`, and is audited redacted |
| SUPERVISOR, AGENT without ownership | nothing (`PermissionDenied`, or "not found" for a mailbox id they cannot see) | — | — | — |

- A non-owner's `GetVoicemailPlaybackURL` without `reason` is
  `InvalidArgument` "Give a reason to listen to someone else's
  voicemail"; with one, an `audit_logs` row `voicemail.listened` with
  actor, mailbox, message and reason (BR-04, LLD-09 shape). An owner's
  play writes an access log line (no audit row, D-65).
- Audited: mailbox changes (before/after), settings, PIN set or reset
  (value redacted at construction), greeting deletion, every message
  deletion with its reason, and platform key re-wraps (D13; storage
  connections are audited by `recording-store-s3`).
- Events: `pbx.voicemail_deposited`, `pbx.voicemail_folder_changed`,
  `pbx.voicemail_deleted {reason}`; ids and numbers only.
- PIN brute force: three per call, then `Hangup{pin_failed}`; five per
  15 minutes per extension lock it for 15 minutes (`extension_pins`
  window columns, `UPDATE … RETURNING`). A locked PIN plays
  `vm-incorrect` the same way as a wrong one, so the lock is not an
  oracle; the console shows the lock to the owner.
- Phone actions authorise by the extension (it registered with its
  credential) plus the PIN; no principal is involved (LLD-03 §3.5.3).

## D10. API and console

RPCs on `PbxService`, names and refusal texts from LLD-03 §3.4 item 7:

- slice 1: `ListMailboxes`, `GetMailbox`, `UpdateMailbox`,
  `SetPhonePin`, `GetVoicemailSettings`, `UpdateVoicemailSettings`;
- slice 4: `ListVoicemails`, `GetVoicemail`, `GetVoicemailPlaybackURL`,
  `MarkVoicemail`, `DeleteVoicemail`, `DeleteMailboxGreeting`.

`Mailbox` carries `extension_number`, the new and saved counts, which
greetings exist (booleans for unavailable, busy, name and temporary) and whether a PIN is set and whether it is
locked; never a hash, storage key, store or endpoint. `GetVoicemail` exists so
the email deep link can load one message.

Console (`features/voicemail`):

- **Voicemail** (`/voicemail`, `/voicemail/:id`), offered with
  `pbx.self.voicemail` to members who own an extension, and to
  administrators. Mailbox chooser when the person owns several
  extensions. Tabs New and Saved; each row: caller, time, length, Play
  (an `<audio>` element on the minted URL, re-minted on expiry), Save or
  Mark new, Delete (confirm dialog). Settings panel: notify email, Set
  phone PIN (entered twice, never shown), greetings recorded (delete
  each).
- **Administrators:** a mailbox list (number, owner, new, saved,
  enabled, limits) with an edit dialog; a Voicemail settings dialog;
  "Listen" on someone else's message opens a reason dialog first.
- **Destination pickers:** the flow editor offers **Voicemail** (mailbox
  chooser) and **Voicemail menu**; the queue form's three overflow
  pickers offer **Voicemail**.

Refusals show inside the open dialog. Every B and R spec imports `test`
from `./support/test` (axe, D-103). The media route and both new kinds
are documented in `docs/API.md` and the OpenAPI. The Recording storage
settings page belongs to `recording-store-s3` (D15).

## D11. The recording store: one port for every recording (VQ-2)

**Where it lives.** HLD-04 contexts communicate through ports; shared
infrastructure (`internal/postgres`, `internal/nats`, `internal/mail`)
belongs to no context and imports none. LLD-09 §2 already places the
object store there ("shared infrastructure `internal/objectstore`, like
`internal/postgres`; used by telephony (put) and reporting (get, delete)
through their own ports"). This change creates it as
**`api/internal/recordingstore`**, so pbx-core (voicemail, now),
telephony (call recording capture) and reporting (recording governance)
all reuse it. **Departure:** LLD-09's `internal/objectstore.ObjectStore`
becomes `internal/recordingstore.RecordingStore`, with encryption inside
the store rather than in each caller, and the owner decision LLD-09 §4.5
is settled by VQ-2, VQ-11 and VQ-13. An archtest rule (task 2.0c) adds
`atsap-api/internal/recordingstore` to `isolatedContexts`
(`api/internal/archtest/boundary.go`) with the forbidden prefixes
`atsap-api/internal/pbx`, `/telephony`, `/identity`, `/reporting` and
`/licensing`: every bounded context that exists today, so the store
cannot import any of them. The same rule is mirrored as a depguard
entry in `.golangci.yml` for fast feedback. Whatever the store needs
from a context is a port the store declares and `cmd/` wires: the
hand-off's `Completer`, the media route's namespace authoriser, the
orphan sweep's `KeyOwner` and the rewrap's `Auditor` (D12, D13). A
recordingstore package that must know who the caller is (the storage
RPC service of `recording-store-s3`) follows the `licensing/rpc`
pattern (console-apis-phase-a D1): it is mounted behind identity's auth
interceptor with its own `TenantID` matcher, and declares an
`Authority` (`RequirePermission(ctx, tenant, action)`) and an `Auditor`
that `cmd/` satisfies over identity, so it never imports identity.
HLD-04 gains a "Shared infrastructure modules" note (task 0.2).

```go
// internal/recordingstore — the port consumers see (plaintext in, plaintext out)
type RecordingStore interface {
    Put(ctx context.Context, tenant TenantID, key Key, r io.Reader, o PutOptions) (Stored, error) // encrypts; returns store_ref, size
    Get(ctx context.Context, tenant TenantID, ref StoreRef, key Key, rng *ByteRange) (io.ReadCloser, Info, error) // decrypts while streaming
    SignedURL(ctx context.Context, tenant TenantID, ref StoreRef, key Key, ttl time.Duration) (string, time.Time, error) // platform URL, ttl ≤ 5 min (D13)
    Delete(ctx context.Context, tenant TenantID, ref StoreRef, key Key) error // not-found is success
    Stat(ctx context.Context, tenant TenantID, ref StoreRef, key Key) (Info, error) // plaintext size, written at
}
// internal/recordingstore — what an adapter implements (ciphertext only, no crypto)
type Backend interface {
    Put(ctx context.Context, path string, r io.Reader, size int64) error // atomic: whole object or nothing
    Get(ctx context.Context, path string, rng *ByteRange) (io.ReadCloser, int64, error)
    Stat(ctx context.Context, path string) (BlobInfo, error)
    Delete(ctx context.Context, path string) error // not-found is success
    List(ctx context.Context, prefix string, after string, limit int) ([]BlobInfo, error) // orphan sweep only
}
```

- **Keys.** `Key` is built only by constructors that take typed ids:
  `VoicemailMessageKey(tenant, mailbox, message)` →
  `<tenant>/voicemail/<mailbox>/<message>`, and `VoicemailGreetingKey`
  → `<tenant>/voicemail/<mailbox>/greeting-<kind>-<id>`. Every segment is
  a UUID or a fixed word, so a key can never traverse a path or name a
  person or number. Recording governance adds `<tenant>/calls/…`. A
  tenant's own bucket (`recording-store-s3`) may add a prefix in front.
- **`store_ref`** (stored on every row that owns a recording) names the
  backend the object was written to. This change writes only
  `platform:local`; `recording-store-s3` adds `platform:s3` and
  `tenant:<store id>` with no schema change. Reads and deletes always
  use the row's `store_ref`; only writes use the tenant's current
  backend, through a resolver that has one entry here. A change of
  backend therefore never strands a recording.
- **`List`** is beyond the five operations consumers use; it is on the
  `Backend` only, for the orphan sweep (D12).
- **Errors:** `ErrNotFound`, `ErrUnavailable` (retry), `ErrRefused`
  (credentials, bucket, permissions; not retried until the configuration
  changes), `ErrCorrupt` (authentication failed on decrypt).

**Adapters.**

| Adapter | Package | What it is | Default |
|---|---|---|---|
| `local` | `recordingstore/local` | Files under `ATSAPBX_RECORDING_LOCAL_DIR` (default `/var/lib/atsapbx/recordings`) on a new compose volume `atsapbx-recordings` mounted **in the API only**. Write to `<path>.partial`, `fsync`, rename, `fsync` the directory; files `0600`, directories `0700`; ranged reads with `os.File.ReadAt`. Zero setup; suits on-prem and small partners. | yes |
| `s3` | `recordingstore/s3` | **Not in this change** (VQ-15): any S3-compatible service, as the installation default or a tenant's own bucket, written against this change's `Backend` contract suite by `recording-store-s3`, gated there on the owner's approval of its client library (VQ-13). | — |

The engine never mounts the store volume: it shares only the spool
(`asterisk-spool`) and the playback tmpfs (`media-play`, D14) with the
API. **Refinement of the owner's brief** ("a filesystem volume shared
with Asterisk"): sharing is limited to those two, since the engine never
needs the encrypted store and keeping it out of the engine's reach is
the stronger default.

**Platform default.** `ATSAPBX_RECORDING_STORE` = `local` (the default
and, in this change, the only value; `recording-store-s3` adds `s3` and
its `ATSAPBX_RECORDING_S3_*` keys). At start-up the default backend is
probed with a test write, read and delete of `_atsapbx/probe-<random>`;
a failure stops start-up with the backend and the reason, never a
secret. An unknown value fails start-up (the D-102 rule).

**Migration 0037** (slice 2):

- `tenant_storage_keys (tenant_id, version, kek_id, wrapped_key BYTEA,
  created_at, retired_at)`, `PRIMARY KEY (tenant_id, version)`, one
  active version per tenant (partial unique index on `retired_at IS
  NULL`).
- `recording_handoffs (tenant_id, id, purpose, spool_name, storage_key,
  store_ref, meta JSONB, state, duration_ms, attempts, next_attempt_at,
  last_error, created_at, updated_at)`; `UNIQUE (spool_name)`, `UNIQUE
  (tenant_id, storage_key)`. `meta` holds ids only (mailbox, message,
  caller number and name for the deposit).
- D-101 functions, flag-gated as 0016, each returning ids only:
  - `recording_handoffs_due(limit)`: ids and tenant ids of rows whose
    `next_attempt_at` has passed;
  - `recording_spool_known(names text[])`: which of the given spool
    names have a hand-off (spool names carry no tenant, so this read is
    cross-tenant);
  - `storage_keys_wrapped_by(kek_id text, limit)`: tenant ids and
    versions of data keys still wrapped by that platform key (the
    rewrap, D13);
  - `storage_kek_ids_in_use()`: each `kek_id` with a count of keys, no
    tenant ids (the start-up check, D13).
- **Not a D-101 function: the orphan sweep's ownership check.** It is
  single-tenant (every key starts with its tenant id), so it is a plain
  query under that tenant's RLS: the hand-off journal's own lookup in
  `recordingstore/postgres`, plus each registered `KeyOwner` for the
  namespace (voicemail's, in `pbx/postgres`, wired in `cmd/`, looks in
  `voicemail_messages`, `voicemail_greetings` and
  `voicemail_purge_queue`; recording governance registers its own). No
  function is replaced by a later migration.
- RLS, FORCE RLS, grants to `atsapbx_app`; the engine role gets nothing.

## D12. The hand-off: spool → encrypted store → owner commit → spool delete

A journaled, at-least-once pipeline in `recordingstore/handoff`, with
idempotent steps, so a crash at any point resumes to exactly one object
and one owner row.

| State | Entered when | Next step (worker) | Crash here means |
|---|---|---|---|
| `recording` | pbx opens the row before `record` | wait for `Finished`; recovery treats a row older than max length + 2 min whose spool file exists and is not live as finished, with the duration read from the WAV header | spool file may be partial; it is complete once the engine closes it |
| `finished` | `RecordingFinished{duration}` | under the minimum (voicemail 2 s): delete spool, delete row. Else stream `EngineSpool.Open` → encrypt → `Backend.Put(path)` → `Stat` (ciphertext size equals the expected size) | re-upload overwrites the same path with a fresh ciphertext; the put is atomic |
| `uploaded` | `Put` and `Stat` succeed | call the purpose's `Completer.Complete(ctx, handoff)` (voicemail: `Deposit`, idempotent on `storage_key`; a refusal such as `ErrMailboxFull` deletes the object and the spool file) | `Complete` is replayed; the unique key makes it a no-op |
| `committed` | `Complete` returns | `EngineSpool.Delete(spool_name)`, then delete the row | delete is idempotent |

- **Retries.** `ErrUnavailable` backs off 30 s, 2 min, 10 min, then
  every 30 min (the LLD-09 §4.8 shape), and never deletes the spool
  file. After 15 minutes of failure an alert is raised once per tenant
  and backend (an audit-visible `storage.unavailable` event and a
  console banner for the tenant administrator). `ErrRefused` (for
  example credentials revoked on a bucket, `recording-store-s3`) is
  retried every 30 min too, since an administrator can fix it. **A
  recording is never written to another backend than the one its tenant
  uses** (data residency; `recording-store-s3` relies on this rule for
  tenant buckets).
- **Spool guard.** When the spool volume has less than
  `recording.min_free_disk` free (LLD-09 §4.10), new deposits are
  refused as `voicemail_unavailable` (D3), which the caller hears as an
  ordinary failure, never as a storage error.
- **Who runs it.** A worker every 5 s plus a wake-up on `Finished`;
  `FOR UPDATE SKIP LOCKED` per row under the tenant's RLS after the
  D-101 due-list, so two instances never upload the same row at once.
- **Orphan sweeps** (every 10 min, in the same package):
  - **spool:** `EngineSpool.List("vm-", older than 1 h)` minus
    `recording_spool_known` → deleted, so a clear file never lingers;
  - **store:** `Backend.List` older than 24 h, grouped by the tenant id
    that starts each key; for each tenant, under its RLS, the keys
    neither the hand-off journal nor the namespace's `KeyOwner` owns
    (D11) → deleted, logged with counts only. It runs only under the
    platform's own key prefix, so it never touches anything else in a
    backend it shares (a tenant's own bucket, `recording-store-s3`).
- **Completer** is an interface in `recordingstore/handoff`
  implemented by pbx (`VoicemailDepositCompleter`) and wired in `cmd/`;
  recordingstore never imports pbx.

## D13. Encryption at rest on every backend (VQ-11)

**Envelope encryption,** all from the Go standard library (`crypto/aes`,
`crypto/cipher`, `crypto/hkdf`, `crypto/rand`); no new dependency.

- **Platform key (KEK).** `ATSAPBX_STORAGE_KEK` (32 random bytes,
  base64) and `ATSAPBX_STORAGE_KEK_ID`, generated by the installer and
  `make env`. Missing or malformed → the app refuses to start once the
  store is wired. A `KeyWrapper` port hides it so an external KMS can
  replace it later (out of scope, as LLD-09 puts tenant KMS keys in R2);
  it holds the current and, during a rotation, the previous KEK (see
  "Platform key rotation" below).
- **Tenant data key (DEK).** 32 random bytes per tenant, created on the
  tenant's first write (`INSERT … ON CONFLICT DO NOTHING`, then read, so
  two first writers agree), stored only as `AES-256-GCM(KEK, DEK, AAD =
  "atsapbx-dek-v1" | tenant_id | version)`. Unwrapped keys are cached in
  process memory for 10 minutes (no Redis, D-56).
- **Per-object key.** `HKDF-SHA256(DEK, salt = 32 random bytes per
  object, info = "atsapbx-rec-v1" | tenant_id | key)`. A fresh key per
  object removes any nonce-reuse limit on the tenant key, and binding
  the tenant and the key path means a recording copied to another
  tenant's or another message's path fails to decrypt.
- **Format v1** (streaming, ranged):
  `header = "ATSR" | version 1 | dek version (4 B) | salt (32 B) |
  chunk size (64 KiB)`, then chunks `AES-256-GCM(object key, nonce =
  chunk index (11 B) | last-chunk flag (1 B), plaintext chunk, AAD =
  header)`. The counter nonce with a final-chunk flag (the STREAM
  construction) detects reordering and truncation; a ranged read maps
  plaintext offsets to whole chunks, so playback `Range` requests and
  S3 ranged `GET`s work on encrypted objects. An authentication failure
  returns `ErrCorrupt` before the failing chunk is released.
- **Server-side encryption** on S3 (`recording-store-s3`) is optional
  and additive; the object is already ciphertext when it leaves the API.
- **Tenant key rotation.** A new tenant DEK version encrypts new objects
  while old versions stay readable (the header names its version).
  Re-encrypting old objects is out of scope.
- **Platform key rotation: `rewrap` (in scope, VQ-14; architecture
  review).** The `KeyWrapper` holds a keyring: the current KEK
  (`ATSAPBX_STORAGE_KEK`, `_KEK_ID`), which wraps every new DEK, and an
  optional previous one (`ATSAPBX_STORAGE_KEK_PREVIOUS`,
  `_KEK_PREVIOUS_ID`); it unwraps by the row's `kek_id`. The operator
  rotates in four steps: (1) generate a new KEK and id, configure it as
  current and the old pair as previous, restart; (2) run
  `atsap-api storage rewrap`; (3) when it reports none left, remove the
  previous pair and restart; (4) destroy the old KEK.
  - **The command** (in `recordingstore/keys`, run from `cmd/atsap-api`
    as the `storage` subcommand beside `admin` and `pbx`): it pages
    through `storage_keys_wrapped_by(previous id, 100)` (D-101), and for
    each row, in that tenant's transaction under RLS, unwraps with the
    previous KEK, re-wraps with the current one (AAD unchanged:
    `"atsapbx-dek-v1" | tenant_id | version`), and
    `UPDATE … SET wrapped_key, kek_id WHERE tenant_id, version AND
    kek_id = previous id`, then writes a `storage.key_rewrapped` audit
    row (old and new key ids, no key material) through an `Auditor`
    port that `cmd/` wires to identity's audit log (D11).
  - **Idempotent and resumable:** progress is the data itself (rows
    still under the previous id); the conditional `UPDATE` makes a row
    rewrapped by a concurrent or earlier run a no-op, so an interrupted
    run is simply run again and a run after completion changes nothing.
    `--dry-run` prints the count left per key id. The in-memory DEK
    cache needs no flush: the DEK itself does not change.
  - **The old KEK is kept until rewrap completes:** at start-up,
    `storage_kek_ids_in_use()` must name no id outside the keyring;
    otherwise start-up stops naming the missing id and the count, never
    key material. So the previous key cannot be dropped early by
    mistake.
  - **Proof** (task 2.6): an integration test wraps DEKs for two tenants
    under KEK A, configures B as current and A as previous, rewraps one
    tenant, shows recordings of both decrypt (both KEKs work during the
    window), completes the rewrap, then shows that a keyring of B alone
    decrypts everything and a keyring of A alone unwraps no DEK.
  - `recording-store-s3` extends the same command to the tenant store
    secrets it wraps with the KEK.
- **Crypto-shredding.** Deleting a tenant's key rows makes every one of
  its recordings unreadable on every backend, including a bucket the
  platform can no longer reach. Tenant deletion is not in this change;
  the property is recorded for it.
- **Losing the KEK loses every recording.** LLD-12 must back it up
  separately from the data (Risks).

## D14. Playback paths

| Path | How | What is left behind |
|---|---|---|
| Browser | `SignedURL` → `/media/rec/<token>` (D5) → handler checks the namespace authoriser → `RecordingStore.Get` → decrypt while streaming → `audio/wav` with `Range` | nothing: plaintext exists only in API memory, one chunk at a time |
| Phone (SPIKE-V1 option a) | `PlayStored{Key}` → `MediaStager.Stage` decrypts into `media-play` (tmpfs shared by API and engine, RAM only) as `play-<random 128-bit>.wav`, mode `0640` → engine plays `sound:<path>` → `release()` deletes it on `PlaybackFinished`, stop, `CallerLeft`, session end, or a 10-minute deadline | nothing on disk; the RAM copy lives for the playback. A sweep removes `play-*` older than 10 min, and every one at API start-up |
| Phone (option b) | `sound:http://app:8080/internal/media/<one-use token, 60 s>` on the internal network only; the engine's HTTP media cache directory on tmpfs | the engine's cached RAM copy until it expires (`Cache-Control: no-store`), confirmed by the spike |

S3 presigned URLs are never used for playback: a client-side-encrypted
object is ciphertext to anyone who fetches it from the bucket.

## D15. Follow-up: `recording-store-s3` (VQ-15)

The architecture review at propose (2026-12-27) split the S3 work out,
so this change ships the store, its encryption, the `local` adapter and
`rewrap` without waiting for a dependency approval. The follow-up change
`openspec/changes/recording-store-s3/` carries, in its own design:

- the `s3` adapter against this change's `Backend` contract suite, the
  installation default `s3`, and the MinIO test fixture;
- the client library recommendation (`github.com/minio/minio-go/v7`,
  compared with `aws-sdk-go-v2`) and the owner-approval gate for that Go
  dependency and the MinIO server image (VQ-13);
- bring your own bucket: migration **0039** (reserved for it),
  `storage.proto` and `RecordingStorageService` in `recordingstore/rpc`
  (permissions through the `Authority` port, D11), the console page;
- the storage endpoint rules (VQ-12 as revised by the review): tenant
  endpoints must be public HTTPS; `ATSAPBX_STORAGE_ALLOW_PRIVATE_ENDPOINTS`
  opens only RFC 1918, IPv6 ULA (`fc00::/7`) and CGNAT
  (`100.64.0.0/10`), never loopback, link-local (`169.254.0.0/16`,
  `fe80::/10`, including `169.254.169.254`), unspecified or multicast;
  every resolved address is checked at connect time (DNS rebinding);
  the S3 HTTP transport ignores `HTTP(S)_PROXY`/`NO_PROXY` and refuses
  redirects;
- extending `rewrap` to the tenant store secrets.

Nothing in this change waits for it: `store_ref`, the resolver and the
contract suite are built so that the follow-up adds adapters and rows,
never a change to the port.

## Industry comparison and competitive advantage

Shared by this change and `recording-store-s3` (whose design refers
here). The S3 and bring-your-own-bucket parts of the AtsaPBX row ship
with that change.

What the products we are compared with do, from their public
documentation, without numbers we cannot verify:

| Product family | Where recordings and voicemail are kept |
|---|---|
| 3CX, FreePBX, FusionPBX (self-hosted PBX) | On the PBX server's local disk. 3CX can additionally archive recordings to SharePoint, Google Drive, SFTP or SMB shares. Encryption at rest is left to the host disk. |
| RingCentral, Zoom Phone, Microsoft Teams Phone, Dialpad (cloud UCaaS) | In the vendor's cloud. Customers choose little or nothing about the location beyond the regions the vendor offers, and export is the way to hold a copy elsewhere. |
| Twilio, Vonage (CPaaS) | In the vendor's cloud by default; customers can have recordings written to their own S3 bucket, and Twilio supports encrypting recordings with the customer's own public key. |
| **AtsaPBX** | **One pluggable store shared by every recording feature** (voicemail now, call recording with recording governance); **local disk or any S3-compatible service**; **a tenant can bring its own bucket** (provider, region, account), validated before use; **every object encrypted by the platform on every backend**, with a per-tenant key the storage provider never sees; playback only through short-lived platform links. |

How this ties to the positioning (DECISIONS): partners run the platform
on their own infrastructure and own the customer relationship (D-01),
and partner-supplied credentials give data residency and prove there is
no lock-in (D-05). Bring-your-own-bucket applies the same rule to
recordings: the partner or tenant chooses where audio lives, and can
leave with it. Encryption at rest on the local backend closes the gap
the self-hosted PBXs leave to the host disk. The claim stays modest: the
platform encrypts what it stores and lets the customer choose where; it
does not make the call path end-to-end encrypted (DECISIONS, "Known and
accepted limitations").

## Delivery: contract first

As `pbx-queues` (its design, "Delivery: contract first"): each slice
with a public API starts with a contract task (1.0c, 3.0c, 4.0c):
proto messages and RPCs, regenerated Go, OpenAPI and console TS,
`docs/API.md` rows, handlers registered answering `Unimplemented`, and
MSW handlers typed by the generated client; `buf breaking` clean.
Backend and console then run in parallel against it, and meet at the
slice gate. Slice 2's contract is the Go `RecordingStore` and `Backend`
ports and the backend contract test suite (2.0c), frozen before the
envelope, the adapter, the hand-off and `rewrap` are built;
`recording-store-s3`'s adapter is written against that same suite.
Slice 3's contract has no new RPC: it documents the `voicemail` and
`voicemail_main` refs on `FlowDestination` and the queue overflow kinds.
Slices 5 and 6 add no RPC.

**Contract notes (1.0c).** The six slice-1 RPCs are on `PbxService` with
new messages only (`Mailbox`, `MailboxGreetings`, `VoicemailSettings` and
their requests and responses); no existing message or field number is
touched (`FlowMenuNode` included). Decisions the LLD left open:

- `Mailbox` also carries `owner_principal_id` and `owner_display_name`
  (the administrators' list shows the owner; the console compares the id
  with its session to tell its own mailbox), and `extension_id` (what
  `SetPhonePin` takes). The PIN appears only as the flags `pin_set` and
  `pin_locked`; a W descriptor walk refuses any response field whose name
  has a PIN, hash, media, storage, URL or engine token.
- `ListMailboxes` pages as `ListExtensions` (`limit` default 50, at most
  200, `offset`) and has `owned_only`, so an administrator who owns an
  extension can load their own mailbox without paging the tenant's. For
  a member with `pbx.self.voicemail` alone it is always only their own.
- `UpdateMailbox` is a partial update with `optional` fields (LLD's `?`):
  absent is unchanged, an empty `notify_email` clears it. An owner who
  sends `enabled` or a limit is `PERMISSION_DENIED` and nothing changes.
- `SetPhonePin` returns the extension's `Mailbox`, so the dialog shows
  "set, not locked" from the server's answer; `UpdateVoicemailSettings`
  replaces the settings whole, as `UpdateAgentSettings`.
- Refusal texts beyond the LLD's three ("Between 10 and 600 seconds",
  "Use 4–10 digits that are not easy to guess", "Keep messages between 7
  and 3650 days") are added and frozen with them: "Between 10 and 1000
  messages", "Links last between 1 and 30 days", "Enter a valid email
  address" (at most 254 characters), `NOT_FOUND` "Mailbox not found" and
  "No such extension". The console maps them from one table, as
  `pbx-queues` ("Refusal texts are contract").
- MSW: `console/src/api/mocks/voicemail.ts` answers as an administrator
  who owns 1001 (`voicemailHandlers`, the default in `src/test/msw.ts`)
  or as 1001's owner alone (`voicemailHandlersAs("owner")`).

## Risks

- **The platform key is a single point of loss.** Losing
  `ATSAPBX_STORAGE_KEK` makes every recording unreadable; leaking it with
  the database exposes every tenant key. It is an installation secret
  like the JWT key, kept out of the database; LLD-12 must back it up
  apart from the data, including the previous key during a rotation.
  A suspected leak is answered by `rewrap` under a new key (D13); an
  external KMS is later work.
- **Clear audio exists in two places, briefly.** In the engine spool
  while recording and until the hand-off commits (seconds; longer only
  while storage is down), and in tmpfs RAM while a phone plays a
  message. Both are swept (D12, D14). The spool could be put on tmpfs by
  an operator at the cost of losing in-progress messages on a host
  reboot; the default keeps it persistent for the restart guarantee.
- **Storage that stays down fills the spool.** The spool guard (D12)
  refuses new deposits before the disk is full; the administrator is
  alerted after 15 minutes. Residency is never traded for availability.
- **Backups.** The `atsapbx-recordings` volume is not in any backup yet
  (LLD-12's backup covers Postgres). A restored database can list
  messages whose audio is gone: playback answers "This message's audio
  is no longer available" and the retention sweeper removes the row.
  The store sweep removes objects newer than a restored database after
  24 hours, which is correct for unreachable objects but worth stating
  in LLD-12.
- **Engine rebuild.** Turning off `app_voicemail` changes the engine
  image; the rig and every e2e need the rebuilt image (SPIKE-V2 proves
  it starts, the slice-4 gate re-runs the full e2e).
- **Single-instance assumptions.** The voicemail session lives in the
  instance that owns the call, as the IVR session does (FL-04). The
  hand-off is safe across instances (row locks).
- **Size.** 46 tasks in six slices plus test plan, spikes and the
  change end; each gate leaves a releasable product (slice 3 alone
  already lets callers leave encrypted messages that administrators can
  see counted). The S3 work is a separate change (D15).
- **No-answer constant.** 20 s is fixed until `pbx-extension-routing`;
  a tenant that wants longer ringing waits for that change.

## Spike results (0.3 SPIKE-V1, 0.4 SPIKE-V2)

Run on the dev rig on 2026-12-27 (Asterisk 22.11.0, image `atsap-core:dev`
for V1), under the rig lock, with throwaway code kept outside the repo:
an ARI driver (Go, own Stasis app `vmspike`, so the product app
`voip-app` never saw the channels), runtime-only dialplan
(`dialplan add extension … into vmspike`, gone on restart), Local
channels `Local/<case>@vmspike/n` as callers, and a baresip test phone on
UDP 5090 registered as a test-only realtime endpoint `vmspike-phone`.
The owner's phones were not running and 5070/5071 were never bound.

### SPIKE-V1: recording, spool and phone playback

**Recording** (`POST /channels/{id}/record`, `format=wav`, `beep=false`,
`ifExists=fail`):

| Ending | `RecordingFinished` arrives | `duration` | File |
|---|---|---|---|
| `#` (`terminateOn=#`) | in the same millisecond as `ChannelDtmfReceived #` (5.89 s after start) | 4 | 4.18 s |
| silence (`maxSilenceSeconds=3`) | 3 s after the last speech (8.57 s) | 5 | 4.24 s: **trailing silence is trimmed from the file** |
| max (`maxDurationSeconds=4`) | at 4.70 s | 4 | 4.22 s |
| hang-up | after `ChannelHangupRequest` and `ChannelDestroyed`, before `StasisEnd`, same millisecond; state `done`, not `RecordingFailed` | 4 | 4.18 s |

- `duration` is **whole seconds, truncated** (4.18 s → 4), and the event
  also carries `talking_duration` and `silence_duration`. The 2 s
  minimum (D12) compares against this integer; the WAV header gives the
  exact length when needed (D12 recovery already reads it).
- `ifExists=fail` on a reused name answers **409** `Recording '…' already
  exists and can not be overwritten` to the record call; no event follows.
- Stored files are **8 kHz, 16-bit, mono PCM WAV** (~16 KB/s, ~0.96 MB a
  minute) in `/var/spool/asterisk/recording/<name>.wav`, owner asterisk,
  mode 0644.
- `GET /recordings/stored/{name}/file` streams the file as `audio/wav`
  with `Content-Length` (67 KB in 2-3 ms). It **ignores `Range`** (answers
  200 with the whole file), so the browser `Range` support of D5 must be
  done by our handler, as planned.
- `DELETE /recordings/stored/{name}` answers 204, then **404 on a second
  call**: `EngineSpool.Delete` must map 404 to success to be idempotent
  (D4 says idempotent; the adapter must do it, ARI does not).

**Playback option (a), shared tmpfs volume.** A named volume
`--driver local --opt type=tmpfs --opt device=tmpfs --opt
o=size=64m,uid=65532,gid=999,mode=2750` mounted at `/media-play` in the
engine and written by a second container running as the API's user
(`nonroot`, 65532) is one shared RAM file system: files written by the
writer were played by the engine (`sound:/media-play/play-<x>`, no
extension).

- **Works** to a Local channel and to the baresip phone (PCMU 64 kbit/s
  both ways, the phone recorded what it heard). Engine start latency:
  `PlaybackStarted` in **≤1 ms** after the play call, the first audio at
  once on answer. Staging a 30 s, 480 KB WAV into tmpfs is a file copy
  (no measurable cost next to the store's decrypt).
- **Controls:** `forward`, `reverse`, `pause`, `unpause`, `restart` (204
  each) and `DELETE /playbacks/{id}` (stop → `PlaybackFinished`
  state `done`) all work. `unpause` emits a second `PlaybackStarted`.
- **DTMF during playback** arrives as `ChannelDtmfReceived` (from the
  phone, RFC 4733, and from a Local channel) and **does not stop the
  playback**: the session must stop it itself (task 5.2 already says so).
- **Endings:** natural end → `PlaybackFinished done`; stop → `done`;
  hang-up from either side → `PlaybackFinished failed` in the same
  millisecond as the hang-up request. Every ending gives exactly one
  `PlaybackFinished`, so `release()` on it (plus `CallerLeft` and the
  10-minute deadline) covers them all.
- **The engine keeps no copy:** nothing appeared in `/tmp` or any cache
  directory; once the file is unlinked nothing remains.
- **Do not unlink early.** Unlinking right after `PlaybackStarted` lets
  the playback continue and `reverse`/`forward` work, but `restart`
  reopens the file and fails (`PlaybackFinished failed`). Release stays
  on the playback ending, as D14 says.
- **Constraints found (all go into the `MediaStager` adapter, task 3.3):**
  - The `.wav` format is **8 kHz 16-bit mono only**: a 16 kHz or 44.1 kHz
    WAV fails (`format_wav: Unexpected frequency mismatch 16000 (expecting
    8000)`). Our own recordings are already 8 kHz; an uploaded greeting
    (if a later change allows uploads) must be converted or written as
    `.wav16`/`.sln16`.
  - The file must be **readable by the engine's group**: mode 0600 fails;
    `0640` works because the tmpfs root is **setgid `2750`, owned
    `65532:999`** (API user, engine group), so new files inherit the
    engine's group without `group_add`. The compose volume needs exactly
    these mount options.
  - A failed open (missing file, wrong mode, wrong format) still emits
    `PlaybackStarted`, then `PlaybackFinished` state **`failed`** within
    1 ms; the only diagnostic is the engine log. The session must treat
    `failed` on a fresh playback as "message audio unavailable".

**Playback option (b), `sound:http://…` through the HTTP media cache.**

- **Fails out of the box** on our image: `res_http_media_cache: Failed to
  create temporary storage`, because the runtime image has **no
  `/var/cache/asterisk`** (the Dockerfile copies `/var/lib`, `/var/spool`,
  `/var/log` only). It never sent the HTTP request.
- With a tmpfs mounted at `/var/cache/asterisk` (uid/gid 999, mode 0700)
  it works, with or without a file extension in the URL (the
  `Content-Type: audio/wav` is enough), with the same latency and
  controls as (a).
- **It leaves a clear copy behind:** each URL is cached as
  `/var/cache/asterisk/bucket-<x>.wav` (0600, asterisk) and **stays after
  the playback ends, stops or the caller hangs up, despite
  `Cache-Control: no-store`**. `no-store` only makes the engine refetch on
  the next play of the same URL (a one-use token then gets 404 and the
  entry is dropped); an unused token's entry stays until the engine
  restarts or `media cache delete` is run (CLI/AMI only, no ARI call).
- The cache index also lives in **astdb** on the persistent
  `asterisk-data` volume: each URL (with its token) and its file name
  were written there and replayed on the next engine start ("Unable to
  obtain information for file /var/cache/asterisk/bucket-….wav for URI
  http://…/internal/media/tok1"). Tokens on a persistent disk are a
  second reason against (b).
- So (b) needs an AMI `Command` after every playback to purge the copy,
  which (a) does not.

**Decision for `MediaStager`: option (a)** confirmed, as D14 states:
`media-play` tmpfs volume (`uid=<api uid>,gid=<engine gid>,mode=2750`),
files `play-<random>.wav` at 0640, 8 kHz 16-bit mono, released on
`PlaybackFinished` (any state), stop, `CallerLeft`, session end or the
10-minute deadline, plus the start-up and 10-minute sweeps. **Fallback**
(a media node without the shared volume): option (b) with a tmpfs at
`/var/cache/asterisk` and an AMI `media cache delete <uri>` after each
playback; D14's "until it expires" wording for (b) is wrong and should
read "until purged by `media cache delete`; it does not expire on its
own" (proposed correction, not applied).

**Proposed corrections to the design (not applied):**

1. D4/`EngineSpool.Delete`: map ARI 404 to success (ARI is not
   idempotent).
2. D12: `RecordingFinished.duration` is whole seconds, truncated; the 2 s
   minimum is "`duration` < 2", i.e. under 2.0 s by the engine's count.
3. D14 phone row (a): add the volume options `uid=<api>,gid=<engine>,
   mode=2750` and the 8 kHz 16-bit mono constraint; a `failed`
   `PlaybackFinished` on start means the staged file could not be read.
4. D14 row (b): as above (the cache does not expire; needs
   `/var/cache/asterisk` and an explicit purge).

**Not run:** playback to the **browser phone** (WebRTC needs a real
browser session; the engine side is the same file playback on a channel
of another technology, so nothing here depends on it). It is covered by
the slice-5 rig spec and UAT instead.

### SPIKE-V2: message-waiting lamps through `res_mwi_external`

**Engine build.** The spike image (`atsap-core:spike-mwi`, deleted
afterwards; the rig runs the unchanged `atsap-core:dev` again) was built
with this patch to `core/Dockerfile`; it ships in task 3.3, not before:

```diff
 RUN ./configure --with-pjproject-bundled --with-jansson-bundled \
+    && make menuselect.makeopts \
+    && menuselect/menuselect --enable res_mwi_external --enable res_ari_mailboxes --disable app_voicemail --disable app_minivm menuselect.makeopts \
     && make -j"$(nproc)" \
```

- **D8's line alone is not enough.** With only `--enable
  res_mwi_external` the image has `res_mwi_external.so` but **no
  `res_ari_mailboxes.so`**, so `/ari/mailboxes` does not exist:
  `res_ari_mailboxes` was turned off when `menuselect.makeopts` was
  generated (its dependency was off then) and enabling the dependency
  afterwards does not turn it back on. It needs its own `--enable
  res_ari_mailboxes`, and `make menuselect.makeopts` must run first.
- Rebuilding once the source and packages are cached took 3 min 47 s;
  from cold, 25 min 44 s (mostly `install_prereq` downloads on the rig's
  slow link). Image 787 MB (current 798 MB).
- **Starts with realtime PJSIP:** CLI ready 13 s after `up`; healthy;
  `res_mwi_external`, `res_ari_mailboxes`, `res_stasis_mailbox`,
  `res_pjsip_mwi` loaded, no `app_voicemail`/`app_minivm` module on disk
  or loaded; all 83 realtime endpoints plus the static ones listed;
  `voip-app` re-registered over ARI on its own.

**Lamps.** Test-only realtime endpoints `vmspike-phone` (UDP, baresip on
5090) and `vmspike-ws` (`transport-ws`, `webrtc=yes`, driven by a
throwaway SIP-over-WebSocket client standing in for the browser phone),
`ps_endpoints.mailboxes = 'vm_spike1'` (a plain name with no `@context`
works):

| Step (`PUT /mailboxes/vm_spike1`) | WS endpoint (browser stand-in) | UDP endpoint (baresip) |
|---|---|---|
| on REGISTER | NOTIFY `Messages-Waiting: no` 2 ms after the 200 | NOTIFY sent |
| `newMessages=1` → 204 | NOTIFY `Messages-Waiting: yes`, `Voice-Message: 1/0` after **7 ms** | NOTIFY sent; **baresip answers 481** |
| `0/0` | `no`, `0/0` after **9 ms** | same, 481 |
| `new=2 old=3` | `yes`, `2/3` after 7 ms | same, 481 |
| `DELETE /mailboxes/vm_spike1` → 204 | `no`, `0/0` after 8 ms | same, 481 |

All NOTIFYs are `Event: message-summary`, `Subscription-State:
terminated` (unsolicited). `GET /mailboxes` lists the counts.

**Finding: unsolicited NOTIFY alone does not light every phone.**
baresip (and other phones that subscribe for MWI themselves) rejects an
unsolicited NOTIFY with `481 Subscription Does Not Exist` and sends its
own `SUBSCRIBE` for `message-summary`, which the engine answers:

| Projection | Phone's SUBSCRIBE | Phone lamp | Browser (unsolicited) |
|---|---|---|---|
| `ps_endpoints.mailboxes` only (D8 as written) | 404 | **no** (481 to every NOTIFY) | yes |
| `ps_aors.mailboxes` only | 200, active | yes | **no** (the browser does not subscribe) |
| both, `mwi_subscribe_replaces_unsolicited=no` (the default) | **500** | no | yes |
| **both, `mwi_subscribe_replaces_unsolicited=yes`** | 200, active | **yes**: baresip showed "MWI", `MWI_NOTIFY yes 2/0`, 7 ms after the PUT | yes |

(The last row was proved with a temporary static `[vmspike-phone]`
endpoint in the container's `pjsip.conf`, since `ps_endpoints` has no
`mwi_subscribe_replaces_unsolicited` column and the live schema was not
to change. The file was restored and the container recreated.)

**Result:** AC-03.20's lamp clause is met within 10 s (measured 7-9 ms)
on both kinds of endpoint, **with a change to D8; the D8 fallback is not
needed.**

**Change to D8, accepted 2026-12-27 (main session, on the spike's evidence; it supersedes D8 where they differ):**

1. Engine: the menuselect line becomes `make menuselect.makeopts &&
   menuselect/menuselect --enable res_mwi_external --enable
   res_ari_mailboxes --disable app_voicemail --disable app_minivm
   menuselect.makeopts` (task 3.3).
2. Projection: the extension projector writes the mailbox name to
   **both** `ps_endpoints.mailboxes` (unsolicited, for the browser phone
   and phones that do not subscribe) **and** `ps_aors.mailboxes` (for
   phones that subscribe), and sets
   **`ps_endpoints.mwi_subscribe_replaces_unsolicited = 'yes'`**. That
   column does not exist yet: a realtime column added in this change's
   migration (0036 or 0038, whichever owns the projection columns), with
   the engine role's read grant, and reconcile comparing all three
   values. Without it, setting both gives 500 to every subscribing phone.
3. Tests: the slice-4 gate checks the lamp on a subscribing phone
   (baresip) as well as on the browser endpoint.

### Rig state after the spikes

Engine back on `atsap-core:dev` (healthy, `app_voicemail` loaded as
before); spike image, tmpfs volume `vmspike-media-play`, HTTP helper
container, runtime dialplan, test endpoints/auths/aors/contacts,
mailbox `vm_spike1` and stored recordings all removed; the engine's
`pjsip.conf` restored. Schema version 35, clean. The app container was
restarted once (09:14), because the spike started a second
`atsap-api` process inside it by mistake (the HANDOFF §6 trap). That
process ran for about 2 minutes with no calls in progress. After the
restart there is one process, `/readyz` ok, licence `Valid`, ARI app
`voip-app` registered.

## Corrected during review (task 2.2)

Review of `90e5b8a` on PR #11 (CHANGES REQUIRED) found the following;
each is fixed test-first in `api/internal/recordingstore/**`:

- **Confinement is by the OS, not by text.** The `local` adapter checked
  the key path only as text, so a symlink inside the root (`root/t1 ->
  /outside`) let `Put` write outside it. Every filesystem operation now
  goes through an `os.Root` opened on `ATSAPBX_RECORDING_LOCAL_DIR`
  (open, create, mkdir, rename, remove, stat, the directory fsync and
  `List`'s walk through `Root.FS()`), so a symlink that leaves the root
  is refused with `ErrRefused` and nothing is read, written or removed
  outside it. The textual check stays as an early refusal. `Backend`
  gains `Close()` (the root handle), which `cmd/` calls at shutdown when
  2.3 wires it. A regression test covers `Put`, `Get`, `Stat`, `Delete`
  and `List` through a directory symlink and a leaf symlink.
- **Errors are classified with their cause kept.** Filesystem errors map
  to the port's errors with `%w` on both the class and the cause:
  missing → `ErrNotFound` on reads (`ErrUnavailable` on writes);
  `EACCES`, `EPERM`, `EROFS`, `ENOTDIR`, `EISDIR`, `ELOOP`,
  `ENAMETOOLONG`, `EINVAL` and `os.Root`'s own escape refusal →
  `ErrRefused`; any other errno (no space, I/O, quota) →
  `ErrUnavailable`. A failure to read the caller's reader is returned
  with its cause and no storage class: it is the caller's failure, not
  the backend's. Context errors pass through.
- **`Put` honours `size`.** A non-negative `size` that does not match the
  bytes read stores nothing and returns `ErrRefused`; a negative `size`
  means unknown. A non-regular file (a directory) is not an object
  (`ErrNotFound`).
- **`List` walks only the prefix's directory**, skips anything that is
  not a regular file and refuses a prefix that is absolute or contains
  `..`.
- **The contract suite is shown to fail on a stub.** The stub test
  re-executes the test binary to run `RunBackendContract` on a backend
  that fails every call, and requires all four contract cases to fail.
- **2.2's deployment half.** `ATSAPBX_RECORDING_LOCAL_DIR` (default
  `/var/lib/atsapbx/recordings`) is in `config.Config` and
  `.env.example`; the dev compose stack mounts the new
  `atsapbx-recordings` volume on the `app` service only. The API image
  creates the mount point owned by `nonroot` with `0700`, because a new
  named volume copies that ownership and the distroless runtime cannot
  `chown`. Constructing the backend from the setting is task 2.3's
  (`ATSAPBX_RECORDING_STORE`, the start-up probe); the production
  overlay gains the volume with that wiring.
