## ADDED Requirements

### Requirement: A party can be held and resumed without leaving the call

The system SHALL put a Connected participant on hold by taking it out of the call's main bridge and playing music on hold on its own channel, without creating another bridge. The held participant SHALL become OnHold, SHALL remain the same participant, and SHALL keep accruing usage. The call SHALL stay Active. Resuming SHALL put the participant back into the same main bridge as Connected, without changing when it answered. A participant that is not Connected SHALL NOT be held. A step that fails SHALL leave every party where it was before the request.

#### Scenario: The far party is put on hold
- **WHEN** B holds A on a two-party Active call between A and B
- **THEN** A hears music on hold, B hears silence, A is OnHold, one hold operation is open in state Held, the call is still Active, and exactly one `call.held` event is recorded

#### Scenario: Resume restores the conversation with the same participant
- **WHEN** B resumes A, who has been on hold for 30 seconds
- **THEN** A and B hear each other again, A is Connected with the same participant id and the same answer time, the hold operation ends with outcome Resumed, and A's usage has one entry for every second, including the seconds on hold

#### Scenario: A ringing or transferring party cannot be held
- **WHEN** a hold is requested for a participant that is Ringing or Transferring
- **THEN** it is refused as not connected, and no operation is opened

#### Scenario: Music on hold that fails to start leaves the call as it was
- **WHEN** the engine refuses to start music on hold for A after A was taken out of the bridge
- **THEN** A is put back in the main bridge, the hold operation ends with outcome Ended and reason `moh_failed`, and the request is answered as unavailable

#### Scenario: The holder hears a reminder
- **WHEN** A has been held for the reminder interval (120 seconds by default)
- **THEN** the holder hears one short reminder tone, and a `call.hold_reminder` event is recorded; with the interval set to 0, no tone is played

### Requirement: A desk phone's own hold key is reflected in the call

When a phone in a call holds by its own hold key (a SIP re-INVITE to `sendonly` or `inactive`), the other party SHALL hear music on hold, and the system SHALL record the other party as OnHold with hold origin `phone` and a hold operation of origin `phone_hold`. When the phone takes the call off hold, the other party SHALL become Connected again. With three or more parties, the holding phone SHALL be marked muted, and the others SHALL keep talking.

#### Scenario: A desk phone holds and unholds
- **WHEN** desk phone B in a two-party call with A presses its hold key, and later presses it again
- **THEN** A hears music on hold and is OnHold with origin `phone`, and after the second press A and B hear each other and A is Connected

#### Scenario: A phone hold in a three-party call mutes only the holder
- **WHEN** desk phone B holds in a call of A, B and C
- **THEN** A and C keep hearing each other, B is marked muted, and nobody hears music on hold

### Requirement: A held party is never left with nobody behind it

When the internal party whose departure leaves a held party with nobody behind it hangs up, the system SHALL ring that party's extension back for 20 seconds while the held party keeps hearing music on hold. If the recall is answered, the held party SHALL be resumed with the answering party. If it is not, the extension's no-answer rule SHALL apply. If there is no rule, the held party SHALL hear a goodbye announcement and leave with reason `hold_abandoned`. An emergency call SHALL never be ended by this rule.

#### Scenario: The holder hangs up and answers the recall
- **WHEN** B holds A and hangs up, and B's extension answers the recall within 20 seconds
- **THEN** A is resumed with a new participant for B's extension, on the same call

#### Scenario: The recall is not answered and the holder has voicemail
- **WHEN** B holds A, hangs up, and does not answer the recall, and B's extension has a mailbox
- **THEN** A reaches B's voicemail on the same call

#### Scenario: The recall is not answered and there is no rule
- **WHEN** B holds A, hangs up, does not answer the recall, and B's extension has no no-answer rule
- **THEN** A hears a goodbye announcement and leaves with reason `hold_abandoned`, and the call ends

#### Scenario: A held emergency call keeps recalling
- **WHEN** a held emergency call's holder hangs up and the recall is not answered
- **THEN** the call is not ended, A stays on hold, and the recall is tried again

### Requirement: A blind transfer moves the other party to a new destination in the same call

The system SHALL blind-transfer a Connected or OnHold participant (the transferee) by removing the transferor from the call at once and ringing the destination for the transferee inside the same call. The transferee SHALL hear ringback while the destination rings. When the destination answers, the destination SHALL join the same main bridge as a new participant. The transferee SHALL keep its participant, its answer time and unbroken usage. The transferor SHALL leave with reason `transferred`. A destination that is voicemail, a queue or a call flow SHALL take the transferee at once. When the destination does not answer, is busy or is unreachable, its own no-answer rule SHALL apply. Without such a rule, the transferor's extension SHALL be rung back for 20 seconds. If nobody answers, the transferee SHALL hear an announcement and leave with reason `transfer_failed`. An emergency call SHALL never be ended by a failed transfer. Only one transfer SHALL be open on a call at a time.

