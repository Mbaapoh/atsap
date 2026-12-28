# Design: recording store on S3

Context: `openspec/changes/pbx-voicemail/design.md` D11 (the
`RecordingStore` and `Backend` ports, `store_ref`, the archtest rule),
D12 (the hand-off and data residency), D13 (envelope encryption, the
keyring and `rewrap`), D14 (playback) and D15 (this split), and its
"Industry comparison and competitive advantage", which this change
shares and does not repeat. Also LLD-09 §2, §4.5, §4.7, D-01, D-05,
D-35, D-100, D-101 and D-106 (VQ-2, VQ-12, VQ-13, VQ-15). Read those
first. This file records only what this change adds.

## D1. Scope and order

This change starts after `pbx-voicemail` slice 2 is in `develop` (the
port, the contract suite, the envelope, the keyring and `rewrap`) and
after the owner approves the dependency and the image (task 0.2). It
changes no port: an adapter, a resolver entry, a table and an RPC
service are added. Slice 1 is the adapter and the installation default;
slice 2 is bring your own bucket.

## D2. The `s3` adapter

| | |
|---|---|
| Package | `recordingstore/s3`, implementing `recordingstore.Backend` |
| Config | endpoint, region, bucket, optional prefix, path-style on/off, access key and secret, server-side encryption `none`, `sse-s3` or `sse-kms` with a key id **on top of** the platform's own encryption |
| Put | streaming multipart upload; aborted on any error, so an incomplete upload never becomes an object |
| Get, Stat | ranged `GET` (whole envelope chunks, `pbx-voicemail` D13), `HEAD` |
| Delete | `404` is success |
| List | by prefix, for the orphan sweep only |
| Errors | network, timeout, 5xx → `ErrUnavailable`; 401, 403, missing bucket, wrong region, a redirect → `ErrRefused` with a reason from the D4 refusal texts |
| HTTP | the guarded transport of D3, for every client: platform default and tenant stores alike |

It passes `recordingstoretest.RunBackendContract` (`pbx-voicemail` task
2.0c) unchanged, on MinIO in the integration tier.

**Installation default.** `ATSAPBX_RECORDING_STORE=s3` with
`ATSAPBX_RECORDING_S3_ENDPOINT`, `_REGION`, `_BUCKET`, `_PREFIX`,
`_PATH_STYLE`, `_ACCESS_KEY`, `_SECRET_KEY`, `_SSE`, `_SSE_KMS_KEY_ID`.
The start-up probe of `pbx-voicemail` D11 runs against it; a failure
stops start-up naming the backend and the reason, never the secret. New
writes get `store_ref = platform:s3`. When an installation moves its
default from `local` to `s3`, the local directory stays mounted and
readable so `platform:local` recordings still play. The operator's own
endpoint is trusted configuration: the D3 address rules apply to
**tenant** endpoints only (an installation's MinIO on the compose
network is private by design), but the no-proxy, no-redirect transport
applies to both.

**Playback.** Unchanged from `pbx-voicemail` D5 and D14: the browser
gets the platform's own `/media/rec/<token>` link, the API decrypts
while streaming, and a bucket's presigned URL is never used (it would
serve ciphertext and name the bucket).

## D3. Storage endpoint rules and the guarded transport (SSRF)

All in `recordingstore/netguard`, pure where possible, standard library
only (`net/netip`, `net`, `net/http`).

**Address classes** (each IP normalised first: an IPv4-mapped or
IPv4-compatible IPv6 address is classified as its IPv4 address):

