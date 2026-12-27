# Tasks: recording store on S3

Shift-left cadence (D-93, `docs/TESTING.md` §8), as `pbx-voicemail`:
each task is one commit, pushed after its gates pass, under a task lock
on `docs/WORKBOARD.md` (COLLABORATION.md §2a): `qa-engineer` writes the
failing tests, `implementer` makes them pass and runs the fast tiers,
`code-reviewer` approves, the main session ticks, commits, pushes and
releases the lock. Each slice ends with a separate gate task that runs
full Go integration on `atsapbx_test_claude` (`-p 1`), the slice's e2e
after `mise exec -- make rig-restore` under the rig lock, the slice's
console B and R specs (axe, D-103), race and lint.

Tiers: U Go unit; I Go integration (`atsapbx_test_claude` only); W RPC
wire; E Go e2e on the rig; C console component; B Playwright mocked; R
Playwright on the rig API; A UAT.

**Start condition:** `pbx-voicemail` slice 2 is merged into `develop`
(port, contract suite, envelope, keyring, `rewrap`). **Gate:** no code
before task 0.2 records the owner's approval of `minio-go` v7 and the
MinIO image. Migration **0039**; next free for others 0040.

Slice order: 1 the `s3` adapter and the installation default; 2 bring
your own bucket with the endpoint rules; 3 change end.

## 0. Test plan and the approval gate

- [ ] 0.1 `coverage.md` and `acceptance.md` reviewed against the final delta spec: every scenario mapped to tiers and named tests, gaps with reasons (qa-engineer, product-owner).
- [ ] 0.2 **Gate: owner approval.** Record the owner's approval of `github.com/minio/minio-go/v7` and the MinIO server image as an amendment to D-106 VQ-13 (date, exact versions). Then the `docs/TOOLSET.md` vetting: a §3 row for `minio-go` v7 (exact version at least two weeks old, Apache-2.0, purpose, the transitive modules from `go mod graph`, `govulncheck` and OSV clean, release activity re-checked, a custom `http.RoundTripper` honoured with no bypass, its redirect policy noted), the MinIO image pinned by version and digest, and the fallback (`aws-sdk-go-v2`) noted. No code before this task is ticked (docs-steward). Tier: `./scripts/check-docs.sh`, `make sca`.

## 1. Slice: the `s3` adapter and the installation default

- [ ] 1.1 The guarded transport (`recordingstore/netguard`, part 1): `http.Transport` with `Proxy: nil`, TLS 1.2 or later, connect, handshake and response-header timeouts; a `RoundTripper` wrapper that turns any `3xx` into `ErrRefused` "The storage endpoint redirected; use its final address" (design D3). Tier: U (with `HTTP_PROXY`/`HTTPS_PROXY`/`NO_PROXY` set, an `httptest` proxy receives nothing; a 301, 302, 307 and 308 are refused and the redirect target receives nothing).
- [ ] 1.2 The `s3` adapter (`recordingstore/s3`) on the 1.1 transport: endpoint, region, bucket, prefix, path-style, static credentials, optional `sse-s3`/`sse-kms`, streaming multipart put aborted on any error, ranged get, stat, delete with not-found as success, list by prefix, timeouts; error mapping to `ErrUnavailable` and `ErrRefused` with the D4 refusal reasons (design D2). Tier: U (an `httptest` S3 fake for the error mapping and the abort).
- [ ] 1.3 MinIO for tests: the service under the compose profile `s3` and in the CI go-integration job; `pbx-voicemail`'s `RunBackendContract` suite runs on the adapter; a raw `GetObject` shows ciphertext with and without SSE-S3 (design D2). Tier: I.
- [ ] 1.4 The installation default `s3`: `ATSAPBX_RECORDING_STORE=s3` and `ATSAPBX_RECORDING_S3_*` in config, `.env.example` and `make env`; the start-up probe; the resolver entry `platform:s3` for new writes while `platform:local` recordings stay readable; playback stays on the platform link (design D2). Tiers: U (config: unknown, missing and malformed values fail start-up naming the key, never the secret), I (switch the default between two deposits; both play; no response names the bucket).
- [ ] 1.5 **Slice-1 gate.** Full I on both adapters; E: `pbx-voicemail`'s deposit e2e re-run with the rig's platform default on MinIO (object is ciphertext, spool gone, console plays it); MinIO stopped during a message keeps the spool file and stores it after MinIO restarts; lint, race, `make sca`. Tier: E.

## 2. Slice: bring your own bucket and the endpoint rules

