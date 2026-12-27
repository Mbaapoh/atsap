## Purpose

Lets a caller leave a message for an extension that does not answer, and
lets the extension's owner hear, keep and delete those messages from the
console or a phone, see a waiting-message lamp and receive an email
notice, under tenant isolation and a retention period.

## ADDED Requirements

### Requirement: Every extension has a mailbox configured through the public API

The system SHALL give every extension one mailbox, created with the
extension and deleted with it, whose number is the extension number. A
mailbox SHALL hold enabled, a notify email, a maximum message count
(10–1000, default 100) and a maximum message length (10–600 seconds,
default 180). The extension's owner SHALL change the notify email of
their own mailbox; a tenant administrator SHALL change every mailbox
field and the tenant's voicemail settings: retention (7–3650 days,
default 180), email link expiry (1–30 days, default 7) and whether the
PIN is required from the mailbox's own phone (default yes). Every change
SHALL be audited, and mailboxes SHALL be isolated per tenant.

#### Scenario: A new extension has a mailbox
- **WHEN** an administrator creates extension 1005
- **THEN** a mailbox numbered 1005 exists for it, enabled, with no messages and the default limits

#### Scenario: Extensions that existed before voicemail have mailboxes
- **WHEN** the platform is upgraded on an installation with existing extensions
- **THEN** each existing extension has one enabled mailbox numbered as the extension

#### Scenario: The owner sets where notices are sent
- **WHEN** the owner of extension 1001 sets the notify email of their mailbox
- **THEN** the change is saved and audited, and later notices go to that address

#### Scenario: The owner cannot change the limits
- **WHEN** the owner of extension 1001, who is not an administrator, changes their mailbox's maximum message count
- **THEN** the request is refused as not permitted and nothing changes

#### Scenario: A value outside its range is refused
- **WHEN** an administrator sets a maximum message length of 5 seconds
- **THEN** the request is refused with "Between 10 and 600 seconds" and nothing changes

#### Scenario: A retention outside its range is refused
- **WHEN** an administrator sets the tenant's voicemail retention to 3 days
- **THEN** the request is refused with "Keep messages between 7 and 3650 days"

#### Scenario: Deleting an extension deletes its mailbox
- **WHEN** an administrator deletes an extension whose mailbox holds messages and no flow uses it
- **THEN** the mailbox and its messages are gone, and each message deletion is audited with the reason `extension_deleted`

#### Scenario: Mailboxes are isolated per tenant
- **WHEN** a person of one tenant lists, reads or updates mailboxes, or names another tenant's mailbox id
- **THEN** only that tenant's mailboxes are visible or changed, and the other tenant's mailbox is answered as not found

### Requirement: A phone PIN protects each mailbox

The system SHALL let the owner of an extension set its phone PIN, and an
administrator set or reset any extension's PIN; an administrator's reset
SHALL clear the failure count and any lock, and SHALL be audited with the
value redacted. A PIN SHALL be 4 to 10
digits and SHALL NOT be an ascending or descending run, one repeated
digit, or the extension number. The PIN SHALL be stored only as a
one-way hash, and SHALL never be returned, logged or placed in an event;
the API SHALL say only whether a PIN is set and whether it is locked.
Three wrong PINs in one call SHALL end the call, and five wrong PINs in
15 minutes for one extension SHALL lock its PIN for 15 minutes, during
which a correct PIN is refused the same way as a wrong one.

#### Scenario: An easy PIN is refused
- **WHEN** the owner sets the PIN 1234, 0000, their extension number, a 3-digit or an 11-digit PIN
- **THEN** the request is refused with "Use 4–10 digits that are not easy to guess"

#### Scenario: A PIN is never shown again
- **WHEN** the owner sets a valid PIN and then reads their mailbox
- **THEN** the response says a PIN is set and contains neither the PIN nor its hash, and the audit entry shows the value redacted

#### Scenario: A member cannot set someone else's PIN
- **WHEN** an agent sets the PIN of an extension they do not own
- **THEN** the request is refused as not permitted

#### Scenario: Three wrong PINs end the call
- **WHEN** a caller enters a wrong PIN three times in one call
- **THEN** the call ends with the reason `pin_failed`

