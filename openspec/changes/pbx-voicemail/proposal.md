---
tier: heavy
directories: [api, console, core, deploy]
---

# Voicemail: mailboxes, deposit, retrieval, message lamps and the email notice


## Ownership

- Owner: Claude Code. Branch: `change/pbx-voicemail` (from `develop` at
  `bc97036`), merged into `develop` by PR per slice gate or at the change
  end (docs/COLLABORATION.md).
- Migrations reserved (three, in the order the tasks apply them, D-100):
  - **0036** mailboxes, phone PINs, greetings (including the temporary
    greeting), tenant voicemail settings, backfill (slice 1);
  - **0037** the recording store: tenant data keys, the hand-off journal
    and their D-101 functions, including the two `rewrap` reads
    (slice 2);
  - **0038** voicemail messages, the purge queue and the voicemail D-101
    functions (slice 3).
  **0039** is reserved for the follow-up change `recording-store-s3`
  (tenant storage connections). Next free for others: **0040**.
- Contract files:
  - `api/proto/atsapbx/v1/pbx.proto`: **new `Voicemail*`, `Mailbox*` and
    `PhonePin` messages and RPCs only**, plus the comment on
    `FlowDestination` that lists the enabled kinds. `FlowMenuNode` is not
    touched (Antigravity owns field 8 for `ivr-menu-shortcuts`);
  - the Go port `api/internal/recordingstore` (`RecordingStore`,
    `Backend`) and its contract test suite (slice 2). Recording
    governance will consume it; changes to it after this change go
    through that change's owner and this one's reviewer.
- Shared files: `deploy/docker-compose.yml` (volumes `asterisk-spool`,
  `media-play`, `atsapbx-recordings`), `.env.example` and `make env`
  (three new secrets, and the two optional previous-key settings used
  during a platform key rotation), `api/internal/archtest/boundary.go`
  and `.golangci.yml` (the recordingstore isolation rule).
- Follow-up: **`recording-store-s3`** (`openspec/changes/recording-store-s3/`,
  same owner) carries the `s3` adapter, bring your own bucket,
  `storage.proto` and migration 0039, gated on the owner's approval of
  its dependency (VQ-13, VQ-15).
- Shared spec: this change MODIFIES two `pbx-core/call-flows`
  requirements, "Flow nodes route to typed destinations" and "An object
  used by a flow cannot be deleted silently". Antigravity's PR #9
  (`ivr-menu-shortcuts`) modifies two others ("Menu revisions are
  validated before publish" and "Editing a flow in the console starts
  from its whole active revision"), so the blocks do not overlap. If a
  later edit makes them overlap, whoever merges second rebases its
  MODIFIED block on the other's text, as PR #9 did after PR #7.

## Why

PRD EPIC-03 puts voicemail to email in R1.0 (§5.1; US-03.5 "I receive
voicemail by email"; BRD FBR-R1-01 "voicemail-to-email"; flow catalogue
PB-19). Today an unanswered extension call rings out and ends, and the
flow destination kinds `voicemail` and `voicemail_main` are reserved and
refused at publish (D-91). HANDOFF §1 row 2 makes `pbx-voicemail` the
next change, followed by recording governance. The design source is
LLD-03 §3.4, with §3.5 (shared foundations), §3.13 (the `*97`/`*98`
defaults), LLD-01 §11 (the Program runner commands) and LLD-09 (where
audio is kept).

## What Changes

- **Mailboxes (LLD-03 §3.4 items 2, 5).** Every extension has one
  mailbox, created in the same transaction as the extension; migration
  0036 backfills existing extensions. A mailbox has a number (the
  extension number), a name, enabled, a notify email, the maximum message
  count (10–1000, default 100) and length (10–600 s, default 180).
  Deleting the extension deletes its mailbox and messages. A tenant has
  one settings row: retention (7–3650 days, default 180), email link
  expiry (1–30 days, default 7) and "require the PIN from the owner's own
  phone" (default on).
- **Phone PIN.** One PIN per extension (`extension_pins`, shared with
  hot-desk later), 4–10 digits, not an easy run, not one repeated digit,
  not the extension number. Stored as Argon2id, write-only, never
  returned or logged. Three wrong PINs end the call; five failures in 15
  minutes lock the mailbox for 15 minutes.
- **Deposit.** The caller hears the mailbox's greeting (unavailable or
  busy; else the recorded name with "is unavailable"/"is busy"; else the
  extension number spoken), a beep, and is recorded until `#`, 10 s of
  silence, the maximum length or hang-up. A message under 2 s is
  discarded. A full mailbox plays "mailbox full" and the owner is emailed
  at most once a day. Concurrent deposits into the last free slot store
  exactly one. Each stored message writes a `NEW` row and an outbox
  `pbx.voicemail_deposited` event (ids and numbers only).
