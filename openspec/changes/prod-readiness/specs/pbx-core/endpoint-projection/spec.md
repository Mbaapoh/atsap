## ADDED Requirements

### Requirement: SIP phones follow the installation's phone transport and media encryption

The system SHALL project an extension whose device type is `SIP` on the
installation's configured phone transport, and with the installation's
configured phone media encryption: none, or SRTP with keys exchanged in
the signalling. SRTP with signalled keys SHALL be accepted only with a
TLS phone transport; startup SHALL refuse the other combination. When
SRTP is configured, a call offer without SRTP SHALL be refused rather
than falling back to clear media. Reconcile SHALL report and repair a
SIP endpoint whose media encryption differs from the configuration.
WEBRTC extensions SHALL keep their browser media projection.

#### Scenario: A SIP extension uses TLS and SRTP when configured
- **WHEN** the installation's phone transport is TLS with SRTP and a SIP extension is created
- **THEN** its engine endpoint uses the TLS transport and requires SRTP media

#### Scenario: A clear-media offer is refused when SRTP is required
- **WHEN** a phone on a SIP extension that requires SRTP offers a call without SRTP
- **THEN** the call is refused and no clear media flows

#### Scenario: Signalled SRTP keys over a clear transport are refused at startup
- **WHEN** the installation configures SRTP with signalled keys on a non-TLS phone transport
- **THEN** startup fails with a message naming both settings

#### Scenario: A stale media encryption is repaired
- **WHEN** a SIP endpoint row holds a media encryption different from the configuration
- **THEN** reconcile reports it as drift and repairs it

#### Scenario: The default installation is unchanged
- **WHEN** the installation configures neither a phone media encryption nor a separate trunk transport
- **THEN** SIP extensions and trunks are projected exactly as before

### Requirement: Carrier trunks follow the installation's trunk transport

The system SHALL project carrier trunk and carrier-ingress endpoints on
the installation's configured trunk transport, which defaults to the
phone transport, so phones can use TLS while carriers stay on the
transport they support.

#### Scenario: Trunks keep UDP while phones use TLS
- **WHEN** the phone transport is TLS and the trunk transport is UDP
- **THEN** a trunk's engine endpoint uses the UDP transport and a SIP extension's uses TLS

#### Scenario: A trunk on the wrong transport is repaired
- **WHEN** a trunk endpoint row names a transport other than the trunk transport
- **THEN** reconcile reports it as drift and repairs it