| Class | Ranges | Default | With `ATSAPBX_STORAGE_ALLOW_PRIVATE_ENDPOINTS=true` |
|---|---|---|---|
| Public | globally routable unicast | allowed | allowed |
| Private | RFC 1918 (`10.0.0.0/8`, `172.16.0.0/12`, `192.168.0.0/16`), IPv6 ULA `fc00::/7`, CGNAT `100.64.0.0/10` | refused | **allowed** (the only thing the flag opens) |
| Loopback | `127.0.0.0/8`, `::1` | refused | refused |
| Link-local | `169.254.0.0/16` (including `169.254.169.254`), `fe80::/10` | refused | refused |
| Metadata | `169.254.169.254`, `169.254.170.2`, `fd00:ec2::254` (inside ULA), `100.100.100.200` (inside CGNAT) | refused | **refused**: checked before the private allowance |
| Unspecified | `0.0.0.0/8`, `::` | refused | refused |
| Multicast, broadcast | `224.0.0.0/4`, `ff00::/8`, `255.255.255.255` | refused | refused |
| Other non-global special-purpose | the rest of the IANA IPv4 and IPv6 special-purpose registries (for example `192.0.0.0/24`, `198.18.0.0/15`, `240.0.0.0/4`, documentation ranges, `64:ff9b::/96`, `2001:db8::/32`) | refused | refused |

The classifier is default-deny: an address is allowed only when it is
public, or private with the flag on.

**Validation** (`recordingstore/domain`, at Test and Set): the URL is
`https://`, has no user info, query or fragment; the host is a DNS name
or an IP literal; the name is resolved and **every** returned address
must be allowed, otherwise "Use a public HTTPS storage endpoint" and no
connection is attempted. Bucket names follow the S3 naming rules; the
prefix is optional, at most 256 characters of `[A-Za-z0-9/_-]`, no
`..`.

**Connect time (DNS rebinding).** A tenant store's `http.Transport`
uses `netguard.Dialer.DialContext`: it resolves the host itself, checks
**every** resolved address against the classifier and refuses the
connection if any is not allowed, then dials only those checked IPs
(never the name again, so a second resolution cannot swap the
address). A `net.Dialer.Control` hook re-checks the socket's actual
remote address as a second line. A refusal at connect time is
`ErrRefused` "The storage endpoint now resolves to an address that is
not allowed", raises the D12 alert and is retried on the 30-minute
schedule like any refusal.

**Transport.** Every S3 client (default and tenant) gets:

- `Proxy: nil`: `HTTP_PROXY`, `HTTPS_PROXY` and `NO_PROXY` are ignored,
  so an environment proxy can neither see the traffic nor relay it to an
  internal address;
- a `RoundTripper` wrapper that turns any `3xx` response into
  `ErrRefused` "The storage endpoint redirected; use its final address",
  whatever the client library's own redirect policy is, so a redirect
  can never carry a request (or its signature) elsewhere;
- TLS 1.2 or later with the system roots; connect, TLS-handshake and
  response-header timeouts; no HTTP/2 cleartext.

The vetting task (0.2) also confirms that `minio-go` v7 accepts a
custom `Transport` and does not bypass it.

## D4. Bring your own bucket

- **Migration 0039** `tenant_recording_stores (tenant_id, id, label,
  endpoint, region, bucket, prefix, path_style, access_key_id,
  secret_wrapped BYTEA, secret_kek_id, sse_mode, sse_kms_key_id, status
  ('active'|'retired'), validated_at, last_error_at, last_error,
  created_at, retired_at)`; one `active` row per tenant (partial unique
  index); RLS, FORCE RLS, grants; the engine role gets nothing. The
  secret is `AES-256-GCM(KEK, secret, AAD = "atsapbx-store-secret-v1" |
  tenant_id | store id)` through the `pbx-voicemail` keyring. D-101
  functions (flag-gated, ids only): `storage_secrets_wrapped_by(kek_id,
  limit)` and `storage_secret_kek_ids_in_use()` for `rewrap` (D5), and
  `tenant_recording_stores_due(limit)` for the health probe.