- **How a caller reaches a mailbox.**
  - the flow destination kind **`voicemail`** is enabled, with the ref
    `{"mailbox_id": "<uuid>"}`; publish refuses a missing, disabled or
    other-tenant mailbox, naming the node;
  - a **queue's overflow, no-agents or full destination** may be a
    mailbox;
  - an **extension call that is not answered in 20 s, is busy, or has no
    phone registered** goes to that extension's mailbox when it is
    enabled (direct DID, desk phone to extension, and a flow's
    `extension` destination). A disabled mailbox keeps today's
    behaviour.
- **Phone retrieval.** `*97` from a registered phone opens its own
  mailbox; `*98` and the newly enabled flow kind **`voicemail_main`** ask
  for a mailbox number. A PIN is asked unless the call comes from the
  mailbox's own extension and the tenant turned that requirement off.
  Every function the menu offers uses Asterisk `VoiceMailMain`'s default
  key, so desk-phone users need no retraining: main menu 1 new messages,
  2 change folder (0 New, 1 Saved), 0 options, `*` help, `#` exit; a
  message 4 previous, 5 repeat, 6 next, 7 delete, 9 save (and `*`/`#`
  rewind and skip 3 s while it plays); options 1 unavailable greeting,
  2 busy greeting, 3 name, **4 temporary greeting**, 5 change the PIN,
  `*` back. Functions not offered (3 advanced options, 8 forward, extra
  folders) answer "invalid option" (design D6). Emergency numbers are
  still matched first (INV-01).
- **Temporary greeting** (product review; 3CX, VitalPBX and Asterisk
  have it). Recorded by phone (options 4), it overrides the unavailable
  and busy greetings while set; the main menu reminds the owner it is
  on; it is removed by phone (options 4, 2) or deleted in the console.
- **Message waiting lamps (MWI).** After every deposit, play, save or
  delete, the mailbox's new and saved counts are published to the engine
  (ARI `PUT /mailboxes`, `res_mwi_external`); each extension endpoint
  carries its mailbox, so desk phones and the browser phone get a SIP
  NOTIFY. A 60 s reconciler republishes anything missed.
- **Console.** A **Voicemail** page for the owner: messages (new and
  saved), play in the browser, save, mark new, delete with confirmation,
  notify email, the phone PIN, and which greetings are recorded (delete
  one to fall back). A deep link `/voicemail/<id>` (the email link)
  opens one message after sign-in, or says "This link has expired; open
  Voicemail". For administrators: every mailbox with enabled and limits,
  tenant voicemail settings, and **Listen** to someone else's message
  only after giving a reason (BR-04, audited). **Voicemail** and
  **Voicemail menu** join the flow destination picker, and **Voicemail**
  joins the queue overflow pickers. An administrator's PIN reset clears
  a locked PIN at once and is audited.
