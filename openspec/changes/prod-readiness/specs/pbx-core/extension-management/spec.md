## MODIFIED Requirements

### Requirement: The registrar reports the browser's ICE servers

The system SHALL return the installation's configured STUN/TURN servers
with the SIP registrar, in the shape a browser's peer connection takes,
to a caller who may read the tenant's extensions. It SHALL return an
empty list when none is configured, and SHALL NOT invent a public STUN
server. When the installation configures a TURN shared secret, the
system SHALL return a credential computed for this request that expires
after the configured lifetime (12 hours by default), SHALL return its
expiry time with it, and SHALL NOT place the caller's email, name or
tenant name in the TURN username. When no shared secret is configured,
the static credential SHALL be returned with no expiry. The browser
phone SHALL obtain a fresh credential before placing or answering a call
when the one it holds expires within one hour.

#### Scenario: Configured TURN reaches the browser phone
- **WHEN** the installation has TURN URLs and a credential
- **THEN** the registrar response carries them and the browser phone passes them to its peer connection

#### Scenario: Unconfigured TURN changes nothing
- **WHEN** no TURN URL is configured
- **THEN** the ICE server list is empty and browser calling still works with host candidates on a normal NAT

#### Scenario: A time-limited credential carries its expiry
- **WHEN** the installation has a TURN shared secret and a signed-in user reads the registrar
- **THEN** the TURN entry carries a username and credential valid for the configured lifetime and the time they expire

#### Scenario: The TURN username reveals no personal data
- **WHEN** a time-limited TURN credential is issued
- **THEN** its username contains an expiry and an opaque identifier, and no email, name or tenant name

#### Scenario: An expired credential is refused by the relay
- **WHEN** a client presents a TURN credential after its expiry time
- **THEN** the relay refuses the allocation

#### Scenario: The browser phone refreshes a credential near expiry
- **WHEN** the browser phone is about to place or answer a call and its TURN credential expires within one hour
- **THEN** it reads the registrar again and uses the new credential for that call

#### Scenario: The relay never reaches internal addresses
- **WHEN** a client with a valid credential asks the relay to send to a private, loopback or link-local address
- **THEN** the relay refuses