#### Scenario: Repeated failures lock the PIN
- **WHEN** five wrong PINs are entered for one extension within 15 minutes
- **THEN** for the next 15 minutes even the correct PIN is refused as wrong, and the owner's console shows the PIN as locked

#### Scenario: An administrator resets a locked PIN
- **WHEN** a tenant administrator sets a new PIN for extension 1001, whose PIN is locked
- **THEN** the new PIN is saved, the lock and the failure count are cleared so the new PIN works at once, and the audit log holds the reset with the actor and the value redacted

### Requirement: A caller leaves a message after the greeting

The system SHALL answer a caller who reaches an enabled mailbox, play the
mailbox's temporary greeting when one is set, whatever the situation;
otherwise the greeting for the situation (unavailable or busy; else the
recorded name followed by "is unavailable" or "is busy"; else the
extension number spoken followed by the same), play a beep, and record
until the caller presses `#`, stays silent for 10 seconds, reaches the
mailbox's maximum length or hangs up. `#` during the greeting SHALL skip
to the beep. A recording of at least 2 seconds SHALL be stored as a new
message with the caller's number and name, time and length; a shorter
one SHALL be discarded. A full mailbox SHALL be announced as full and
the call ended, and when several callers record into the last free
place, exactly one message SHALL be stored.

#### Scenario: A caller hears the unavailable greeting and leaves a message
- **WHEN** a caller reaches a mailbox with an unavailable greeting, speaks for 5 seconds after the beep and hangs up
- **THEN** a new message of about 5 seconds with the caller's number is stored, and a `pbx.voicemail_deposited` event naming the mailbox and message (no audio, no file name) is published

#### Scenario: A caller who reached a busy extension hears the busy greeting
- **WHEN** a caller reaches a mailbox because the extension was busy, and the mailbox has a busy greeting
- **THEN** the caller hears the busy greeting before the beep

#### Scenario: A temporary greeting overrides the others while set
- **WHEN** the owner of 1001 has recorded a temporary greeting as well as unavailable and busy greetings, and a caller reaches the mailbox because 1001 was busy
- **THEN** the caller hears the temporary greeting, not the busy one; and once the owner removes the temporary greeting, by phone or in the console, the next caller hears the greeting for the situation again

#### Scenario: Without a greeting the name is used
- **WHEN** a caller reaches a mailbox with a recorded name and no unavailable greeting
- **THEN** the caller hears the name followed by "is unavailable", then the beep

#### Scenario: Without a greeting or a name the number is spoken
- **WHEN** a caller reaches mailbox 1001, which has no greeting and no name
- **THEN** the caller hears "the person at extension 1 0 0 1 is unavailable", then the beep

#### Scenario: The greeting can be skipped
- **WHEN** a caller presses `#` during the greeting
- **THEN** the greeting stops and the beep plays at once

#### Scenario: A message shorter than 2 seconds is discarded
- **WHEN** a caller hangs up 1.5 seconds after the beep
- **THEN** no message is stored and no audio is kept

#### Scenario: A caller who hangs up during the greeting leaves nothing
- **WHEN** a caller hangs up before the beep
- **THEN** no message is stored and no event is published

#### Scenario: Recording stops at the maximum length
- **WHEN** a caller keeps speaking past the mailbox's maximum message length
- **THEN** recording stops at that length, the message is stored with that length, and the call ends

#### Scenario: A full mailbox is announced
- **WHEN** a caller reaches a mailbox that holds its maximum number of messages
- **THEN** the caller hears that the mailbox is full, nothing is recorded, and the call ends with the reason `voicemail_full`

#### Scenario: Two callers race for the last place
- **WHEN** two callers finish recording at the same moment into a mailbox with one free place
- **THEN** exactly one message is stored, and the mailbox never holds more than its maximum

### Requirement: An extension call that is not answered goes to the extension's mailbox