- **One recording store for every recording feature (owner,
  2026-12-27).** A `RecordingStore` port in shared infrastructure
  (`api/internal/recordingstore`, where LLD-09 §2 already places the
  object store), with `Put`, `Get` (streamed, ranged), `SignedURL`,
  `Delete` and `Stat`, and keys `<tenant>/voicemail/<mailbox>/<message>`.
  Voicemail consumes it now; call recording and recording governance
  reuse it. It imports no bounded context (archtest: pbx, telephony,
  identity, reporting and licensing are forbidden); what it needs from
  them are ports wired in `cmd/`. This change ships the **`local`**
  adapter (the default; zero setup): an API-only volume, atomic writes;
  suits on-prem and small partners. Every row records the backend it was
  written to, so the **`s3`** adapter and **bring your own bucket** of
  the follow-up change `recording-store-s3` add backends without
  touching the port or stranding a recording.
- **Encryption at rest on every backend.** Envelope encryption: a
  per-tenant data key wrapped by an installation platform key,
  AES-256-GCM in a chunked streaming format with a per-object derived
  key, so ranged playback works and tampering, truncation or moving an
  object is detected. Standard library only. Recordings are never
  stored in clear: the engine records to its spool, a journaled hand-off
  encrypts into the store, commits the message, then deletes the spool
  file; a crash at any step resumes to exactly one message; unreachable
  storage keeps the spool file and retries (caller unaffected, alert
  after 15 min); sweeps remove forgotten spool files (1 h) and orphaned
  objects (24 h).
- **Platform key rotation (`rewrap`; architecture review).** The
  operator configures a new platform key as current and the old one as
  previous, then runs `atsap-api storage rewrap`, which re-wraps every
  tenant data key under the new key by key id: idempotent, resumable,
  audited per tenant, no recording rewritten. Both keys decrypt during
  the window; the application refuses to start without the old key
  while any tenant key still uses it; afterwards the new key alone is
  enough (design D13).
- **Playback in the browser.** `GetVoicemailPlaybackURL` returns a
  single-message URL on the platform's own address, valid for 5 minutes;
  the API decrypts while streaming. A bucket's presigned URL is never
  used (it would serve ciphertext). On a phone, the message is decrypted
  into RAM (a tmpfs shared with the engine) for the playback only and
  removed when it ends (SPIKE-V1 confirms). No object key, recording
  name, storage location or engine path is ever returned (PRD principle
  4, AC-10.6).
- **Voicemail to email.** A notifier sends one plain-text notice per
  message, within 60 s of the deposit, to the mailbox's notify email,
  else the extension owner's sign-in email. The notice carries the
  caller, time, length and a console link, **never the audio** (OD-3,
  BR-04). Redelivery is idempotent (`notified_at`); failures retry at
  30 s, 2 min, 10 min and 1 h, then the message is marked
  `notify_failed`. A call is never affected.
- **Retention.** A sweeper deletes messages past `received_at + tenant
  retention` and their audio, and removes the audio of messages deleted
  with an extension within 1 h. Each deletion is audited with its reason
  (`user`, `retention`, `extension_deleted`).