- [ ] 2.0c **Contract (slice 2), frozen before 2.1-2.5 run in parallel.** New `api/proto/atsapbx/v1/storage.proto`: `RecordingStorageService` with `GetRecordingStorage`, `TestRecordingStorage`, `SetRecordingStorage`, `ResetRecordingStorage`, `RemoveRecordingStorage` (no secret field in any response; `secret_set` and the access key id's last four characters only); regenerated Go, OpenAPI and TS; `docs/API.md` rows with the D4 refusal texts; handlers `Unimplemented` until 2.4; `recordingstorerpc.TenantID` matcher; MSW handlers; `buf breaking` clean — W.
- [ ] 2.1 The address rules (`recordingstore/netguard`, part 2, pure): the default-deny classifier (IPv4-mapped normalisation; public; private = RFC 1918, `fc00::/7`, `100.64.0.0/10`; loopback, link-local, the metadata deny list checked before the private allowance, unspecified, multicast, broadcast, other special-purpose) and the `ATSAPBX_STORAGE_ALLOW_PRIVATE_ENDPOINTS` semantics; store settings validation in `recordingstore/domain` (HTTPS only, no user info, bucket naming, region, prefix) and the refusal texts; permission `storage.manage` (TENANT_ADMIN through its wildcard) in identity `DefaultPermissions` (design D3, D4). Tier: U (a table over every range edge in both flag states, including `169.254.169.254`, `fd00:ec2::254`, `100.100.100.200`, `::ffff:127.0.0.1`, `::`, `0.0.0.0`).
- [ ] 2.2 The guarded dialer (`recordingstore/netguard`, part 3): `DialContext` resolves, checks **every** resolved address with the 2.1 classifier, refuses if any is not allowed, dials only the checked IPs; a `Control` hook re-checks the socket's remote address; tenant store clients use it on the 1.1 transport (design D3). Tier: U (a fake resolver: a mixed public and loopback answer is refused; a name that rebinds to `169.254.169.254` between validation and connect is refused at connect and nothing is dialled; a public answer dials only that IP).
- [ ] 2.3 Migration **0039** (`tenant_recording_stores`; one active per tenant; RLS + FORCE RLS, grants; the D-101 functions `storage_secrets_wrapped_by`, `storage_secret_kek_ids_in_use`, `tenant_recording_stores_due`) and its store in `recordingstore/postgres`; the secret wrapped by the platform keyring with AAD; the resolver writes to the tenant's active store and reads by `store_ref`; retire on switch; removal refused while referenced; `rewrap` extended to bucket secrets and the start-up check to their key ids (design D4, D5). Tier: I (RLS; the engine role reads nothing; the stored secret is not the plaintext; a referenced store cannot be removed; old and new messages both play after a switch; `rewrap` re-wraps a bucket secret once, resumes, audits redacted, and a start without the old key is refused while a secret uses it; each function returns ids only and clears its flag).
- [ ] 2.4 Application and API (implements the 2.0c contract): `recordingstore/rpc` with the `Authority` and `Auditor` ports, satisfied over identity in `cmd/` and mounted behind the auth interceptor (no identity import; archtest); the canary test (validation, put, stat, get and decrypt, delete within 15 s) with the refusal mapping; `Set` tests then saves; `Reset`; `Remove`; the 15-minute health probe and the alert; a down tenant bucket keeps recordings in the spool and never writes to platform storage (design D4). Tiers: I (against MinIO with a second bucket and a read-only user; with private endpoints allowed for the compose network), W (secret never in a response; supervisor `PermissionDenied`; a body tenant other than the token's refused; private, metadata and `http://` endpoints refused with the text; a redirecting fake endpoint refused).
- [ ] 2.5 Console (against the 2.0c contract and MSW, in parallel with 2.1-2.4): Settings → **Recording storage** (current storage, form with the secret write-only, Test connection, Save, Use platform storage, status and last error, retired stores still holding recordings); refusals stay in the form with input kept and the secret cleared; offered only with `storage.manage` (design D4). Tiers: C, B, R.
- [ ] 2.6 **Slice-2 gate.** R: an administrator connects a second MinIO bucket on the rig as the tenant's own (rig with private endpoints allowed), a new voicemail lands there as ciphertext, a wrong secret is refused in the form, switching back to platform storage keeps both messages playable; with private endpoints not allowed the same MinIO endpoint is refused with "Use a public HTTPS storage endpoint"; W: a supervisor cannot read the settings, the secret never appears; E: the tenant bucket stopped during a message keeps the spool file and nothing is written to platform storage; a platform key rotation with `rewrap` keeps the tenant bucket working; full I, B and R axe, race, lint. Tier: E.

## 3. Change end

- [ ] 3.1 Full Go e2e on `local` and on `s3`; `make console-check`; `docs/uat/recording-storage.md` written (the installation default on MinIO; bring your own bucket; the endpoint refusals; optionally a real provider account, OWNER STEP) and run; `make quality`; `make coverage-ratchet` (qa-engineer).
- [ ] 3.2 Product-owner acceptance: a verdict per row of `acceptance.md`.
- [ ] 3.3 Docs: LLD-09 §2, §4.5 and §4.7 (the `s3` backend, bring your own bucket, the endpoint rules); LLD-12 (a tenant bucket is the tenant's to back up); `docs/API.md` final; PROGRESS and HANDOFF; release the WORKBOARD claim when the PR merges; `make docs` and `openspec validate --specs --strict` (docs-steward); then `/opsx:archive` (after `pbx-voicemail` is archived, so the capability exists).
