---
tier: heavy
directories: [api, console, deploy]
---

# Recording store on S3: the `s3` adapter and bring your own bucket

## Ownership

- Owner: Claude Code. Branch: `change/recording-store-s3`, cut from
  `develop` once `pbx-voicemail` slice 2 (the `RecordingStore` port, the
  backend contract suite, the envelope encryption, the keyring and
  `rewrap`) is merged; merged into `develop` by PR per slice gate or at
  the change end (docs/COLLABORATION.md). The WORKBOARD claim is taken
  when work starts; until then this proposal holds the reservation.
- Migrations reserved: **0039** `tenant_recording_stores` and its D-101
  functions (slice 2). Reserved since `pbx-voicemail` (which takes
  0036–0038); next free for others **0040**.
- Contract files:
  - **new** `api/proto/atsapbx/v1/storage.proto`
    (`RecordingStorageService`, slice 2);
  - `api/internal/recordingstore`: new subpackages `s3`, `domain`, `rpc`
    and the guarded transport; the `RecordingStore` and `Backend` ports
    are `pbx-voicemail`'s and are not changed.
- Shared files: `deploy/docker-compose.yml` (the MinIO service under the
  compose profile `s3`), `.github/workflows` go-integration job (a MinIO
  service), `.env.example` and `make env` (the `ATSAPBX_RECORDING_S3_*`
  keys and `ATSAPBX_STORAGE_ALLOW_PRIVATE_ENDPOINTS`), identity's
  `DefaultPermissions` (`storage.manage`), `go.mod`/`go.sum` (after the
  owner's approval).
- Depends on: `pbx-voicemail` (D-106 VQ-15). Design context shared with
  it: `openspec/changes/pbx-voicemail/design.md` D11–D15 and its
  "Industry comparison and competitive advantage".

## Why

The owner chose (2026-12-27, D-106 VQ-2 and VQ-12) a recording store that
works on local disk **or any S3-compatible service**, and lets a tenant
**bring its own bucket** for data residency, as a competitive design
(D-01, D-05). `pbx-voicemail` builds the store, its encryption at rest,
the `local` adapter and platform key rotation. The architecture review
at propose split the S3 half out (D-106 VQ-15) so that voicemail does
not wait for a dependency approval, and so the SSRF-sensitive endpoint
handling gets its own review. This change is that half.

## What Changes

- **The `s3` adapter** (`recordingstore/s3`) for any S3-compatible
  service (AWS S3, MinIO, Wasabi, Backblaze B2, Cloudflare R2): endpoint,
  region, bucket, optional prefix, path-style, static credentials,
  optional server-side encryption (`sse-s3`, `sse-kms`) on top of the
  platform's own encryption; streaming multipart upload aborted on any
  error; ranged `GET`; delete with not-found as success; list by prefix.
  It passes `pbx-voicemail`'s backend contract suite unchanged.
- **The installation default `s3`:** `ATSAPBX_RECORDING_STORE=s3` with
  `ATSAPBX_RECORDING_S3_*`; new recordings get `store_ref =
  platform:s3`, and earlier `platform:local` recordings still play.
- **Bring your own bucket:** a tenant administrator, or the partner
  acting for the tenant, connects the tenant's own S3-compatible
  bucket. It is saved only after a test write, read and delete; the
  secret is wrapped by the platform key and never returned or logged;
  earlier recordings stay playable after a switch; a stored connection
  that still holds recordings cannot be removed; a down tenant bucket
  keeps recordings in the spool and never writes them elsewhere; every
  change is audited with the secret redacted. New
  `RecordingStorageService` (`GetRecordingStorage`,
  `TestRecordingStorage`, `SetRecordingStorage`, `ResetRecordingStorage`,
  `RemoveRecordingStorage`) and a console **Recording storage** settings
  page. Permission `storage.manage` (TENANT_ADMIN through its wildcard).
- **Storage endpoint rules (SSRF guard, architecture review):** a
  tenant endpoint must be `https://` and resolve only to public
  addresses. `ATSAPBX_STORAGE_ALLOW_PRIVATE_ENDPOINTS=true` opens **only**
  RFC 1918, IPv6 ULA (`fc00::/7`) and CGNAT (`100.64.0.0/10`); loopback,
  link-local (`169.254.0.0/16`, `fe80::/10`, including the
  `169.254.169.254` metadata address), unspecified, multicast and known
  cloud metadata addresses are refused always. Every resolved address
  is checked at connect time, and only checked addresses are dialled
  (DNS rebinding). The S3 HTTP transport ignores
  `HTTP_PROXY`/`HTTPS_PROXY`/`NO_PROXY` and refuses redirects.
- **`rewrap` covers bucket secrets:** `atsap-api storage rewrap`
  (`pbx-voicemail`) also re-wraps every stored bucket secret under the
  new platform key, with the same idempotent, resumable, audited rules.

## Decisions (D-106, recorded by `pbx-voicemail` task 0.2)

This change implements D-106 **VQ-2** (local and S3), **VQ-12** (bring
your own bucket, with the endpoint rules as the architecture review
revised them), **VQ-13** (the S3 client library, pending approval) and
**VQ-15** (the split). Details are in `design.md`. It re-decides
nothing; task 0.2 here amends D-106 with the owner's approval.

## Needs the owner

These need the owner's explicit approval (AGENTS.md: a new dependency).
**No code in this change starts before both are approved** (task 0.2 is
the gate):

1. **The Go dependency `github.com/minio/minio-go/v7`** for the `s3`
   adapter (VQ-13, design D6: licence, size, S3-compatible breadth,
   maintenance, and the MinIO distribution risk). Fallback:
   `aws-sdk-go-v2` behind the same `Backend` interface.
2. **A new container image, the MinIO server** (pinned by version and
   digest), for the integration contract tests (compose profile `s3`,
   the CI go-integration job) and as an optional self-hosted S3 service
   in the reference compose.

The security trade-off of allowing private endpoints at all is an
installation opt-in, off by default, and narrowed by the review; no
other trade-off is taken.

## Capabilities

- Modified: `platform/recording-storage` (created by `pbx-voicemail`):
  three requirements added: an installation may keep recordings in an
  S3-compatible bucket; a tenant may bring its own bucket; tenant
  storage endpoints are restricted to public addresses.

## Impact

- **Specs:** three ADDED requirements in `platform/recording-storage`.
- **Database:** 0039 `tenant_recording_stores` (one active per tenant;
  RLS, FORCE RLS, grants; the engine role gets nothing) and two D-101
  functions for `rewrap` (`storage_secrets_wrapped_by`,
  `storage_secret_kek_ids_in_use`) and one for the health probe
  (`tenant_recording_stores_due`).
- **Code:**
  - `recordingstore/s3` (the adapter), `recordingstore/netguard` (the
    address classifier, the guarded dialer and the no-proxy,
    no-redirect transport), `recordingstore/domain` (store settings
    validation, refusal texts), `recordingstore/postgres` (the tenant
    store), `recordingstore/rpc` (`RecordingStorageService`, with
    `Authority` and `Auditor` ports, never importing identity);
  - `recordingstore/keys`: `rewrap` extended to bucket secrets;
  - `cmd/atsap-api`: wiring of the S3 default, the storage RPC service
    behind the auth interceptor, the `Authority` and `Auditor` over
    identity;
  - `identity`: `storage.manage` in `DefaultPermissions`;
  - Console: `features/settings/recording-storage`;
  - Compose and CI: the MinIO service.
- **Dependencies:** `github.com/minio/minio-go/v7` and the MinIO image,
  **approved by the owner on 2026-12-27**.
- **Docs:** `docs/TOOLSET.md` (vetting rows), `docs/API.md`, LLD-09 §2
  and §4.5, LLD-12 (a tenant bucket is the tenant's to back up),
  `docs/uat/recording-storage.md` *(new)*.

## Out of scope (deferred, with where it goes)

- **Copying existing recordings** between backends after a switch; old
  recordings stay where they were written and drain by retention.
- **Archive targets that are not S3** (SFTP, SMB, SharePoint, Google
  Drive): not planned.
- **Credentials other than static keys** (IAM roles, web identity,
  STS): a later change if partners ask.
- **A custom CA bundle** for private endpoints with self-signed
  certificates: operators add their CA to the host trust store.
- **External KMS and tenant-supplied keys:** as `pbx-voicemail`.
