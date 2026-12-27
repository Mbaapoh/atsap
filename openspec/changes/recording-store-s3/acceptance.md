# Acceptance map: recording-store-s3

Written at propose time for the product owner (D-94, `docs/TESTING.md`
§8). Authority:

- **D-106 VQ-2, VQ-12, VQ-13 and VQ-15** (the owner's answers of
  2026-12-27 on storage and bring your own bucket, and the split): these
  rows have no PRD story of their own, so the owner's decisions are
  their anchor;
- `docs/BRD.md`: BR-04 (access to recordings is controlled and
  audited), FBR-R1-08 (audit);
- `docs/PRD.md`: principles 3 and 4, AC-10.6–10.9, INV-10;
- `docs/DECISIONS.md`: D-01 and D-05 (partner-owned deployment, data
  residency), D-35, D-101, D-103;
- `openspec/changes/pbx-voicemail/acceptance.md` (V19–V22 and V24, which
  these rows extend to S3; the former V23 is S2 to S4 here).

The UAT procedure `docs/uat/recording-storage.md` is written and run at
task 3.1. The product owner walks console and API steps (Playwright on
http://localhost:5173, `curl`). A real call into voicemail is an OWNER
STEP with the owner's phones, as in `pbx-voicemail`. Every Verdict
starts as `pending`; at task 3.2 it is `accepted`, `rejected (reason)`,
`blocked (OWNER STEP)` or `blocked (approval)`.

**Personas**

| Persona | What they do here |
|---|---|
| Partner operator (PLATFORM_ADMIN) | Sets the installation default to S3; allows private endpoints on-prem; rotates the platform key |
| Tenant administrator | Connects the tenant's own bucket, switches back |
| Supervisor | Must not see or change storage settings |
| Partner developer | Does the same over the API (INV-07) |

## 1. Scenario map

| # | Delta-spec scenario(s) | Anchor | BRD / invariant | Persona | How it is accepted | Verdict |
|---|---|---|---|---|---|---|
| S1 | An installation configured for S3 stores in its bucket; A stored voicemail is unreadable in the bucket; Moving the installation default keeps earlier recordings playable; The browser plays a bucket-stored message through the platform | **D-106 VQ-2, VQ-11, VQ-13** | BR-04; D-01; principle 4 | Partner operator, Employee | Step 1: on a rig that already holds a local message, the operator sets the default to MinIO and restarts; a new message is in the bucket and its object does not play in any audio player; both messages play in the console, and the network panel shows the console's own address, never the bucket (OWNER STEP for the call). A wrong S3 secret stops start-up naming the backend and the reason, no secret. | pending |
| S2 | An administrator connects their bucket; Wrong credentials are refused before saving; The secret is never shown again | **D-106 VQ-2, VQ-12** | D-05; FBR-R1-08; AC-10.9 | Tenant administrator, Partner developer | Step 2: in Settings → Recording storage the administrator connects a second MinIO bucket (or, as an OWNER STEP, a real provider account), Test connection passes, Save; the next message lands in that bucket as ciphertext. A wrong secret is refused in the form with the input kept and the secret cleared. Reading the settings back shows "secret set", never the secret, and the audit log shows the change with the secret redacted. | pending |
| S3 | Switching storage keeps earlier recordings playable; An unreachable tenant bucket never moves recordings elsewhere | **D-106 VQ-12** | D-05 (residency); principle 5 | Tenant administrator | Step 3: switching back to platform storage keeps both messages playable; removing the retired store is refused while it holds a message. With the tenant bucket stopped, a caller leaves a message without noticing, the administrator sees the storage alert after 15 minutes, the platform volume and bucket receive nothing, and once the bucket is back the message appears there once (OWNER STEP for the call). | pending |
| S4 | Only an administrator configures storage | **D-106 VQ-12** | BR-04; AC-10.8; INV-10 | Supervisor, Partner developer | A supervisor has no Recording storage entry, and `curl` gives `PermissionDenied`; a request naming another tenant is refused. | pending |
| S5 | Rewrap also re-wraps bucket secrets | **D-106 VQ-14** | BR-04; FBR-R1-08 | Partner operator | Step 4: with a tenant bucket connected, the operator rotates the platform key and runs `rewrap` (as `pbx-voicemail` V24); the tenant bucket keeps working after a restart without the old key; the audit log shows the secret re-wrap with the secret redacted. | pending |
| S6 | An endpoint on an internal address is refused; A plain HTTP endpoint is refused; A cloud metadata address is refused even when private endpoints are allowed; A name that resolves to any internal address is refused | **D-106 VQ-12** (endpoint rules as revised by the architecture review) | BR-04 spirit; security (SSRF) | Tenant administrator, Partner developer | Step 5: `https://10.0.0.5`, `https://127.0.0.1`, `https://169.254.169.254`, `https://[fd00:ec2::254]` and `http://` plus a public name are each refused with "Use a public HTTPS storage endpoint", in the form and with `curl`. | pending |
| S7 | Allowing private endpoints opens only private ranges | **D-106 VQ-12** | D-01 (on-prem partners) | Partner operator | Step 6: with `ATSAPBX_STORAGE_ALLOW_PRIVATE_ENDPOINTS=true` the rig's MinIO on the compose network can be connected; `https://127.0.0.1` and `https://169.254.169.254` are still refused. | pending |
| S8 | A name that later resolves to an internal address is refused at connect time; Proxy settings do not apply to storage connections; A redirect from the storage endpoint is refused | **D-106 VQ-12** | security (SSRF) | Partner operator | Judged from the U, I and W tests (the rebinding resolver, the proxy and the redirecting fake), which the PO reads; no live step. | pending |

## 2. PRD criteria in scope without their own scenario (judged at UAT)

| AC / rule | Persona | How it is accepted | Verdict |
|---|---|---|---|
| AC-10.6 nothing reveals the engine or storage internals | all | No bucket, endpoint, object key or secret on any voicemail screen, playback response or event | pending |
| AC-10.7 every console action is in the API | Partner developer | Every step of S2, S3 and S6 repeated with `curl` | pending |
| AC-10.9 never report success that is not live | Tenant administrator | After Save, the page shows what the server returned; a refused test saves nothing | pending |
| PRD accessibility (WCAG 2.2 AA) | Tenant administrator | axe in every B and R spec (D-103), plus a keyboard-only walk of the Recording storage page with a screen reader announcing refusals | pending |

## 3. Misses, contradictions and deferrals (for the main session)

- **X1. Approval.** Every row is `blocked (approval)` until the owner
  approves `minio-go` v7 and the MinIO image (task 0.2).
- **X2. Real S3 providers** (AWS, Wasabi, B2, R2) are proven only by an
  optional OWNER STEP; CI uses MinIO. The competitive claim in
  `pbx-voicemail`'s design stays "any S3-compatible service" with that
  caveat.
- **X3. Private endpoints** are an installation opt-in for on-prem
  partners; with it on, any host in the opened private ranges is
  reachable as a storage endpoint (design Risks). The PO accepts S7 on
  the narrowing evidence.
- **X4. Copying recordings between backends** and non-S3 archive
  targets are out of scope (proposal).