- **API first, then console.** New `PbxService` RPCs: `ListMailboxes`,
  `GetMailbox`, `UpdateMailbox`, `SetPhonePin`, `GetVoicemailSettings`,
  `UpdateVoicemailSettings`, `ListVoicemails`, `GetVoicemail`,
  `GetVoicemailPlaybackURL`, `MarkVoicemail`, `DeleteVoicemail`,
  `DeleteMailboxGreeting`; proto, OpenAPI, TS clients, `docs/API.md`
  and MSW handlers in a contract task per slice. (`RecordingStorageService`
  is `recording-store-s3`'s.)
- **Permissions** added to identity's `DefaultPermissions` (LLD-03
  §3.5.3): `pbx.self.voicemail` for AGENT and SUPERVISOR;
  `pbx.voicemail.read_any` and `pbx.voicemail.write` for TENANT_ADMIN,
  through its wildcard. A supervisor cannot listen to others' voicemail.
  (`storage.manage` is `recording-store-s3`'s.)

## Decisions taken (owner instruction: recommended options)

The owner instructed (D-104, 2026-12-26) that open questions take the
industry-recommended option. Each one below is taken; task 0.2 records
them together as **D-106** in `docs/DECISIONS.md`. Details are in
`design.md` where noted.

- **VQ-1, order and scope (LLD-03 §3.16 puts voicemail after
  number-inventory, extension-routing, presence and ring groups, none of
  which is built):** build voicemail now with three substitutions: a
  fixed 20 s no-answer, busy and unreachable fallback to the extension's
  own mailbox (the §3.6 default, configurable when `pbx-extension-routing`
  ships); `*97`/`*98` as fixed default codes until the §3.13 table
  exists; MWI needs no presence hub. Reason: HANDOFF orders voicemail
  next, and US-03.5 is usable without the other features (design D1).
- **VQ-2, where audio is kept (owner answer B, 2026-12-27: both local
  and S3, as a competitive design):** one `RecordingStore` port in
  shared infrastructure (`internal/recordingstore`, LLD-09 §2's place
  for the object store) consumed by voicemail now and by recording
  governance later, with a `local` adapter (default, this change) and
  an `s3` adapter for any S3-compatible service (`recording-store-s3`,
  VQ-15); the installation chooses the default; every row records the
  backend it was written to. Reason: one
  store for every recording feature, on-prem with zero setup or any
  S3 provider, and no stranded recordings when a backend changes
  (design D11, D12).
- **VQ-3, how the email is driven (LLD says a NATS durable consumer; the
  codebase has none):** a database-polled notifier over
  `voicemail_messages` (`notified_at`, `notify_attempts`,
  `next_notify_at`); the outbox event is still published. Reason: the
  message row is already the durable, idempotent record; no new
  consumer infrastructure for one sender (design D7).
- **VQ-4, greeting upload (LLD's `SetMailboxGreeting` needs an upload
  pipeline and audio validation that do not exist):** greetings are
  recorded by phone only; the console shows and deletes them. Upload
  comes with the prompt library. Reason: phone recording is universal
  (3CX, FreePBX), and it avoids an upload path and an audio-tool
  dependency (design D6).
- **VQ-5, audio attached to the email (OD-3):** link only, and the
  `attach_audio` option is not built. Reason: OD-3 and the OPEN-DECISIONS
  §2 default; email is not a controlled channel (BR-04); a column with no
  behaviour is not shipped.
- **VQ-6, shared (group) mailboxes:** deferred to `pbx-shared-mailboxes`.
  Reason: not in US-03.5 or AC-03.20; keeps this change smaller.
  `*98` still reaches any extension's mailbox with its PIN.
- **VQ-7, who may listen (confirmed by the owner, answer A,
  2026-12-27):** the extension's owner (`pbx.self.voicemail`) always,
  and a tenant administrator (`pbx.voicemail.read_any`) only by entering
  a reason, written to the audit log (BR-04). Supervisors may not.
  Reason: LLD-03 §3.4 and the privacy norm.
- **VQ-8, PRD acceptance criterion (A23, LLD-03 OD-11):** adopt OD-11's
  text as **AC-03.20**, with the product review's three wording
  changes: "a message of up to the mailbox's maximum length (3 minutes
  by default)"; "plays it from their phone with a PIN, unless the tenant
  lets the owner's own phone skip it"; and "the phone's message lamp
  shows unread messages within 10 seconds and turns off within 10
  seconds once none is unread". The hot-desk half of A23 (AC-03.21)
  stays with `pbx-hot-desk`. Reason: US-03.5 needs a testable criterion
  that matches what is built.
- **VQ-9, browser playback URL (LLD: an object store presigned URL):**
  `RecordingStore.SignedURL` returns an API-served `/media/rec/<token>`
  URL, HMAC-signed with a new installation secret, opaque, 5 minutes,
  one recording; the API decrypts while streaming. Reason: the
  presigned-URL pattern, which a bucket's own presigned URL cannot give
  for client-side-encrypted objects (design D5, D14).
