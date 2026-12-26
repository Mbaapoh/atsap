## Purpose

Guarantees that configuration a customer makes in the interface is the
configuration the media engine is running: applied atomically, live
immediately, reversible immediately, and never leaking the engine's own
vocabulary to anyone who calls the API.

## Requirements

### Requirement: Configuration takes effect without an apply step
The system SHALL make a newly created extension usable by a registering
device as soon as the creating operation reports success. No further caller
action, no scheduled job, no restart, and no reload of the media engine SHALL
be required.

#### Scenario: A device registers immediately after creation
- **WHEN** an extension is created and a device presents its generated
  credential
- **THEN** the registration succeeds, with no intervening apply, publish or
  reload action of any kind

#### Scenario: Deletion takes effect immediately
- **WHEN** an extension is deleted
- **THEN** a device presenting its former credential can no longer register,
  with no intervening apply or reload action

### Requirement: Configuration and its projection succeed or fail together
The system SHALL apply the stored configuration record and the engine-facing
state as a single atomic unit. Neither SHALL be observable without the other.

#### Scenario: Engine projection fails
- **WHEN** the engine-facing write fails during extension creation
- **THEN** the extension does not exist, is absent from any listing, and the
  caller receives a failure

#### Scenario: Configuration write fails
- **WHEN** the configuration record write fails during extension creation
- **THEN** no engine-facing state for that extension exists, and no device can
  register against it

### Requirement: Credentials are never stored in a recoverable form

The system SHALL store extension credentials only in a form that cannot be read back as the original secret, including in the state made available to the media engine.

Carrier trunk secrets are the deliberate exception (LLD-03 §7.4): outbound registration requires the engine to authenticate *as us* to the carrier, and there is no arrangement in which it presents a one-way hash. The trunk secret SHALL rest in the engine-facing auth state readable by the engine identity, and SHALL appear nowhere else — never in an API response after creation, never in a log or audit row, and never in the domain table, which holds a reference only. The engine identity's read access stays confined to engine-facing state: it may gain an engine-facing table a feature requires, and never gains a tenant data table.

#### Scenario: Stored state contains no plaintext secret

- **WHEN** an extension has been created
- **THEN** no stored record — configuration or engine-facing — contains the generated secret in recoverable form

#### Scenario: Authentication still works against the stored form

- **WHEN** a device authenticates using the correct generated secret
- **THEN** registration succeeds

#### Scenario: A wrong secret is refused

- **WHEN** a device authenticates using an incorrect secret
- **THEN** registration is refused

#### Scenario: A trunk secret is engine-readable and nowhere else

- **WHEN** a trunk has been created with a carrier secret
- **THEN** the engine-facing auth state holds a form the engine can present
- **AND** no API response, log record or audit row contains the secret
- **AND** the trunk's configuration row contains a reference, not the secret

#### Scenario: The engine still cannot read tenant data

- **WHEN** the media engine's database identity attempts to read configuration, identity or call records
- **THEN** the attempt fails, exactly as before this change

### Requirement: The media engine's identifiers never reach a caller
The system SHALL NOT expose any identifier, name or object belonging to the
media engine through any API response, listed field, or error message. A
caller SHALL see only the extension number, display name and state that the
platform defines.

#### Scenario: API responses carry no engine identifiers
- **WHEN** a caller creates, reads or lists extensions
- **THEN** no field of any response contains an engine object identifier, an
  engine endpoint name, or an engine routing context

#### Scenario: Errors carry no engine identifiers
- **WHEN** an extension operation fails for any reason
- **THEN** the error returned to the caller contains no engine identifier or
  engine-specific terminology

### Requirement: Engine-facing identifiers are unique across all tenants
The system SHALL ensure that the identifier used for an extension in
engine-facing state is unique across every tenant, so that identically
numbered extensions in different tenants never collide or resolve to one
another.

#### Scenario: Identical numbers in two tenants remain separate
- **WHEN** two tenants each have an extension numbered 1000 and a device
  registers to one of them
- **THEN** only that tenant's extension becomes registered, and the other
  tenant's extension is unaffected

### Requirement: The media engine's data access is confined to what it reads
The system SHALL grant the media engine read access only to the engine-facing
state it requires, and SHALL grant it no access to configuration records,
identity records, call records or any other tenant data.

