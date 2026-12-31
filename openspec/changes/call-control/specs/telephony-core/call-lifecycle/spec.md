## MODIFIED Requirements

### Requirement: Per-participant, per-second usage while connected

While a Participant is live (Connected, OnHold or Transferring), the system SHALL record exactly one usage entry per elapsed second for that participant, with no duplicate and no missing second, until the participant disconnects. Holding, resuming, transferring or consulting SHALL NOT restart or split a participant's usage: a participant that stays on the call through any of them SHALL have one unbroken run of entries from its answer to its leave.

#### Scenario: Continuous ticking with no duplication
- **WHEN** a participant remains Connected for a period of several seconds
- **THEN** exactly one usage entry exists for that participant for each elapsed second in that period, and no second has more than one entry

#### Scenario: Time on hold is counted
- **WHEN** a participant is Connected for 20 seconds, OnHold for 30 seconds, then Connected for 10 seconds before leaving
- **THEN** that participant has exactly 60 usage entries, one per second, with no gap

#### Scenario: A transferee's usage is unbroken across a transfer
- **WHEN** caller A talks to B, is blind-transferred, waits while the target rings, and then talks to C until hanging up
- **THEN** A has one usage entry for every second from its answer to its hang-up, B has entries only until the transfer, and C has entries only from its answer

### Requirement: Call ends when the last connected participant leaves

A standard call SHALL move to Terminating once all three of these hold:
- at most one of its participants is live (Connected, OnHold or Transferring);
- no open call-control operation is waiting on a leg (a transfer target, a recall, a consultation target or a party being added);
- the one remaining live participant, if any, is neither OnHold nor Transferring, and is not connected to an in-platform application.

It SHALL then release every remaining participant's leg on the engine, and SHALL move to Terminated once teardown completes. An emergency call SHALL be ended only by a party hanging up, never by a call-control timer or fallback. A Terminated call's record SHALL become immutable: its final state, timestamps and billable durations SHALL NOT change afterward.

#### Scenario: Either party hangs up

- **WHEN** one of the two connected participants disconnects while the other has already left or disconnects at the same time
- **THEN** the Call moves to Terminating and then Terminated, and its record is thereafter immutable

#### Scenario: One party hanging up releases the other

- **WHEN** one of the two connected participants of an Active call disconnects, the other is still connected, and no operation is open
- **THEN** the Call ends, the other participant's leg is released on the engine, their usage stops at that moment, and neither party is left connected to no one

#### Scenario: A held party keeps the call alive

- **WHEN** B holds A and then hangs up
- **THEN** the call does not end while A is on hold and the holder is being recalled

#### Scenario: A transferee waiting for a target keeps the call alive

- **WHEN** the transferor has left a blind transfer and the target is still ringing
- **THEN** the call does not end, and it ends only if the transferee hangs up or the transfer fails

#### Scenario: An emergency call is not ended by a call-control timer

- **WHEN** a held emergency call's recall and fallback are exhausted
- **THEN** the call is still in progress until a party hangs up
