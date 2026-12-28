## Purpose

What a deployed host exposes to the internet and how it is defended:
only documented ingress, encryption on every public protocol, a
firewall that also covers container ports, bans for abusive sources,
rate limits, an external scan as a gate, and staging defended exactly
as production is.

## ADDED Requirements

### Requirement: A host publishes only the documented ingress points

A deployed host SHALL accept connections from the internet only on the
documented list: HTTPS (and HTTP for certificate issuance and redirect
only), SSH, SIP over TLS, the media range, and the TURN ports; and SIP
without TLS only from its allow-list. Databases, the message bus, the
engine's management interfaces, the app's internal listener, metrics and
the monitoring stack SHALL NOT be reachable from the internet. The rule
SHALL hold for ports published by containers as well as host services.

#### Scenario: An external scan finds only documented ports
- **WHEN** the external scan runs against a host
- **THEN** every open TCP or UDP port is in that environment's documented list, and the scan fails on any other

#### Scenario: A container port outside the list is not reachable
- **WHEN** a container publishes a port that is not in the documented list
- **THEN** the host firewall drops traffic to it from the internet

#### Scenario: Plain SIP is refused from an address not on the allow-list
- **WHEN** an address that is not on the allow-list sends SIP without TLS
- **THEN** the packets are dropped and no response is sent

### Requirement: Every public protocol is encrypted

The console, the API and the browser phone's signalling SHALL be served
only over HTTPS and WSS, with HTTP redirected to HTTPS. Desk-phone
signalling SHALL use TLS and its media SRTP. Browser media SHALL use
DTLS-SRTP. TURN SHALL be offered over TLS as well. Every TLS endpoint
SHALL refuse protocol versions below TLS 1.2 and weak or anonymous
ciphers, and SHALL present a publicly trusted certificate for the
installation's name.

#### Scenario: Old TLS is refused
- **WHEN** a client offers only TLS 1.0 or 1.1 to the HTTPS, SIP-TLS or TURN-TLS port
- **THEN** the handshake fails

#### Scenario: Desk-phone media is encrypted
- **WHEN** a desk phone registered over TLS places a call
- **THEN** the media is SRTP and no RTP payload is sent in clear

#### Scenario: HTTP is redirected
- **WHEN** a browser requests the console over HTTP
- **THEN** it is redirected to HTTPS and the response sets strict transport security

### Requirement: Abusive sources are banned at the host firewall

A deployed host SHALL detect and ban, at its firewall and for container
ports too, sources that repeatedly fail SSH authentication, SIP
authentication, or console sign-in, or that probe known web
vulnerabilities. Bans SHALL expire. The operator's own address SHALL be
exempt so the host stays manageable.

#### Scenario: Repeated failed console sign-ins ban the source
- **WHEN** one address fails console sign-in ten times within five minutes
- **THEN** that address is banned for four hours at the host firewall, including for container ports

#### Scenario: A ban expires
- **WHEN** a ban's duration has passed
- **THEN** the address can connect again

#### Scenario: The operator is never banned
- **WHEN** the operator's own address triggers a ban scenario
- **THEN** no ban is applied to it

### Requirement: Sign-in and signalling are rate-limited per source

The public origin SHALL limit the rate of sign-in requests per source
address, and the host SHALL limit the rate of new SIP packets per source
address, so a single source cannot exhaust either.

#### Scenario: A burst of sign-in requests is slowed
- **WHEN** one address sends sign-in requests faster than the configured rate
- **THEN** the excess requests are refused with a too-many-requests response, and other addresses are unaffected

#### Scenario: A SIP flood from one address is dropped
- **WHEN** one address sends new SIP packets faster than the configured rate
- **THEN** the excess packets are dropped at the firewall

### Requirement: Hosts are hardened and the hardening is checked

A deployed host SHALL allow SSH by key only, run automatic security
updates without automatic reboots, run the deploy account without
administrator rights, and keep secrets readable only by the accounts
that use them. A host audit SHALL check these rules daily and in every
release, and report any miss.

#### Scenario: Password SSH is refused
- **WHEN** a client attempts SSH password authentication
- **THEN** it is refused

#### Scenario: The audit reports a miss
- **WHEN** any hardening rule is not in effect on a host
- **THEN** the daily audit fails, names the rule, and an alert is raised

### Requirement: Staging is defended exactly as production

The staging host SHALL apply the same firewall rules, ban scenarios,
rate limits, TLS settings, hardening and scan as production, differing
only in its allow-lists, names and data. A security finding SHALL be
found on staging before a release reaches production.

#### Scenario: The scan gates promotion
- **WHEN** a release is promoted to production and the latest external scan of staging failed
- **THEN** the promotion stops before the production deploy

#### Scenario: Both hosts pass the same audit
- **WHEN** the host audit runs on staging and on production
- **THEN** the same checks run on both and both pass