- **VQ-10, MWI engine module:** build the engine with `res_mwi_external`
  and without `app_voicemail`/`app_minivm` (they conflict, LLD-03 §3.4
  item 12). Reason: ARI-only control, D-47 (design D8).
- **VQ-11, encryption at rest (owner answer B):** envelope encryption on
  every backend: a per-tenant data key wrapped by the installation
  platform key (`ATSAPBX_STORAGE_KEK`), AES-256-GCM in a chunked
  streaming format with per-object derived keys; optional server-side
  encryption on S3 on top (`recording-store-s3`); recordings never
  stored in clear (the journaled spool hand-off, sweeps). Standard library only. Reason: the
  local backend gets the same protection as the cloud ones, the storage
  provider never sees a key, and deleting a tenant's key shreds its
  recordings everywhere (design D12, D13).
- **VQ-12, bring your own bucket (owner answer B), implemented by
  `recording-store-s3`:** a tenant administrator or the partner acting
  for the tenant connects the tenant's own S3-compatible bucket; saved
  only after a test write, read and delete; secret encrypted and never
  returned; earlier recordings stay readable after a switch; a down
  bucket never sends recordings elsewhere. **Endpoint rules, as the
  architecture review revised them:** public HTTPS endpoints only;
  `ATSAPBX_STORAGE_ALLOW_PRIVATE_ENDPOINTS=true` opens only RFC 1918,
  IPv6 ULA (`fc00::/7`) and CGNAT (`100.64.0.0/10`), never loopback,
  link-local (`169.254.0.0/16`, `fe80::/10`, including the
  `169.254.169.254` metadata address), unspecified or multicast; every
  resolved address is checked at connect time (DNS rebinding); the S3
  HTTP transport ignores `HTTP(S)_PROXY`/`NO_PROXY` and refuses
  redirects. Reason: data residency as a selling point, tied to D-01
  and D-05, without opening an SSRF path.
- **VQ-13, the S3 client library: `github.com/minio/minio-go/v7`,
  approved by the owner on 2026-12-27, in `recording-store-s3`.** Compared with
  `aws-sdk-go-v2` (`service/s3`) in that change's design: minio-go is
  built for every S3-compatible service bring-your-own-bucket needs, is
  one module with few transitive dependencies, and has no AWS-first
  defaults to switch off; it pairs with a MinIO container for the
  integration contract tests. The approval, with the MinIO image, is
  recorded in D-106 by that change's gate task.
- **VQ-14, platform key rotation is in scope (architecture review):**
  `atsap-api storage rewrap` re-wraps every tenant data key under a new
  platform key by `kek_id`; idempotent, resumable, audited; the old key
  stays configured as previous until rewrap completes, and start-up
  refuses to drop it early; a test proves both keys decrypt during the
  window and only the new one is needed after (design D13). Reason: a
  platform key that cannot be rotated turns any suspected leak into an
  outage; re-wrapping keys, not objects, makes rotation cheap.
- **VQ-15, the split (architecture review):** the `s3` adapter and bring
  your own bucket (former slices 7 and 8), the client library and its
  approval gate, the endpoint rules and migration 0039 move to the new
  change **`recording-store-s3`**. This change keeps the port, the
  encryption, the `local` adapter, `rewrap` and voicemail. Reason: one
  change per reviewable piece, and nothing in voicemail waits for a
  dependency approval.
- **VQ-16, the phone menu (product review):** every offered function
  uses Asterisk `VoiceMailMain`'s default key (4 temporary greeting,
  5 change PIN, 2 change folder, `*`/`#` rewind and skip while playing),
  and the **temporary greeting** is added: it overrides the other
  greetings while set. Reason: desk-phone users and partners migrating
  from Asterisk-based PBXs expect both (3CX, VitalPBX); the claim of
  "Asterisk's key map" is now true.