#### Scenario: Blind transfer to an extension that answers
- **WHEN** B blind-transfers A to extension C and C answers
- **THEN** A and C hear each other on the same call id, B left with reason `transferred` when the transfer started, C is a new participant attributed to C's extension and owner, the blind-transfer operation ends with outcome Completed, and A's usage has no missing or duplicate second across the transfer

#### Scenario: The target does not answer and has voicemail
- **WHEN** B blind-transfers A to extension C, which rings for its ring time without answer and has a mailbox
- **THEN** A reaches C's voicemail on the same call, and the operation ends with outcome Completed

#### Scenario: The target has no rule and the transferor answers the recall
- **WHEN** B blind-transfers A to extension C, C does not answer, C has no no-answer rule, and B answers the recall
- **THEN** A and B hear each other again with a new participant for B's extension, and the operation ends with outcome Recalled

#### Scenario: Nobody answers and the transfer fails
- **WHEN** B blind-transfers A to extension C, C does not answer and has no rule, and B does not answer the recall
- **THEN** A hears an announcement and leaves with reason `transfer_failed`, and the operation ends with outcome Failed

#### Scenario: The transferee hangs up while the target rings
- **WHEN** A hangs up while C is ringing for a blind transfer
- **THEN** C's ringing leg is cancelled, the operation ends with outcome TransfereeLeft, and no engine channel of the call remains

#### Scenario: Blind transfer to voicemail, a queue or a call flow
- **WHEN** B blind-transfers A to an extension's voicemail, to a queue, or to a call flow
- **THEN** A hears that mailbox's greeting, the queue's music, or the flow's first prompt on the same call, with no ringing leg, and the operation ends with outcome Completed

#### Scenario: An originated party can be transferred
- **WHEN** B placed a call to an external party A by click-to-call and blind-transfers A to extension C
- **THEN** C rings for A, and on answer A and C are connected exactly as for an arriving caller

#### Scenario: Two transfers on one call at once
- **WHEN** two transfers are started on the same call at the same moment
- **THEN** exactly one proceeds, and the other is refused because a transfer is already in progress

### Requirement: An announced transfer lets the transferor talk to the target first

The system SHALL start an announced (attended) transfer by putting the transferee on hold with music, moving the transferor into a consult bridge of the same call, and ringing the target there for up to 30 seconds. The transferor SHALL be able to swap between the transferee and the target, complete or cancel. Completing SHALL connect the transferee and the target in the call's main bridge, and the transferor SHALL leave with reason `transferred`. Cancelling, or the target refusing, not answering or hanging up, SHALL return the transferor to the transferee automatically. If the transferee hangs up during the consultation, the transferor and the target SHALL continue as an ordinary call. If the transferor hangs up while talking to the target, the transfer SHALL complete. If the transferor hangs up while the target is still ringing, the transfer SHALL continue as a blind transfer.

#### Scenario: Consult, then complete
- **WHEN** B starts a consultation of A's call with extension C, C answers, and B completes
- **THEN** during the consultation A hears music and B and C hear each other, and after completion A and C hear each other in the same main bridge, B left with reason `transferred`, and the operation ends with outcome Completed

#### Scenario: Swap between the parties
- **WHEN** B swaps twice during a consultation with C
- **THEN** after the first swap B talks to A while C hears music, and after the second B talks to C while A hears music

#### Scenario: Cancel the consultation
- **WHEN** B cancels a consultation with C
- **THEN** C is hung up, A and B hear each other again, and the operation ends with outcome Cancelled

#### Scenario: The target does not answer or refuses
- **WHEN** C does not answer within 30 seconds, or rejects the consultation call
- **THEN** A and B hear each other again automatically, and the operation ends with outcome Cancelled

#### Scenario: The target hangs up during the consultation
- **WHEN** C hangs up while consulting with B
- **THEN** A and B hear each other again automatically

#### Scenario: The transferee hangs up during the consultation
- **WHEN** A hangs up while B consults with C
- **THEN** B and C keep talking as an ordinary call, the operation ends with outcome TransfereeLeft, and a later complete is refused as already finished

#### Scenario: The transferor hangs up while talking to the target
- **WHEN** B hangs up while consulting with C, who has answered
- **THEN** A and C hear each other, and the operation ends with outcome Completed

#### Scenario: The transferor hangs up while the target rings
- **WHEN** B hangs up while C is still ringing for a consultation
- **THEN** the consultation becomes a blind transfer of A to C in one step, C keeps ringing, and the blind-transfer no-answer rules apply

### Requirement: A third party can be added to a call

The system SHALL add a person or number to an Active call by ringing it while the existing parties keep talking. Only the party who asked SHALL hear ringback. On answer, the new party SHALL join the call's main bridge, so every party hears every other, on the same call. The number of live parties SHALL NOT exceed the installation's ad-hoc limit (3 by default). An unanswered, busy or refused addition SHALL leave the call as it was. The call SHALL continue while at least two live parties remain, whoever leaves. A party SHALL be removable from the call, unless the removal would leave nobody.

#### Scenario: Add a third party who answers
- **WHEN** B adds C to a call between A and B and C answers
- **THEN** A, B and C all hear each other, C is a new participant of the same call, and a `call.participant_added` event is recorded

