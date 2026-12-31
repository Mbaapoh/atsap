## ADDED Requirements

### Requirement: An external number reached by transfer or by adding a party is screened like a placed call

When a transfer, consultation or added party resolves to an external number, the system SHALL screen it exactly as if the internal party whose place it takes had dialled it. That party is the transferor, or the party adding someone. The checks SHALL run in placement's order:
1. the emergency set first;
2. the trial rule;
3. that party's outbound class;
4. the fraud guard (blocked prefixes, suspension, spend caps, anomaly);
5. a channel on a trunk with room.

A refusal SHALL leave the call exactly as it was. An emergency number SHALL bypass every commercial check. The called party SHALL be presented only the identity that party's own outbound call presents, never the number of the party being transferred.

#### Scenario: A transfer to a number outside the transferor's class
- **WHEN** an extension whose class allows national calls transfers an inbound caller to an international number
- **THEN** it is refused with "You can't transfer to that number.", no trunk channel is reserved, and the caller is still talking to the extension

#### Scenario: A transfer while outbound calling is suspended
- **WHEN** the tenant's outbound calling is suspended by the fraud guard and a party transfers to an external number
- **THEN** it is refused with "You can't transfer to that number.", and the call is unchanged

#### Scenario: An unapproved trial cannot transfer to a paid destination
- **WHEN** a party of an unapproved trial tenant transfers to an international number
- **THEN** it is refused, and the call is unchanged

#### Scenario: A transfer to an emergency number is never refused
- **WHEN** a party transfers a caller to the tenant's emergency number while the tenant is suspended for spend and at its channel limit
- **THEN** the emergency number is rung for the caller

#### Scenario: No trunk channel is free
- **WHEN** every trunk on the routes for the number is at its channel limit
- **THEN** the transfer is refused with "No line is free right now.", and the call is unchanged

#### Scenario: The transferred caller's number is not presented
- **WHEN** a party transfers an inbound carrier caller to an external number
- **THEN** the external party is presented the identity the transferring party's own outbound call presents, and not the carrier caller's number

### Requirement: An external transfer leg is rated and released on its own

The system SHALL rate an answered external leg created by a transfer, consultation or addition from that leg's answer to that leg's leave, at the selected route's cost per minute, into the tenant's spend ledger. It SHALL release that leg's trunk channel when the leg leaves, even while the call continues. An unanswered leg SHALL accrue no spend.

#### Scenario: Only the external leg's time is rated
- **WHEN** an inbound caller talks to an extension for 2 minutes and is then transferred to an external number that talks for 3 minutes
- **THEN** 3 minutes are rated at the route's cost, and the inbound caller's time is not rated

#### Scenario: A cancelled external consultation frees its trunk channel
- **WHEN** a consultation with an external number is cancelled while the original call continues
- **THEN** that trunk channel is free for another call at once