## Needs the owner

Nothing in this change. The two approvals the S3 work needs (the Go
dependency `github.com/minio/minio-go/v7` and the MinIO server image)
are asked in `recording-store-s3` and block only that change.

Settled by the owner on 2026-12-27 and no longer open: storage at rest
(VQ-2, VQ-11) and who may listen (VQ-7).

Spikes: **SPIKE-V1** (recording, the ARI spool read, and playing a
decrypted message to a phone without a clear copy left) is task 0.3,
and **SPIKE-V2** (this change's addition: MWI with `res_mwi_external`
reaching a desk phone and the browser phone) is task 0.4. Both run on the
rig before slice 1; design D4 and D8 state the fallbacks.

## Capabilities

- New: `pbx-core/voicemail`.
- New: `platform/recording-storage` (the shared recording store,
  encryption at rest, platform key rotation, the spool hand-off and
  playback links; `recording-store-s3` adds S3 and bring your own
  bucket to it).
- Modified: `pbx-core/call-flows` (the `voicemail` and `voicemail_main`
  kinds are enabled; deleting an extension whose mailbox a flow uses is
  refused).

## Impact

- **Specs:** new capabilities `pbx-core/voicemail` and
  `platform/recording-storage`; two modified `pbx-core/call-flows`
  requirements.
- **Database:** 0036 `voicemail_mailboxes`, `voicemail_greetings`,
  `tenant_voicemail_settings`, `extension_pins` and the backfill; 0037
  `tenant_storage_keys`, `recording_handoffs` and their D-101 functions
  (hand-off due list, spool ownership, the two `rewrap` reads); 0038
  `voicemail_messages`, `voicemail_purge_queue` and the flag-gated
  cross-tenant functions (D-101) for the notifier, the retention
  sweeper and the MWI reconciler. The orphan sweep's store ownership
  check is single-tenant and so a plain RLS query, not a D-101
  function. All have RLS, FORCE RLS and
  composite foreign keys. LLD-03's provisional `0043_voicemail` is
  updated in the same change (D-100), and LLD-09's provisional object
  store is re-pointed at `internal/recordingstore`.
- **Code:**
  - `pbx/domain` (pure): mailbox and settings validation, `ValidatePin`,
    the PIN lock window, `BuildDeposit`, the deposit and retrieval
    menus (`RetrievalStep`), message folders, access rules, playback
    tokens, notice recipients, retention.
  - `pbx/application`: MailboxService, the deposit and retrieval
    sessions, VoicemailService, the notifier, the retention sweeper, the
    MWI publisher and reconciler, recovery.
  - `pbx/postgres`: the stores; `pbx/acl/asterisk`: the endpoint's
    `mailboxes` projection.
  - `telephony`: the `VoicemailSession` port and its runner (answer,
    play, play stored, collect, record, hang up), `InboundRouter.Continue`
    narrowed to the no-answer fallback, the `EngineSpool`, `MediaStager`
    and `MailboxPublisher` ports, and on `MediaGateway` record and
    stored-recording operations. Telephony never imports pbx.
  - `recordingstore` *(new shared infrastructure)*: the port, the
    envelope encryption and keyring, `rewrap`, the `local` adapter, the
    tenant key and hand-off stores, the hand-off worker and sweeps, and
    the signed media route. It imports no bounded context (archtest
    `isolatedContexts`: pbx, telephony, identity, reporting,
    licensing).
  - `cmd/atsap-api`: the `storage rewrap` subcommand; the wiring of the
    `Completer`, `KeyOwner`, namespace authoriser and `Auditor` ports.
  - `identity`: four rows in `DefaultPermissions`.
  - Engine image: `res_mwi_external` on, `app_voicemail` and
    `app_minivm` off; compose: the `asterisk-spool` volume, the
    `media-play` tmpfs volume (shared) and the API-only
    `atsapbx-recordings` volume.
  - Proto, OpenAPI, TS clients; the HTTP media route.
  - Console: `features/voicemail` and the two destination pickers.
  - Config and secrets: `ATSAPBX_STORAGE_KEK`, `ATSAPBX_STORAGE_KEK_ID`,
    the optional `ATSAPBX_STORAGE_KEK_PREVIOUS` and
    `ATSAPBX_STORAGE_KEK_PREVIOUS_ID`, `ATSAPBX_MEDIA_SIGNING_KEY`,
    `ATSAPBX_RECORDING_STORE` (`local`) and `ATSAPBX_RECORDING_LOCAL_DIR`.
