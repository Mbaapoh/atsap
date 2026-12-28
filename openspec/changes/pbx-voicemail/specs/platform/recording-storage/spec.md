## Purpose

Keeps every recording the platform holds (voicemail first, call recordings
with recording governance later) in one pluggable store, always encrypted
by the platform before it is written under per-tenant keys that the
platform key wraps and that can be re-wrapped when the platform key is
rotated, and played back only through the platform. The installation's
local volume is the default backend; S3-compatible buckets, as the
installation default or a tenant's own, are added by the follow-up
change `recording-store-s3`.

## ADDED Requirements

### Requirement: Recordings are encrypted at rest on every storage backend

The system SHALL encrypt every recording before it is written to any
storage backend, with AES-256-GCM under a per-tenant data key that is
itself stored only wrapped by the installation's platform key. A
recording SHALL never be written to a backend in clear. A stored
recording that was altered, truncated, or moved to another tenant's or
another recording's location SHALL fail to decrypt, and the altered part
SHALL never be played.

#### Scenario: A stored voicemail is unreadable on the local disk
- **WHEN** a message is stored on an installation that uses the local backend and the file on the storage volume is read directly
- **THEN** the file is not audio (it has no WAV header and does not play), and the platform still plays the message in the console

#### Scenario: An altered recording is refused
- **WHEN** one byte of a stored recording is changed or its end is cut off and the message is played
- **THEN** playback stops with "This message's audio could not be read", and no audio from the altered part is returned

#### Scenario: A recording moved to another tenant cannot be read
- **WHEN** a stored recording is copied to the location of a recording of another tenant or another message and played from there
- **THEN** it fails to decrypt and no audio is returned

### Requirement: Recordings are stored in the installation's default backend and keep the backend they were written to

The system SHALL store recordings in the installation's default backend,
which SHALL be the local storage volume when nothing else is configured.
Each recording SHALL keep a record of the backend it was written to, and
SHALL always be read and deleted from that backend, so that a later
change of backend never makes it unreadable. A default backend that is
unknown or cannot be written to SHALL stop the application from
starting, with the reason.

#### Scenario: A new installation stores locally with no setup
- **WHEN** an installation with no storage configuration stores a message
- **THEN** the message is kept, encrypted, on the local storage volume

#### Scenario: A default backend that cannot be used stops start-up
- **WHEN** the configured default backend is unknown, or refuses a test write at start-up
- **THEN** the application does not start and its log names the backend and the reason, without the secret

### Requirement: Clear audio is removed from the engine spool after hand-off

The system SHALL take each finished recording from the engine's spool,
encrypt it into the store and delete the spool copy only after the
recording's owner (a voicemail message) is committed. The hand-off SHALL
survive a crash at any step and store each recording exactly once. While
storage is unreachable the spool copy SHALL be kept and the hand-off
retried; the caller SHALL never be affected, and administrators SHALL be
alerted after 15 minutes. A spool file that no hand-off knows of SHALL be
deleted after 1 hour, and a stored object that no recording owns SHALL be
deleted after 24 hours.

#### Scenario: The spool copy is removed after the message is stored
- **WHEN** a caller leaves a message and it is stored
- **THEN** the recording is no longer in the engine's spool

#### Scenario: A crash during the hand-off stores the message once
- **WHEN** the application stops after the upload and before the message is committed, or after the commit and before the spool copy is deleted, and starts again
- **THEN** the message is listed exactly once, its audio is stored exactly once, and the spool copy is removed

#### Scenario: Unreachable storage keeps the recording until it can be stored
- **WHEN** storage is unreachable while a caller leaves a message
- **THEN** the caller hears nothing different, the spool copy is kept, the hand-off is retried, an administrator alert is raised after 15 minutes, and once storage returns the message is stored and listed

#### Scenario: A forgotten spool file is removed
- **WHEN** a recording file in the engine's spool has no hand-off and is older than 1 hour
- **THEN** it is deleted

#### Scenario: An orphaned stored object is removed
- **WHEN** a stored object under a recording namespace has no hand-off, no message and no pending purge, and is older than 24 hours
- **THEN** it is deleted

### Requirement: Playback is decrypted by the platform through short-lived links

The system SHALL play a stored recording only through the platform, which
decrypts it while streaming. A browser SHALL receive a link on the
platform's own address that plays one recording for at most 5 minutes,
never a link to the storage backend. Playing a recording to a phone SHALL
leave no decrypted copy behind once the playback ends or the call ends.

#### Scenario: The browser plays through the platform, never the storage backend
- **WHEN** the owner presses Play on a stored message
- **THEN** the audio is fetched from a link on the platform's address that expires within 5 minutes, and no response names the storage backend, its location or the object key

#### Scenario: A phone plays a message without leaving a clear copy
- **WHEN** a message is played to a phone, and the caller then presses 7, hangs up mid-message, or lets it play to its end
- **THEN** within 10 seconds of the playback ending no decrypted copy of the message remains anywhere the engine can read

### Requirement: The platform key can be rotated by re-wrapping every tenant key

The system SHALL let the installation operator rotate the platform key:
with the new key configured as current and the old one as previous, a
`rewrap` command SHALL re-wrap every tenant data key still wrapped by
the old key under the new one, identified by key id, without
re-encrypting any recording. The command SHALL be idempotent and
resumable, and SHALL audit each re-wrap per tenant. While any tenant key
is still wrapped by the old key, both keys SHALL decrypt, and the
application SHALL refuse to start without the old key. Once the command
has completed, the new key alone SHALL be enough.

#### Scenario: Rewrap moves every tenant key to the new platform key
- **WHEN** the operator configures a new platform key as current, keeps the old one as previous, and runs `rewrap` on an installation where two tenants have recordings
- **THEN** every tenant data key is wrapped by the new key id, each tenant's audit log holds one re-wrap entry with the old and new key ids and no key material, no recording is rewritten, and every recording still plays

#### Scenario: Both platform keys decrypt during the rotation window
- **WHEN** `rewrap` has re-wrapped one tenant's key but not yet the other's
- **THEN** recordings of both tenants play, and new recordings of both tenants are stored and play

#### Scenario: After rewrap only the new platform key is needed
- **WHEN** `rewrap` has completed and the application is restarted with the old key removed
- **THEN** every recording plays, and the old key alone can unwrap no tenant data key

#### Scenario: An interrupted rewrap resumes
- **WHEN** `rewrap` stops part-way and is run again, and is then run a third time
- **THEN** the second run re-wraps only the keys still under the old key id, each exactly once, and the third run changes nothing and reports none left

#### Scenario: The old platform key cannot be dropped early
- **WHEN** the application starts without the previous key while some tenant data key is still wrapped by it
- **THEN** the application does not start, and its log names the old key id and how many tenant keys still use it, without any key material
