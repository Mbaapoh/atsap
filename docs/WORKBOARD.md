# Workboard: who is working on what

Claim a change with `./scripts/openspec-claim.sh` (or add a row here) **before**
starting it, and delete your row when its PR is merged.
Rules: [COLLABORATION.md](COLLABORATION.md).

## Active claims

| Change / fix | Agent | Branch | Migrations reserved | Contract files touched | Status |
|---|---|---|---|---|---|
| `ci-test-speed` | Antigravity | `fix/ci-test-speed` | none | `.github/workflows/collab-checks.yml`, `api/internal/postgres/testreset.go` | in progress: fast DB reset in integration tests + tmpfs Postgres + PR path filters |
| `uat-e2e-automation` | Antigravity | `change/uat-e2e-automation` | none (design only; no schema planned) | none (design/proposal only; `.github/workflows/`, `deploy/`, `api/internal/pbx/e2e/`, `console/e2e/` in build phase) | Draft PR #94 open (awaiting owner approval of OQ-1..OQ-6) |
| `call-control` | Antigravity (handed over by Claude Code, 2027-01-02) | `change/call-control` | none yet (reserved by its contract task if needed) | `api/proto/atsapbx/v1/` (call-control RPCs, by its 0c contract task) | proposal merged (#78, D-112); queued at step 4 (D-116) |
| `pbx-voicemail` | Antigravity (handed over by Claude Code, 2027-01-02) | `change/pbx-voicemail` | 0036 (mailboxes, shipped), 0044 (tenant keys, hand-off journal, shipped), 0045 (messages, shipped), 0051 (endpoint MWI, shipped) | `api/proto/atsapbx/v1/pbx.proto` (Voicemail* messages/RPCs only; not FlowMenuNode) | 36/46 done (PRs #40, #45, #57, #58, #59 merged); 10 open (gates, 4.1, 5.1, 6.1, 6.4) |
| `self-signup-google` | Antigravity (handed over by Claude Code, 2027-01-02) | `change/self-signup-google` | 0048, 0049, 0053 (all shipped; 0050 unused per D-100) | `api/proto/atsapbx/v1/auth.proto` (sign-up RPCs, additive) | 20/28 done (slices 0–3.6 merged incl. #92); draft PR #95 open (3.7 S12 E green, 4.1 CrowdSec drafted) |
| `prod-readiness` | parked (D-116; was Claude Code) | `change/prod-readiness` | 0040 (endpoint NAT, shipped) | `pbx.proto` (IceServer.credential_expires_at) | 19/69 done; 50 open |
| `recording-store-s3` | parked (D-116; was Claude Code) | `change/recording-store-s3` | 0046 (tenant buckets — renumber above next free before shipping) | none yet (BYO-bucket RPCs in its contract task) | proposal merged (#12); 0/17 done |

## Task locks

Lock a task here (or via `./scripts/openspec-claim.sh`) before starting it;
delete the row when its commit is pushed. Procedure:
[COLLABORATION.md §2a](COLLABORATION.md#2a-task-locks-one-agent-per-task).
This file and `openspec/locks/` are the only paths any agent may push straight to `develop`.

| Task | Agent | Branch | Locked at (UTC) | State |
|---|---|---|---|---|

## Next free numbers

- Next free migration number: **0054** (0036, 0040, 0044–0045, 0048–0049, 0051–0053 shipped; 0050 unused; 0046 `recording-store-s3` needs renumber above 0053 before shipping; 0041–0043, 0047 must not be used, D-100).
- Highest migration on `develop`: see `ls api/migrations | tail -1`.

## Temporary merge exception (owner, 2026-12-28 until 2027-01-04)

While Antigravity is away, Claude Code may merge its own PRs **only** after
(1) an independent code-reviewer agent review is posted on the PR with
APPROVE, and (2) every CI job is green. This overrides COLLABORATION.md §1's
no-self-merge rule for that window only; it ends when Antigravity returns,
and Antigravity then post-reviews what merged.

## Open changes nobody has claimed

Run `./scripts/openspec-next.sh <heavy|standard>` for live unclaimed work.
Notable future backlog: `reporting-cdr-ledger` (D-92, before the R1.0 gate).

### MVP plan (owner, 2027-01-02; D-116, recorded in PR `chore/mvp-plan-decisions`)

**Rules.** MVP first; `prod-readiness` slices 3-9 and `recording-store-s3` are parked. Finish before starting: at most one coding change (Track A) and one design change (Track B) at a time. Claude and Antigravity review each other's PRs. **Reviewer rule (owner, 2027-01-02; overrides "never the author's family" in routing):** every PR is reviewed by a separate PR-review agent running a *different model* from the one that wrote it. A different model of the same family is fine (for example Gemini Neon writes, Gemini Helium reviews; Claude Opus writes, Claude Sonnet or DeepSeek reviews). A tool may run both the coding sub-agent and the review sub-agent. The review agent posts APPROVE or CHANGES REQUESTED and, on APPROVE plus green CI, merges. The writing model never approves its own PR.

| # | Track A: coding | Track B: design |
|---|---|---|
| 1 | Finish `self-signup-google` (S12 e2e, slice 4, slice 5) | Design `uat-e2e-automation` |
| 2 | Build `uat-e2e-automation` | Dialer design refresh (LLD-04/06, D-114, OpenSpec proposals) |
| 3 | Finish `pbx-voicemail` (gates via UAT automation) | Supervisor tools / agent screen design |
| 4 | Call control (#78, approved) | — |
| 5 | Dialer: compliance, then campaigns (preview, power), then AMD, then predictive | — |

### Handoff from Claude Code (2027-01-02, owner: Antigravity continues)

Free for Antigravity, in order:
1. `self-signup-google`: add a task for the E test `TestTrial_ExpiryKeepsActiveCall` (acceptance S12; the 3.3 I test proves only the DB row survives); then slice 4 (the CrowdSec sign-up abuse rule; its staging check needs the owner's OK) and slice 5 (full run, owner acceptance, docs).
2. Small follow-ups from reviews of #89 and #92:
   - a user with no password still sees the "Change password" form;
   - an expired session shows as "That password is not correct" (`google.test.tsx:88` mock);
   - the trial list fails when one extension count fails;
   - the generic retry text shows for "This trial cannot change that way now".
3. Rig IVR/queue e2e failures: the carrier endpoint registers from the host after `rewrite_contact` (prod-readiness 1.4b).
4. #91 leftovers: the HANDOFF §1 minio gate is stale (approved 2026-12-27); `handoff-archive.md` is not updated.

The rig app runs #92's build: redeploy develop before other rig work. Owner-gated, don't start: `call-control` (#78 awaits approval), prod-readiness 2.8 (live call during an OpenBao seal).