- **Dependencies:** none (standard library crypto; Argon2id from
  `golang.org/x/crypto`, already present).
- **Decisions:** implements LLD-03 §3.4 within D-91 (a kind, not a
  migration), D-87 (the owner is the extension's owner), D-47 (ARI only,
  no dialplan), D-56 (no Redis), D-100 (migration numbers), D-101
  (cross-tenant reads), D-103 (axe on B and R) and D-104. It re-decides
  nothing; the new choices are recorded as D-106.
- **Docs:** PRD AC-03.20; `docs/uat/voicemail.md`; LLD-03 §3.4, LLD-01
  §11 and LLD-09 status lines; LLD-09 §2, §4.5, §4.7 (the store);
  HLD-04 (shared infrastructure note); LLD-12 (platform key backup and
  the `rewrap` runbook); HANDOFF §1 row 0 (stale since
  `console-a11y-scan` was archived as `2026-12-25-console-a11y-scan`) is
  corrected by task 0.2.

## Out of scope (deferred, with where it goes)

- **Recording governance** (LLD-09: call recording capture, policies,
  legal hold, export): the next change. It **reuses** this change's
  `RecordingStore`, encryption and hand-off; voicemail audio needs no
  move.
- **The `s3` adapter, bring your own bucket, the storage endpoint rules
  and migration 0039:** `recording-store-s3` (VQ-15), gated there on the
  owner's approval of `minio-go` v7 and the MinIO image.
- **External KMS** for the platform key, tenant-supplied keys, and
  re-encryption of old objects (D13). (Re-wrapping tenant keys under a
  new platform key is in scope, VQ-14.)
- **Copying existing recordings** between backends after a switch, and
  **archive targets that are not S3** (SFTP, SMB, SharePoint, Google
  Drive): see `recording-store-s3`.
- **"Press 0 for the operator"** during the greeting or after "mailbox
  full": `pbx-extension-routing`, which owns where an extension's
  callers go (§3.6) and will give the mailbox an operator destination.
  Until then a caller who does not leave a message simply hangs up.
- **Forwarding a message to another mailbox** (Asterisk key 8) and
  **undelete within the session** (Asterisk's 7-again): deferred to a
  later voicemail change, not yet named; both keys answer "invalid
  option" here (design D6).
- **Shared mailboxes** and `SetSharedMailboxPin`: `pbx-shared-mailboxes`
  (VQ-6).
- **Greeting upload** from the console: with the prompt library (VQ-4).
- **Audio attached to the email** (`attach_audio`): not planned (VQ-5).
- **Configurable feature codes** (`*97`/`*98` overrides) and
  **configurable no-answer time, forwarding, DND to voicemail**:
  `pbx-extension-routing` (§3.6, §3.13).
- **Ring groups to voicemail:** `pbx-ring-groups` adds the kind; the
  `voicemail` terminal needs no change here.
- **Transfer to voicemail** (LLD-01 §12): `telephony-call-control`.
- **Hot-desk** voicemail lamps and the shared PIN's login use (AC-03.21):
  `pbx-hot-desk`. `extension_pins` is ready for it.
- **Transcription** (FusionPBX parity): LLD-10, R2.
- **Dialler voicemail drop** (A19, OB-08): LLD-06, not this change.
