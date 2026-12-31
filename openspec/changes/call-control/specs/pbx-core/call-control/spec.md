## ADDED Requirements

### Requirement: Call control is offered through the public API to a call's parties

The system SHALL let a person hold, resume, transfer, consult, add to and remove from a call through the public API when one of these holds:
they have a live participant on that call and hold `call.control`. In R1.0 nobody, including a supervisor or tenant administrator, may control a call they are not on (D-112): taking over another person's call comes with `pbx-supervision`, scoped to the supervisor's queues and audited.

A person who may not control a call SHALL receive the same not-found answer as for a call that does not exist or belongs to another tenant. Every removal of a party SHALL be audited.

#### Scenario: A party controls their own call
- **WHEN** an agent with a live participant on a call asks to hold the other party
- **THEN** the hold is performed, and the response carries the operation id and the participant's new state

#### Scenario: A colleague who is not on the call cannot control it
- **WHEN** an agent who is not a party to a call asks to hold or transfer it
- **THEN** the request is refused as not found with "This call has ended or isn't yours.", exactly as for an unknown call id

#### Scenario: A supervisor who is not on the call cannot control it
- **WHEN** a supervisor or tenant administrator who is not a party to an agent's call asks to hold or transfer it
- **THEN** the request is refused as not found with "This call has ended or isn't yours.", exactly as for an unknown call id

#### Scenario: Another tenant's call is invisible
- **WHEN** a tenant administrator asks to transfer a call of another tenant
- **THEN** the request is refused as not found, and nothing is revealed about that call

#### Scenario: A role without the permission is refused
- **WHEN** a person whose roles do not grant `call.control` calls any control RPC
- **THEN** the request is refused with "You don't have permission to do that."

### Requirement: A destination is resolved inside the tenant like a dialled number

The system SHALL accept a transfer, consultation or addition destination as one of these:
- an extension;
- an extension's voicemail;
- a queue;
- a call flow;
- a dialled number, which is resolved exactly as the transferring party dialling it would be: an extension number, an external number or an emergency number.

It SHALL refuse a destination that is unknown, deleted, of a disabled kind, or of another tenant, with one answer for all of them. A consultation or an addition SHALL accept only a destination that rings a person or a number. A transfer to the transferor's own extension SHALL be refused. No transfer SHALL be accepted while the call has three or more live parties.

#### Scenario: Transfer to an extension by its number
- **WHEN** a party transfers to the dialled number of a tenant extension
- **THEN** that extension is rung for the transferee

#### Scenario: An unknown or foreign destination
- **WHEN** a party transfers to an extension id that is deleted or belongs to another tenant
- **THEN** the request is refused as not found with "That destination doesn't exist.", and the call is unchanged

#### Scenario: A consultation with voicemail, a queue or a flow is refused
- **WHEN** a party starts a consultation with an extension's voicemail, a queue or a call flow
- **THEN** it is refused with "Use blind transfer for voicemail, queues and menus.", and the call is unchanged

#### Scenario: A transfer to oneself is refused
- **WHEN** a party transfers the call to their own extension
- **THEN** it is refused with "You can't transfer a call to yourself."

#### Scenario: No transfer during a conference
- **WHEN** a party asks to transfer a call with three live parties
- **THEN** it is refused with "Transfer isn't available during a conference."

### Requirement: Call-control refusals carry stated codes and texts

Every call-control refusal SHALL use the code and console text of the call-control refusal table (design D12) and SHALL never include an engine identifier or store text. A request refused for capacity, screening or state SHALL leave the call exactly as it was. A request that loses a race with another change to the call SHALL be refused as aborted.

#### Scenario: A hold of a party already held from the phone
- **WHEN** a party asks to resume a call that was put on hold from the desk phone
- **THEN** it is refused with "This call was put on hold from the phone. Resume it on the phone."

#### Scenario: A swap before the target answers
- **WHEN** the transferor asks to swap while the consultation target is still ringing
- **THEN** it is refused with "Wait for them to answer before switching."

#### Scenario: Two people change the call at once
- **WHEN** two people send conflicting control requests for the same call at the same moment
- **THEN** one succeeds, and the other is refused with "Someone else just changed this call. Try again."

#### Scenario: The engine is not ready
- **WHEN** a control request arrives while the engine is not ready
- **THEN** it is refused with "Calls can't be changed right now. Your call is unaffected.", and the call continues unchanged

### Requirement: Repeating a control request does not repeat the action

A creating control request (hold, blind transfer, consultation, addition) that carries a request id SHALL return the first answer when repeated during the call's life, without acting again. Resuming, completing or cancelling an operation that already has that outcome SHALL succeed without a second event. Holding a party already held by an API hold SHALL return that hold.

#### Scenario: A retried blind transfer
- **WHEN** a blind transfer is sent twice with the same request id
- **THEN** both responses carry the same operation id, and the target is rung once

#### Scenario: Complete sent twice
- **WHEN** a consultation is completed and the complete request is sent again
- **THEN** the second request succeeds, and no second `call.transferred` event is recorded

#### Scenario: Hold sent twice
- **WHEN** a hold is requested for a party already on an API hold
- **THEN** the response carries the existing hold's operation id, and no second operation is opened

### Requirement: A person sees their own live calls with their control state

The system SHALL list, for the signed-in person, every live call in which they have a live participant. Each call SHALL carry its state, its participants (with state, hold origin, muted flag, display name and number, which one is the person) and its open operations (kind, state, active side, destination label). The system SHALL return the same view for one call to anyone who may control it. The view SHALL contain platform values only, never an engine endpoint or channel. It SHALL reflect a change within 2 seconds.

#### Scenario: A browser-phone call appears with the person's own participant
- **WHEN** a person on a browser-phone call lists their calls
- **THEN** the call is listed with that person's participant marked as theirs, the other party's display name or number, and no engine identifier anywhere in the response

#### Scenario: Someone else's call is not listed
- **WHEN** an agent lists their calls while a colleague is on a call the agent is not part of
- **THEN** the colleague's call is not listed

#### Scenario: An open consultation is visible
- **WHEN** the transferor lists their calls during a consultation
- **THEN** the call shows an announced-transfer operation in Consulting with the target's name and the side being talked to

### Requirement: Transfer targets show who is available

The system SHALL list, to a person who holds `pbx.presence.read`, the tenant's extensions, queues and call flows as transfer targets, searchable by name or number. Each extension SHALL carry an availability:
- Available: a device is registered and the extension is not in a live call;
- On a call;
- Ringing;
- Away: an agent who is not ready or in wrap-up;
- Offline: no device registered.

Each extension SHALL also say whether it has voicemail. The listing SHALL reflect a change within 3 seconds and SHALL never include another tenant's entries.

#### Scenario: Availability follows the extension's state
- **WHEN** extension 1002 is registered and idle, 1003 is on a call, 1004's agent is not ready, and 1005 has no registered device
- **THEN** they are listed Available, On a call, Away and Offline

#### Scenario: A change shows within 3 seconds
- **WHEN** an idle extension answers a call
- **THEN** within 3 seconds the listing shows it On a call

#### Scenario: Only the tenant's own entries
- **WHEN** two tenants each have an extension 1001 and one tenant's agent lists targets
- **THEN** only that tenant's 1001 is listed