The system SHALL send a call to an extension (a direct inbound number,
another extension dialling it, or a flow's extension destination) to that
extension's mailbox when the mailbox is enabled and the extension does
not answer within 20 seconds, answers busy, or has no phone registered.
The caller SHALL hear the busy greeting when the extension was busy and
the unavailable greeting otherwise. When the mailbox is disabled, the
call SHALL end as it does without voicemail. A caller who hangs up while
the extension rings SHALL leave no message.

#### Scenario: No answer reaches the mailbox
- **WHEN** a carrier call to a number assigned to extension 1001 rings for 20 seconds without answer
- **THEN** the phone stops ringing and the caller hears 1001's unavailable greeting and can leave a message

#### Scenario: A busy extension reaches the mailbox with the busy greeting
- **WHEN** extension 1002 dials 1001, and 1001's phone answers busy
- **THEN** the caller reaches 1001's mailbox and hears the busy greeting

#### Scenario: An extension with no phone registered reaches the mailbox at once
- **WHEN** a caller dials an extension that has no registered phone
- **THEN** the caller reaches its mailbox without ringing

#### Scenario: A disabled mailbox keeps today's behaviour
- **WHEN** an administrator has disabled 1001's mailbox and a call to 1001 is not answered
- **THEN** the call ends as unanswered and no greeting is played

#### Scenario: A flow's extension destination falls back to the mailbox
- **WHEN** a caller selects a menu option whose destination is extension 1001 and 1001 does not answer within 20 seconds
- **THEN** the caller reaches 1001's mailbox

### Requirement: A queue can send waiting callers to a mailbox

The system SHALL accept a mailbox as a queue's overflow, no-agents or
full destination, and a caller who leaves the queue that way SHALL reach
that mailbox's deposit with its unavailable greeting.

#### Scenario: The maximum wait ends in a mailbox
- **WHEN** a queue's overflow destination is mailbox 1001 and a caller waits the queue's maximum wait unanswered
- **THEN** the caller leaves the queue, hears 1001's unavailable greeting and can leave a message, and an `EXITWITHTIMEOUT` event is recorded

#### Scenario: A queue's mailbox destination must exist
- **WHEN** an administrator saves a queue whose overflow destination names a mailbox that does not exist or belongs to another tenant
- **THEN** the save is refused naming the field, and nothing is saved

### Requirement: A message being left survives a restart

The system SHALL keep a message whose recording finished while the
application was restarting: on start-up, a finished recording of at
least 2 seconds that has no message SHALL be stored as one, exactly once.
Audio storage being unavailable SHALL never be announced to the caller.

#### Scenario: The application restarts during a message
- **WHEN** the application restarts 5 seconds into a caller's message
- **THEN** the call ends, and after start-up the partial message of at least 2 seconds is listed in the mailbox exactly once

#### Scenario: A replayed recording is stored once
- **WHEN** start-up recovery finds a recording that was already stored as a message
- **THEN** no second message is created

### Requirement: The owner reads and manages messages in the console

The system SHALL show the owner of an extension their mailbox's messages,
new and saved, with the caller, time and length, and SHALL let them play
a message in the browser, save it, mark it new, or delete it after a
confirmation, and SHALL show which greetings are recorded (unavailable,
busy, name, temporary) and let the owner delete any of them, through the
public API only. Playing SHALL use a URL that
plays one message for at most 5 minutes. A link to one message SHALL open
it after sign-in, and once the tenant's email link expiry has passed SHALL
say "This link has expired; open Voicemail". The Voicemail page SHALL be
offered only to people who own an extension or may administer voicemail.

#### Scenario: The owner sees new and saved messages
- **WHEN** the owner of 1001 opens Voicemail with two new and one saved message
- **THEN** New lists two messages and Saved lists one, newest first, each with caller, time and length

#### Scenario: The owner plays a message in the browser
- **WHEN** the owner presses Play on a new message
- **THEN** the message plays in the page from a URL that expires within 5 minutes and plays no other message

#### Scenario: Saving and marking new move a message
- **WHEN** the owner saves a new message, then marks it new again
- **THEN** it moves to Saved and back to New, and the mailbox's counts follow

#### Scenario: Deleting asks for confirmation
- **WHEN** the owner presses Delete on a message and confirms
- **THEN** the message is gone from the list and from storage, and the deletion is audited with the reason `user`

#### Scenario: A message link opens the message
- **WHEN** the owner follows the link from a voicemail notice within the link expiry
- **THEN** after sign-in the console opens that message ready to play

#### Scenario: An expired message link says so
- **WHEN** the owner follows a notice link after the tenant's email link expiry has passed
- **THEN** the console shows "This link has expired; open Voicemail" and the message is still listed in Voicemail

#### Scenario: A deleted message's URL stops playing
- **WHEN** a playback URL is used after its message was deleted, or after 5 minutes
- **THEN** no audio is returned

#### Scenario: Voicemail is not offered to a member without an extension
- **WHEN** an agent who owns no extension signs in
- **THEN** the navigation has no Voicemail entry and opening /voicemail says there is no mailbox for them

### Requirement: Listening to someone else's voicemail needs permission and a reason

The system SHALL let only the extension's owner list and play their
mailbox without a reason. A tenant administrator SHALL play another
person's message only after giving a reason, which SHALL be written to
the audit log with the actor, mailbox and message. A supervisor or agent
who does not own the extension SHALL NOT list or play its messages. An
owner's own plays SHALL NOT create audit entries.

#### Scenario: An administrator without a reason is refused
- **WHEN** an administrator asks to play a message in a mailbox they do not own and gives no reason
- **THEN** the request is refused with "Give a reason to listen to someone else's voicemail"

#### Scenario: An administrator with a reason is audited
- **WHEN** an administrator gives the reason "customer complaint review" and plays the message
- **THEN** the message plays and the audit log holds one entry with the actor, the mailbox, the message and the reason

#### Scenario: A supervisor cannot listen
- **WHEN** a supervisor asks to list or play the messages of an extension they do not own
- **THEN** the request is refused as not permitted

#### Scenario: Another tenant's message is not found
- **WHEN** a person names a message id that belongs to another tenant
- **THEN** the request is answered as not found and reveals nothing of the message

### Requirement: A phone's message lamp shows waiting messages

The system SHALL show on every phone of an extension, desk phone or
browser phone, whether its mailbox has new messages, within 10 seconds of
a message being stored, played, saved, marked new or deleted, and SHALL
correct a lamp whose update was missed within 60 seconds.

#### Scenario: A new message lights the lamp
- **WHEN** a message is stored in 1001's mailbox, which had no new messages
- **THEN** within 10 seconds 1001's phones show a waiting message

#### Scenario: The last new message read turns the lamp off
- **WHEN** the owner saves or deletes the only new message
- **THEN** within 10 seconds 1001's phones show no waiting message

#### Scenario: A missed update is corrected
- **WHEN** a lamp update fails to reach the engine after a deposit
- **THEN** within 60 seconds the engine has the mailbox's correct counts

### Requirement: Messages are retrieved from a phone

The system SHALL open the dialling extension's own mailbox when a
registered phone dials `*97`, and SHALL ask for a mailbox number when it
dials `*98` or a caller reaches a flow's voicemail menu destination. It
SHALL ask for the mailbox's PIN, except on `*97` from the mailbox's own
extension when the tenant does not require the PIN from the own phone. A
mailbox with no PIN set SHALL tell the caller to set one in the console
and end the call. Every function the menu offers SHALL use the key
Asterisk's `VoiceMailMain` assigns to it by default: main menu 1 play
new messages, 2 change folder (then 0 New, 1 Saved), 0 mailbox options,
`*` help, `#` exit; for a message 4 previous, 5 repeat, 6 next, 7 delete,
9 save, `*` help, `#` exit, and while it plays `*` rewinds and `#` skips
ahead 3 seconds; mailbox options 1 record the unavailable greeting, 2 the
busy greeting, 3 the name, 4 the temporary greeting (when one is set: 1
re-record, 2 remove), 5 change the PIN, `*` back. Keys of functions not
offered SHALL play "invalid option" and repeat the menu. When a
temporary greeting is set, the main menu SHALL first say so. A new
message played to its end SHALL become saved. Emergency numbers SHALL
still be matched before `*97` and `*98`.

#### Scenario: The owner hears a new message with their PIN
- **WHEN** 1001 dials `*97`, enters the right PIN and presses 1
- **THEN** the newest new message plays, and when it ends it is saved and the lamp updates

#### Scenario: The own phone may skip the PIN
- **WHEN** the tenant does not require the PIN from the own phone and 1001 dials `*97`
- **THEN** the main menu plays without a PIN prompt

#### Scenario: Another phone always needs the PIN
- **WHEN** 1002 dials `*98`, enters mailbox 1001 and then 1001's PIN
- **THEN** 1001's main menu plays, and without the right PIN it does not

#### Scenario: A flow's voicemail menu asks for the mailbox
- **WHEN** a caller reaches a flow destination of kind voicemail menu
- **THEN** the caller is asked for a mailbox number and its PIN before any message is played

#### Scenario: Deleting from the phone
- **WHEN** the owner presses 7 while a message plays
- **THEN** the message is deleted, audited with the reason `user`, and the next message plays

#### Scenario: A greeting is recorded by phone
- **WHEN** the owner presses 0, then 1, records a greeting and presses 1 to accept
- **THEN** the next caller who reaches the mailbox unanswered hears that greeting

#### Scenario: A temporary greeting is recorded and removed by phone
- **WHEN** the owner presses 0, then 4, records a greeting and presses 1 to accept, and later dials `*97` again, presses 0, 4, then 2
- **THEN** after the first call callers hear the temporary greeting and the main menu starts by saying a temporary greeting is set; after the second, callers hear the usual greeting and the reminder is gone

#### Scenario: The menu keys match Asterisk's defaults
- **WHEN** the owner presses 0 then 5 in the main menu, and presses 8 while a message plays
- **THEN** 0 then 5 starts the PIN change, and 8 (forward, not offered) plays "invalid option" and the message menu again

#### Scenario: Without a PIN the phone says to use the console
- **WHEN** 1001 has no PIN set and the tenant requires one, and 1001 dials `*97`
- **THEN** the caller hears that no PIN is set and to use the console, and the call ends

#### Scenario: Emergency still comes first
- **WHEN** a registered phone dials the tenant's emergency number
- **THEN** the emergency call is placed as before, untouched by the voicemail codes

### Requirement: The owner is emailed a link for each new message

The system SHALL send, within 60 seconds of a message being stored, one
plain-text email to the mailbox's notify email or, when none is set, the
extension owner's sign-in email. The email SHALL carry the caller, time,
length and a console link to the message, and SHALL NOT carry the audio,
a playback URL, or any engine or storage identifier. Delivery SHALL be
retried at 30 seconds, 2 minutes, 10 minutes and 1 hour, then the message
SHALL be marked as not notified; a failed email SHALL never affect a
call. A message SHALL produce at most one email even if it is processed
again. The owner of a full mailbox SHALL be emailed at most once a day.

#### Scenario: A notice arrives with a link and no audio
- **WHEN** a caller leaves a message in 1001's mailbox, whose owner has no notify email set
- **THEN** within 60 seconds the owner's sign-in address receives one email with the caller, time, length and a link to the message, with no attachment

#### Scenario: Processing a message twice sends one email
- **WHEN** a message's notice is processed again after it was sent
- **THEN** no second email is sent

#### Scenario: A failing mail server is retried, then given up
- **WHEN** the mail server refuses every attempt for a message
- **THEN** delivery is retried at the stated intervals, the message is then marked as not notified, and no call is affected

#### Scenario: A mailbox with nobody to notify
- **WHEN** a message is left in the mailbox of an extension with no owner and no notify email
- **THEN** no email is sent and the message is marked as not notified

#### Scenario: A full mailbox is reported once a day
- **WHEN** callers reach 1001's full mailbox twice in one day
- **THEN** the owner receives one "mailbox full" email that day

### Requirement: Messages are kept for the tenant's retention period

The system SHALL delete each message and its audio once the tenant's
retention period has passed since it was received, and SHALL remove the
audio of messages deleted with their extension within one hour. Each
deletion SHALL be audited with its reason, and a message SHALL never be
listed while its audio is kept after deletion.

#### Scenario: An expired message is deleted
- **WHEN** a message's retention period has passed
- **THEN** the message and its audio are deleted, the deletion is audited with the reason `retention`, and the lamp is updated

#### Scenario: Audio of a deleted extension is removed
- **WHEN** an extension with messages is deleted
- **THEN** within one hour the audio of those messages is removed from storage

#### Scenario: A retention change applies to new messages
- **WHEN** an administrator shortens the retention from 180 to 30 days
- **THEN** messages received after the change expire 30 days after they arrive

### Requirement: Voicemail never reveals engine or storage details

The system SHALL NOT expose a recording file name, storage key, engine
path, channel or endpoint in any API response, event, email, console
screen or refusal about voicemail.

#### Scenario: Responses and events carry ids only
- **WHEN** a mailbox, a message list, a playback URL response, a deposit event and a notice email are inspected
- **THEN** none contains a recording name, a storage key, an engine path, a channel or an endpoint
