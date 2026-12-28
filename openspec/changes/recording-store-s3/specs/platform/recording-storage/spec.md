## ADDED Requirements

### Requirement: An installation may keep recordings in an S3-compatible bucket

The system SHALL let the installation operator configure an
S3-compatible bucket (endpoint, region, bucket, optional prefix,
path-style addressing, credentials, optional server-side encryption) as
the default backend. Recordings SHALL be encrypted by the platform before
they are written there, with or without the provider's own server-side
encryption. Recordings written to the previous default SHALL stay
playable. A browser SHALL never be given a link to the bucket.

#### Scenario: An installation configured for S3 stores in its bucket
- **WHEN** the operator configures an S3-compatible endpoint, bucket and credentials as the default, restarts, and a message is stored
- **THEN** the message is kept, encrypted, in that bucket under the tenant's prefix, and plays in the console

#### Scenario: A stored voicemail is unreadable in the bucket
- **WHEN** a message is stored in an S3-compatible bucket, with or without the provider's server-side encryption, and the object is downloaded directly from the bucket
- **THEN** the object is not audio, and the platform still plays the message in the console

#### Scenario: Moving the installation default keeps earlier recordings playable
- **WHEN** an installation that stored messages on the local volume changes its default to an S3-compatible bucket
- **THEN** new messages go to the bucket and the earlier messages still play from the local volume

#### Scenario: The browser plays a bucket-stored message through the platform
- **WHEN** the owner presses Play on a message stored in an S3-compatible bucket
- **THEN** the audio is fetched from a link on the platform's address that expires within 5 minutes, and no response names the bucket, its endpoint or the object key

### Requirement: A tenant may bring its own S3-compatible bucket

The system SHALL let a tenant administrator, or a platform administrator
acting for the tenant, connect the tenant's own S3-compatible storage
(endpoint, region, bucket, optional prefix, path-style addressing, access
key and secret, optional server-side encryption). The connection SHALL be
saved only after a test write, read and delete succeed. The secret SHALL
be stored wrapped by the platform key, SHALL be re-wrapped by `rewrap`
when that key is rotated, and SHALL never be returned or logged.
Switching to another bucket or back to platform storage SHALL keep
earlier recordings playable from where they were written. Recordings of
a tenant whose bucket is unreachable SHALL never be written anywhere
else. Every change SHALL be audited with the secret redacted.

#### Scenario: An administrator connects their bucket
- **WHEN** a tenant administrator enters a reachable endpoint, bucket, region and credentials and saves
- **THEN** the test write, read and delete succeed, the connection is saved and audited, and the next message is stored, encrypted, in that bucket

#### Scenario: Wrong credentials are refused before saving
- **WHEN** the administrator saves a connection whose secret is wrong
- **THEN** the save is refused with "The storage service refused these credentials", nothing is saved, and new recordings keep going to the current storage

#### Scenario: The secret is never shown again
- **WHEN** the administrator reads the storage settings after saving a connection
- **THEN** the response shows the endpoint, bucket, region, prefix and that a secret is set, and contains neither the secret nor anything derived from it

#### Scenario: Switching storage keeps earlier recordings playable
- **WHEN** a tenant that stored messages in its bucket switches to another bucket or back to platform storage
- **THEN** new messages go to the new storage, earlier messages still play from where they were written, and a storage that still holds recordings cannot be removed

#### Scenario: Only an administrator configures storage
- **WHEN** a supervisor or agent reads or changes the tenant's storage settings
- **THEN** the request is refused as not permitted

#### Scenario: An unreachable tenant bucket never moves recordings elsewhere
- **WHEN** the tenant's own bucket is unreachable while a caller leaves a message
- **THEN** the recording is kept in the engine spool and retried, the tenant administrator is alerted, and it is never written to platform storage

#### Scenario: Rewrap also re-wraps bucket secrets
- **WHEN** the operator rotates the platform key and runs `rewrap` on an installation where a tenant has connected its own bucket
- **THEN** the bucket secret is wrapped by the new key id and audited with the secret redacted, the bucket still works after a restart without the old key, and the application refuses to start without the old key while any bucket secret still uses it

### Requirement: Tenant storage endpoints are restricted to public addresses

The system SHALL accept a tenant storage endpoint only over HTTPS and
only when every address its name resolves to is a public address. When
the installation sets `ATSAPBX_STORAGE_ALLOW_PRIVATE_ENDPOINTS=true`,
the system SHALL additionally accept RFC 1918 addresses, IPv6 unique
local addresses (`fc00::/7`) and shared CGNAT addresses
(`100.64.0.0/10`), and nothing else: loopback, link-local (including
`169.254.169.254`), cloud metadata, unspecified, multicast and other
non-global addresses SHALL always be refused. The check SHALL be applied
at connect time to every resolved address, and only checked addresses
SHALL be dialled. Storage connections SHALL ignore the proxy settings
of the environment and SHALL refuse redirects.

#### Scenario: An endpoint on an internal address is refused
- **WHEN** an administrator, on an installation that does not allow private endpoints, enters an endpoint that resolves to `127.0.0.1`, `::1`, `169.254.169.254`, `fe80::1`, `0.0.0.0`, `224.0.0.1`, `10.0.0.5`, `fd12:3456::5`, `100.64.1.1` or `::ffff:127.0.0.1`
- **THEN** the save is refused with "Use a public HTTPS storage endpoint" and no connection is attempted

#### Scenario: A plain HTTP endpoint is refused
- **WHEN** an administrator enters an endpoint that starts with `http://`
- **THEN** the save is refused with "Use a public HTTPS storage endpoint" and no connection is attempted

#### Scenario: Allowing private endpoints opens only private ranges
- **WHEN** the installation allows private endpoints and an administrator enters endpoints resolving to `10.0.0.5`, `172.16.4.4`, `192.168.1.10`, `fd12:3456::5` and `100.64.1.1`, then endpoints resolving to `127.0.0.1`, `::1`, `169.254.169.254`, `fe80::1`, `0.0.0.0`, `::` and `239.1.1.1`
- **THEN** the first five may be tested and saved, and every one of the others is refused with "Use a public HTTPS storage endpoint"

#### Scenario: A cloud metadata address is refused even when private endpoints are allowed
- **WHEN** the installation allows private endpoints and an administrator enters an endpoint resolving to `fd00:ec2::254` or `100.100.100.200`
- **THEN** the save is refused with "Use a public HTTPS storage endpoint" and no connection is attempted

#### Scenario: A name that resolves to any internal address is refused
- **WHEN** an administrator enters an endpoint whose name resolves to one public and one loopback address
- **THEN** the save is refused with "Use a public HTTPS storage endpoint"

#### Scenario: A name that later resolves to an internal address is refused at connect time
- **WHEN** a saved tenant endpoint's name starts resolving to `169.254.169.254` or `127.0.0.1` after it was saved, and a recording is to be stored
- **THEN** no connection is made to that address, the hand-off keeps the recording in the spool and retries, and the tenant administrator is alerted with "The storage endpoint now resolves to an address that is not allowed"

#### Scenario: Proxy settings do not apply to storage connections
- **WHEN** the application runs with `HTTP_PROXY`, `HTTPS_PROXY` or `NO_PROXY` set and connects to a storage endpoint
- **THEN** the connection goes directly to the checked endpoint address and never through the proxy

#### Scenario: A redirect from the storage endpoint is refused
- **WHEN** a storage endpoint answers any request with a redirect
- **THEN** the redirect is not followed, nothing is sent to the redirect target, and a test or save is refused with "The storage endpoint redirected; use its final address"