#### Scenario: The engine cannot read tenant data
- **WHEN** the media engine's database identity attempts to read configuration,
  identity or call records
- **THEN** the attempt fails

#### Scenario: The engine can read what it needs
- **WHEN** the media engine's database identity reads the engine-facing state
- **THEN** the read succeeds

### Requirement: Divergence between configuration and engine state is detectable and repairable
The system SHALL provide an operator-invoked means to compare engine-facing
state against the configuration records and report any divergence, and to
repair it by making the engine-facing state match the configuration. The
configuration records SHALL be treated as the sole source of truth; for a
trunk they include the carrier addresses last resolved for its host, so the
comparison and the repair SHALL NOT resolve names themselves. Repair SHALL
NOT run automatically on a schedule.

#### Scenario: Divergence is reported
- **WHEN** engine-facing state is altered outside the platform and the
  comparison is invoked
- **THEN** the divergence is reported, identifying what differs

#### Scenario: Repair restores agreement
- **WHEN** the operator invokes repair after a divergence is reported
- **THEN** the engine-facing state is made to match the configuration records,
  and a subsequent comparison reports no divergence

#### Scenario: A trunk's recognised addresses are compared with its recorded addresses
- **WHEN** a trunk's engine-facing recognition holds a host name, or
  addresses other than those recorded for the trunk
- **THEN** the comparison reports the divergence
- **AND** repair restores the recorded addresses, without a name lookup

#### Scenario: No silent automatic repair
- **WHEN** a divergence exists and no operator invokes repair
- **THEN** the divergence persists and remains reportable, rather than being
  corrected without record

### Requirement: A WEBRTC extension is projected for browser media

The system SHALL project an extension whose device type is `WEBRTC` as a
browser endpoint: on the installation's configured WebRTC transport, with
DTLS-encrypted media, ICE, AVPF and RTCP multiplexing, and the narrow-band codecs. It SHALL
also bound how long a call may stay up with no media from the browser: the
endpoint holds a media timeout (and a longer one while the call is on
hold) after which the engine ends the call and releases the far end. It
SHALL also fix the endpoint's DTMF mode to RFC 4733, so a digit pressed in
the browser reaches the engine as telephone-event media. An extension whose device type is `SIP`
SHALL keep its existing transport and media projection. The engine-facing
identifier of either remains derived from the extension and never appears
in a public response.

#### Scenario: A WEBRTC extension uses the WebRTC transport

- **WHEN** a WEBRTC extension is created or updated and projected
- **THEN** its engine endpoint uses the configured WebRTC transport, not the SIP transport

#### Scenario: Browser media is encrypted

- **WHEN** a WEBRTC extension is projected
- **THEN** its endpoint enables DTLS media encryption, ICE, AVPF and RTCP multiplexing, and allows the narrow-band codecs

#### Scenario: A SIP extension is unchanged

- **WHEN** a SIP extension is projected
- **THEN** its endpoint uses the configured SIP transport and does not enable browser media settings, a media timeout or a DTMF mode

#### Scenario: The transport is configuration, not a guess

- **WHEN** the WebRTC transport is not defined in the engine configuration
- **THEN** the projection still names the configured transport; startup/reconcile reports the divergence rather than silently falling back to the SIP transport

#### Scenario: A browser that vanishes mid-call releases the far end

- **WHEN** a WEBRTC extension is in a call and its browser stops sending media without ending the call (a crash, a lost network or a killed tab)
- **THEN** the engine ends the call within the endpoint's media timeout and the far end is released

#### Scenario: A stale media timeout is repaired

- **WHEN** a WEBRTC endpoint row lacks the media timeout the projection expects
- **THEN** reconcile reports it as drift and repairs it

#### Scenario: A WEBRTC endpoint uses RFC 4733 DTMF

- **WHEN** a WEBRTC extension is projected
- **THEN** its endpoint's DTMF mode is RFC 4733

#### Scenario: A stale DTMF mode is repaired

- **WHEN** a WEBRTC endpoint row holds a different DTMF mode from the projection
- **THEN** reconcile reports it as drift and repairs it