- **Resolver.** Writes go to the tenant's `active` store (`store_ref =
  tenant:<store id>`), else the installation default; reads and deletes
  always use the row's `store_ref`. A switch retires the previous store;
  its recordings still play. Data residency (`pbx-voicemail` D12): a
  down tenant store keeps recordings in the spool and never writes them
  to platform storage.
- **API** (new `api/proto/atsapbx/v1/storage.proto`,
  `RecordingStorageService`, handlers in `recordingstore/rpc`):
  `GetRecordingStorage` (the platform default kind, the tenant's active
  and retired stores with `secret_set` and the last four characters of
  the access key id, never the secret), `TestRecordingStorage` (the
  given settings, without saving), `SetRecordingStorage` (test, then
  save in one call; the previous tenant store becomes `retired`),
  `ResetRecordingStorage` (back to platform storage),
  `RemoveRecordingStorage` (a retired store; refused while any row's
  `store_ref` names it: `FailedPrecondition` "This storage still holds
  recordings. They will be removed by retention.").
- **Permissions without importing identity** (`pbx-voicemail` D11, the
  `licensing/rpc` pattern, console-apis-phase-a D1). The service is
  mounted in `cmd/` behind identity's auth interceptor
  (`newInterceptor(recordingstorerpc.TenantID)`), so the body tenant
  must match the token. `recordingstore/rpc` declares:

  ```go
  type Authority interface {
      // RequirePermission fails with ErrPermissionDenied unless the caller
      // holds action for tenant (PLATFORM_ADMIN with system scope acting
      // for the tenant passes, as identity already allows).
      RequirePermission(ctx context.Context, tenant TenantID, action string) error
  }
  type Auditor interface {
      Record(ctx context.Context, tenant TenantID, action string, detail map[string]string) error // secret never passed
  }
  ```

  `cmd/` satisfies both over identity's authorizer and audit log. The
  archtest rule keeps `recordingstore/...` free of identity imports.
- **Permission** `storage.manage` in identity's `DefaultPermissions`
  (TENANT_ADMIN through its wildcard). Supervisors and agents get
  nothing.
- **The test** (`TestRecordingStorage`, and inside `Set`): validation
  (D3), then put an encrypted canary `<prefix>/<tenant>/_atsapbx/canary-<random>`,
  `Stat` it, `Get` and decrypt it, compare, `Delete` it, within 15 s.
  Refusals, each in the form:
  - "Use a public HTTPS storage endpoint" (D3);
  - "Could not reach the storage endpoint" (DNS, TCP, TLS, timeout);
  - "The storage service refused these credentials";
  - "That bucket does not exist in this region";
  - "Writing a test file failed: the credentials need write access";
  - "Deleting the test file failed: the credentials need delete access
    (retention depends on it)";
  - "The storage endpoint redirected; use its final address" (D3).
- **Health.** Every 15 minutes each active tenant store is re-probed
  (through `tenant_recording_stores_due`, then per tenant under RLS);
  failures set `last_error` and raise the `pbx-voicemail` D12 alert.
- **Console** (`features/settings/recording-storage`): a **Recording
  storage** page for administrators with `storage.manage`: the current
  storage (Platform storage, or the tenant's bucket with endpoint,
  bucket, region, prefix, "secret set"), a form (endpoint, region,
  bucket, prefix, path-style switch, access key id, secret write-only,
  server-side encryption), **Test connection**, **Save**, **Use platform
  storage**, the status and last error, and retired stores that still
  hold recordings. Refusals stay in the form with the input kept and
  the secret cleared. Every B and R spec imports `test` from
  `./support/test` (axe, D-103).
- **Audit:** `storage.connected`, `storage.reset`, `storage.removed`,
  `storage.test_failed`, `storage.secret_rewrapped`; the secret is
  redacted at construction.

## D5. `rewrap` covers bucket secrets

`pbx-voicemail` D13's `atsap-api storage rewrap` gains a second pass:
it pages `storage_secrets_wrapped_by(previous id)` and, per tenant under
RLS, unwraps each `secret_wrapped` with the previous KEK, re-wraps it
with the current one (AAD unchanged), and updates it with `WHERE
secret_kek_id = previous id`, auditing `storage.secret_rewrapped`. The
start-up check also consults `storage_secret_kek_ids_in_use()`, so the
previous key cannot be dropped while a bucket secret still uses it.
Idempotent and resumable by the same conditional update.

## D6. The S3 client library (VQ-13): needs the owner's approval

Both candidates were compared on what bring your own bucket needs: any
S3-compatible service, not only AWS.

| | `github.com/minio/minio-go/v7` | `github.com/aws/aws-sdk-go-v2/service/s3` |
|---|---|---|
| Licence | Apache-2.0 (D-35 allowlist) | Apache-2.0 |
| Shape | One Go module with a short list of direct dependencies (several are already, or nearly, in our graph: `golang.org/x/crypto`, `golang.org/x/net`, `klauspost/compress`); the exact graph is listed at vetting | Several modules: `service/s3` plus the SDK core, `smithy-go` and a set of internal modules (endpoints, checksums, presigning, event streams, SigV4a), and usually `config` and `credentials` for configuration |
| S3-compatible breadth | Built for any S3-compatible endpoint: custom endpoint, path-style or virtual-host addressing, region-less services; used against MinIO, Wasabi, Backblaze B2, Cloudflare R2 and AWS | AWS-first. Since early 2025 its default request integrity checksums caused some S3-compatible services to reject uploads until clients set checksums to "when required"; each such provider difference is ours to track |
| Features we need | Streaming multipart put, ranged get, stat, delete, list, SSE-S3 and SSE-KMS headers, static credentials, a custom `http.RoundTripper` | All of these |
| Maintenance | Actively maintained by MinIO, Inc. | Actively maintained by AWS |
| Test fixture | Pairs with a MinIO server container for the integration contract tests | Would use the same container |

**Recommendation: `minio-go` v7.** It is designed for the whole
S3-compatible family that bring your own bucket sells, it is one module
with few transitive dependencies, and it carries no AWS-specific
defaults we would have to switch off per provider. **Risk:** MinIO, Inc.
changed how it distributes its community server in 2025. The vetting
task (0.2) re-checks the client's release activity and the server
image; if either is unmaintained by then, `aws-sdk-go-v2` behind the
same `Backend` interface is the fallback, and the owner is asked about
an alternative S3-compatible test server.

**Two new items need the owner's explicit approval before any code,**
recorded as an amendment to D-106 by task 0.2:

1. the Go dependency `github.com/minio/minio-go/v7` (exact version at
   least two weeks old, pinned in `go.mod`, listed in `docs/TOOLSET.md`
   §3 with its transitive graph, `govulncheck` and OSV clean);
2. a new container image, the MinIO server, pinned by version and
   digest, used by the Go integration contract tests (compose profile
   `s3` and the CI go-integration job), and offered to partners as an
   optional self-hosted S3 service in the reference compose.

## Delivery: contract first

Slice 1 adds no RPC: its contract is `pbx-voicemail`'s backend contract
suite, which the adapter must pass. Slice 2 starts with a contract task
(2.0c): `storage.proto`, regenerated Go, OpenAPI and console TS,
`docs/API.md` rows with the D4 refusal texts, handlers answering
`Unimplemented`, MSW handlers; `buf breaking` clean. Backend and console
then run in parallel and meet at the slice gate.

## Risks

- **SSRF through a tenant endpoint.** Mitigated by the default-deny
  classifier, the narrow private allowance, the metadata deny list, the
  connect-time check of every resolved address, no proxy and no
  redirects (D3). Residual: an allowed private endpoint can reach any
  host in the opened ranges on the installation's network; that is why
  the flag is off by default and documented for on-prem MinIO only.
- **A tenant bucket that stays down fills the spool.** The spool guard
  (`pbx-voicemail` D12) refuses new deposits before the disk is full;
  the administrator is alerted after 15 minutes. Residency is never
  traded for availability.
- **Backups.** A tenant bucket is the tenant's to back up (LLD-12 note).
- **Dependency status.** See D6 (MinIO distribution changes).
- **Real providers.** CI proves MinIO only; AWS, Wasabi, B2 and R2 are an
  optional OWNER STEP in the UAT. The claim stays "any S3-compatible
  service" with that caveat.
- **Size.** 17 tasks in two slices plus the gate and the change end.