#### Scenario: The added party does not answer
- **WHEN** B adds C and C does not answer, is busy or rejects
- **THEN** A and B are still talking, the add operation ends with outcome NoAnswer, B hears one short error tone, and any capacity taken for C is released

#### Scenario: The initiator hangs up while the new party rings
- **WHEN** B adds C and hangs up before C answers
- **THEN** C keeps ringing and, on answer, joins A

#### Scenario: Everyone else leaves while the new party rings
- **WHEN** B adds C, and A and B both hang up before C answers
- **THEN** C's ringing leg is cancelled, and the add operation ends with outcome Cancelled and reason `initiator_left`

#### Scenario: The conference is full
- **WHEN** a call already has the maximum number of live parties and another party is added
- **THEN** the addition is refused, and the call is unchanged

#### Scenario: A party is removed
- **WHEN** B removes C from a call of A, B and C
- **THEN** C is hung up with reason `kicked`, A and B keep talking, and a `call.participant_removed` event is recorded

#### Scenario: The initiator leaves the conference
- **WHEN** B, who added C, hangs up in a call of A, B and C
- **THEN** A and C keep talking

### Requirement: Call-control operations are recorded, one at a time per party

Every hold, blind transfer, announced transfer and addition SHALL be recorded as one operation with its kind, origin, subject, initiator, target, destination and timestamps. Its state changes SHALL commit in the same transaction as the participants' states and their events. A participant SHALL have at most one open operation, and a call SHALL have at most one open transfer. An ended operation's outcome SHALL never change. Events SHALL carry platform identifiers only, never an engine channel, bridge or endpoint.

#### Scenario: A second operation on the same party is refused
- **WHEN** a hold and a transfer of the same participant are requested at the same moment
- **THEN** exactly one opens, and the other is refused without effect

#### Scenario: An ended operation is immutable
- **WHEN** an attempt is made to change an operation that has ended
- **THEN** the store refuses it, and the recorded outcome is unchanged

#### Scenario: Events carry no engine identifier
- **WHEN** a hold, transfer and addition each complete
- **THEN** their events contain call, participant and operation identifiers, and no channel, bridge or endpoint identifier

### Requirement: A desk phone's transfer key performs the same transfer as the console

When a desk phone or softphone transfers with its own transfer key (SIP REFER), the system SHALL resolve the referred target exactly as that extension dialling it, with the extension's outbound class. It SHALL perform the same blind or announced transfer as a console request, recorded with origin `phone_refer`, and SHALL tell the phone the outcome. An announced transfer that replaces the phone's consultation call SHALL merge that call into the original call, keeping the target's usage continuous. A target the extension may not reach, or a REFER that names another tenant's call, SHALL be refused with the call unchanged.

#### Scenario: A desk phone blind-transfers with its transfer key
- **WHEN** desk phone B in a call with A blind-transfers to 1002 with its transfer key
- **THEN** A and extension 1002 are connected on the same call, B left with reason `transferred`, and the operation has origin `phone_refer`

#### Scenario: A desk phone completes an announced transfer
- **WHEN** desk phone B consults C on a second line and completes the transfer with its transfer key
- **THEN** A and C are connected on A's original call, the consultation call ends as merged into it, and C's usage has no missing or duplicate second across the merge

#### Scenario: A REFER to a number the extension may not dial
- **WHEN** desk phone B transfers to an external number its outbound class does not allow
- **THEN** the phone is told the transfer was declined, and A and B's call is unchanged

#### Scenario: A REFER naming another tenant's call
- **WHEN** a REFER names a dialog that belongs to another tenant
- **THEN** it is refused, and nothing about the other tenant's call changes or is revealed

### Requirement: No call-control failure drops a conversation

A failed call-control step SHALL return every party to its last stable position and SHALL NOT hang up any party that was in conversation before the operation began. After the engine's event stream reconnects, the system SHALL reconcile each live call against the engine and resolve each open operation. When the engine has restarted, every open operation SHALL end with outcome Lost. When the application restarts, every open operation SHALL end with outcome Lost and reason `app_restart`, and no channel the application created SHALL survive.

#### Scenario: A step fails before anything changed
- **WHEN** the engine times out on the first step of a blind transfer
- **THEN** A and B are still talking, no operation is left open, and the request is answered as unavailable

#### Scenario: The target answered during an event-stream gap
- **WHEN** the event stream is down for 10 seconds while a blind-transfer target answers
- **THEN** after the reconnect, the target is in the main bridge with the transferee, and the operation ends with outcome Completed

#### Scenario: The engine restarts with calls on hold and in consultation
- **WHEN** the engine restarts while one call is on hold and another is in a consultation
- **THEN** both operations end with outcome Lost and reason `engine_lost`, their participants leave with reason `engine_lost`, both calls end, and the licence and trunk channels they held are released

#### Scenario: The application restarts mid-consultation
- **WHEN** the application restarts while a consultation is in progress
- **THEN** the operation ends with outcome Lost and reason `app_restart`, and no channel or bridge the application created remains in the engine
