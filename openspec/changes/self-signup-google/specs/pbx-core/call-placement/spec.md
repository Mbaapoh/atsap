## ADDED Requirements

### Requirement: An unapproved trial reaches no paid or international destination

Until a platform administrator approves its outbound calling, a trial
tenant SHALL be refused, before any channel is reserved or the engine is
touched:

- a trunk-bound call whose destination is international (D-82's form);
- a trunk-bound call whose matched route has a non-zero cost per minute
  (D-85's rating).

Its administrators SHALL also be refused the creation of a carrier
trunk. Internal calls and emergency calls SHALL never be refused by this
rule. After approval, the tenant's outbound policy and each extension's
outbound class SHALL apply as for any tenant.

#### Scenario: An international call from an unapproved trial is refused
- **WHEN** an extension of an unapproved trial dials `+447700900123`
- **THEN** the call is refused with "Outbound calls need approval during your trial" before any channel is reserved

#### Scenario: A paid national route is refused
- **WHEN** an extension of an unapproved trial dials a national number whose route costs more than zero
- **THEN** the call is refused with the same message

#### Scenario: Internal and emergency calls still work
- **WHEN** an extension of an unapproved trial dials another extension of its tenant, or an emergency number
- **THEN** the call is placed

#### Scenario: A trial cannot add a carrier trunk
- **WHEN** the administrator of an unapproved trial creates a trunk
- **THEN** the request is refused with "Carrier trunks need approval during your trial"

#### Scenario: Approval opens the outbound policy
- **WHEN** outbound calling is approved and an extension of class INTERNATIONAL dials `+447700900123`
- **THEN** the call is screened by the tenant's outbound policy and class only, as for any tenant
