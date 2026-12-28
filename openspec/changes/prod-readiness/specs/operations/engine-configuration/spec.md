## Purpose

How a deployed installation configures its media engine: credentials that
are unique to the deployment and never committed, management interfaces
reachable only from inside, correct public addressing behind NAT, and a
security log the intrusion-prevention layer reads.

## ADDED Requirements

### Requirement: Engine credentials are unique per deployment and never committed

A deployed installation SHALL use, for the engine's REST interface, its
manager interface and its database role, credentials generated on the
host for that deployment and held in the environment's secrets
manager. No such credential SHALL be stored in the
repository, in an image, in CI configuration or in a CI log. A
deployment SHALL refuse to start the engine with any credential that
equals a development default. Credentials SHALL be rotatable by one
operator command.

#### Scenario: A first deployment generates its own credentials
- **WHEN** an installation is deployed to a host for the first time
- **THEN** the engine's REST, manager and database credentials are random values created for that deployment, held in the environment's secrets manager, and rendered only for the services that use them

#### Scenario: Two deployments never share a credential
- **WHEN** staging and production are each deployed
- **THEN** none of their engine credentials are equal

#### Scenario: A development default is refused
- **WHEN** a rendered engine configuration or the app's environment contains a development default password
- **THEN** the deployment stops before starting the engine and names the file

#### Scenario: Rotation replaces every engine credential
- **WHEN** the operator runs the rotation command
- **THEN** the engine, the database role and the app use the new values, the old values no longer authenticate, and the app is ready again

### Requirement: Engine management interfaces are reachable only from inside

The engine's manager interface, its REST interface and its HTTP server
SHALL accept connections only from the installation's internal network.
The only engine HTTP path reachable from outside SHALL be the browser
phone's WebSocket, through the reverse proxy.

#### Scenario: The manager interface is not reachable from outside
- **WHEN** a client outside the host connects to the manager or REST interface port
- **THEN** the connection is refused or times out

#### Scenario: The manager interface refuses another internal address
- **WHEN** a container outside the installation's internal network attempts a manager login with valid credentials
- **THEN** the login is refused

#### Scenario: Only the WebSocket path is proxied
- **WHEN** a client outside requests an engine REST path through the public origin
- **THEN** the request does not reach the engine

### Requirement: The engine advertises its public address behind NAT

A deployed engine SHALL advertise the host's public address in SIP
signalling and SDP for peers outside the internal and private ranges,
and its own internal address to peers inside them. Its media port range
SHALL equal the range the host publishes.

#### Scenario: A phone outside receives the public address
- **WHEN** a phone on the internet registers and places a call
- **THEN** the Contact, Via and SDP connection addresses the engine sends name the host's public address, and two-way audio flows

#### Scenario: Media ports match the published range
- **WHEN** the engine allocates media ports for a call
- **THEN** every port is inside the range the host publishes

### Requirement: The engine writes a security log for intrusion prevention

A deployed engine SHALL write its security events (failed
authentication, unknown endpoint, invalid transport, challenge failures)
to a dedicated log that the host's intrusion-prevention layer reads. The
engine SHALL NOT disclose its software version in SIP or HTTP headers.

#### Scenario: A failed registration is logged for the ban layer
- **WHEN** a client sends a REGISTER with a wrong password
- **THEN** a security event with the client's address appears in the security log

#### Scenario: Repeated failures from one address are banned
- **WHEN** one address fails SIP authentication repeatedly within the scenario's window
- **THEN** the intrusion-prevention layer bans that address at the host firewall

#### Scenario: The engine's version is not disclosed
- **WHEN** an outside client sends an OPTIONS request
- **THEN** no response header names the engine's software or version
