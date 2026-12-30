# Workboard: who is working on what

Claim a change here **before** starting it, and delete your row when its PR
is merged. Rules: [COLLABORATION.md](COLLABORATION.md).

## Active claims

| Change / fix | Agent | Branch | Migrations reserved | Contract files touched | Status |
|---|---|---|---|---|---|
| `self-signup-google` | Claude Code | `change/self-signup-google` | 0048-0050 (0041 renumbered, D-100) | `api/proto/atsapbx/v1/auth.proto` (sign-up RPCs, additive) | proposal merged (#22, D-111); ready for slice 0/1 |
| `signup-migration-number` | Claude Code | `fix/signup-migration-number` | none (renames a file inside the `self-signup-google` reservation) | none | PR #51 open |
| `signin-duplicate-roles` | Claude Code | `fix/signin-duplicate-roles` | none | none | in progress |
| `prod-readiness` | **Claude Code** (all slices while Antigravity is away until 2027-01-04) | `change/prod-readiness` | 0040 (endpoint NAT, 1.4b) | `pbx.proto` (IceServer.credential_expires_at) | proposal merged (#16, #18, #19); implementing: 0.x and slice 1 |
| `staging-deploy` (D-108) | Claude Code | `fix/staging-deploy` | none | `.github/workflows/staging-deploy.yml`, `deploy/` staging overlay, `scripts/staging/` | PR #17: live at https://atsap.uat.mbaapoh.com (run 52255717798 green); awaiting review |
| `no-self-merge` | Claude Code | `fix/no-self-merge` | none | none (docs: COLLABORATION, AGENTS) | in progress |
| `pbx-voicemail` | Claude Code | `change/pbx-voicemail` | 0036 (mailboxes, shipped), 0044 (tenant keys, hand-off journal), 0045 (messages, shipped), 0051 (endpoint MWI, renumbered from 0047 per D-100) | `api/proto/atsapbx/v1/pbx.proto` (new Voicemail* messages and RPCs only; not FlowMenuNode) | 2.1 (#35), 2.3 (#36, 0044), 2.4–2.6 (#37), 3.1–3.2 (#38, 0045), 4.1/5.1/6.1 (#39), 3.3/5.2 (#42), 3.0c/4.0c (#46) merged; PRs #40 (6.2–6.3), #43 (4.2), #45 (4.3, 0051), #47 (3.6), #50 (3.7), #55 (3.4) open; next 3.5, 4.4–4.5, 5.3 |
| `integration-timeout` | Antigravity | `fix/integration-timeout` | none | `.github/workflows/collab-checks.yml`, `docs/HANDOFF.md` | in progress |
| `recording-store-s3` | Claude Code | `change/recording-store-s3` | 0046 (tenant buckets) | none yet (BYO-bucket RPCs added by its own contract task) | draft PR #12 (proposal approved); minio-go v7 + MinIO image approved by the owner 2026-12-27; starts after pbx-voicemail slice 2 (renumbered from 0039 per D-100) |
| `ivr-menu-shortcuts` | Antigravity | `change/ivr-menu-shortcuts` | none (JSONB flow graph) | `api/proto/atsapbx/v1/pbx.proto` (`FlowMenuNode.direct_dial_allow = 8`) | proposal approved (PR #9); implementing Slice 1 |

## Task locks

Lock a task here before starting it; delete the row when its commit is
pushed. Procedure: [COLLABORATION.md §2a](COLLABORATION.md#2a-task-locks-one-agent-per-task).
This file is the only one any agent may push straight to `develop`.

| Task | Agent | Branch | Locked at (UTC) | State |
|---|---|---|---|---|
| `pbx-voicemail` 3.6 (PR #47 review fixes: delegate full_notified_on claim to 6.2 OnMailboxFull, redact spool name from errors, partial WAV fallback) | Antigravity | `change/pbx-voicemail-recovery-36` | 2026-12-30T19:26Z | in progress |
| `fix/integration-timeout` (add -timeout 30m to Go integration CI and HANDOFF) | Antigravity | `fix/integration-timeout` | 2026-12-30T19:18Z | in progress |
| `fix/signup-migration-number` (0041 renumbered to 0048: skipped on databases at 0045) | Claude Code | `fix/signup-migration-number` | 2026-12-30T18:20Z | in progress |
| `self-signup-google` 1.3 (application: SignUpService.Begin, OAuthStateSignUp branch of CompleteGoogleSignIn, settings via AuthorizeSystem) | Claude Code | `change/self-signup-google-app-13` | 2026-12-30T17:55Z | PR #52 open |
| `self-signup-google` 1.4 (API: BeginGoogleSignUp, sign-up outcome, GetSignInOptions flags, Membership trial fields, Get/UpdateSignUpSettings, refusal details) | Claude Code | `change/self-signup-google-api-14` | 2026-12-30T19:40Z | in progress |
| `self-signup-google` 1.5 (console: Sign up with Google, /signup, callback outcomes and refusal texts, trial banner, Settings > Sign-up) | Claude Code | `change/self-signup-google-console-15` | 2026-12-30T20:40Z | in progress |
| `prod-readiness` 2.8 (OpenBao sealed or down: readiness, runbook) | Claude Code | `change/prod-readiness` | 2026-12-28T21:15Z | merged (#30, #31); S open: owner call + voicemail (2.7) |

## Next free numbers

- Next free migration number: **0052** (0036 shipped, 0040 shipped, 0044–0045 shipped, 0048–0050 `self-signup-google` (0048 shipped), 0051 `pbx-voicemail` (renumbered from 0047 per D-100), 0046 `recording-store-s3` (needs renumber above 0051 before shipping); 0041–0043, 0047 below develop's 0048 must not be used, D-100)
- Highest migration on `develop`: see `ls api/migrations | tail -1`.

## Temporary merge exception (owner, 2026-12-28 until 2027-01-04)

While Antigravity is away, Claude Code may merge its own PRs **only** after
(1) an independent code-reviewer agent review is posted on the PR with
APPROVE, and (2) every CI job is green. This overrides COLLABORATION.md §1's
no-self-merge rule for that window only; it ends when Antigravity returns,
and Antigravity then post-reviews what merged.

## Assigned next (owner, 2026-12-27)

Pick up your list top to bottom; lock each item in "Task locks" first.

**Antigravity**
000. Review and merge PR #15 (no self-merge rule; you merge it if you approve).
0000. ~~D-107 leftovers (post-merge review of #13), as a `fix/` PR, reviewed before merge:~~ Done: merged in PR #34 (`def19bf`).
    LLD-12 §A.3.9 (~:272-286) and ~:958 (BLF keys, SPIKE-P1); HLD-20 ~:195-196, ~:234
    (park lots, PB-11, BLF); HLD-03 ~:32/~:110, HLD-16 ~:62-83, HLD-19 ~:33 (Parked/park).
    Mark each dropped per D-107; keep MWI lamps and Stasis presence.
    Also fix the 2 lint errors on PR #11 (comment there) before ticking 2.2.
00. ~~CI flake fix (`fix/` branch, claim it here first): the image job builds
    Asterisk with `--with-pjproject-bundled`, which downloads pjproject at
    configure time and failed once on PR #11 (run 52081382784). Pre-fetch
    the pjproject tarball in its own cached Docker layer (pin version and
    sha256) or point Asterisk's `--with-download-cache` at a cached dir, so
    a network blip cannot fail the image build.~~ Done: merged in PR #14
    (`1821f54`); D-107 cleanup merged in PR #13 (`5d95bff`).
0. Review the proposals in draft PR #11 (`pbx-voicemail`) and #12
   (`recording-store-s3`); `gh pr review --comment` APPROVE or CHANGES
   REQUIRED. Then keep building `ivr-menu-shortcuts` (#9 approved at
   f597d33), one commit per task.
1. Review PR #7 (`pbx-queues` slices 2-5) against its OpenSpec change,
   LLD-03 §3.3 and D-101; `gh pr review 7 --comment` with APPROVE or
   CHANGES REQUIRED (file:line). Don't merge it.
2. Review PR #8 (D-105).
3. Finish PR #5 per D-105 and the comment on #5 (all gitflow branches,
   the full CI pipeline on GitHub Actions); remove the merged #4 claim.
4. Claim and build `ivr-menu-shortcuts` (D-104) on
   `change/ivr-menu-shortcuts`. Start now: reserve the `pbx.proto`
   messages/field numbers you add here (see `git show
   origin/change/pbx-queues:api/proto/atsapbx/v1/pbx.proto` for used
   numbers) and 0036 if you need a migration; rebase when #7 merges.
   Your scratch DB is `atsapbx_test_antigravity`; e2e on spare ports,
   never the owner's 5070/5071.

**Claude Code** (near its weekly limit: light tasks only — reviews of
Antigravity's PRs, merges, workboard)
0. `pbx-voicemail` slice 1 is paused; resume from `change/pbx-voicemail-slice1`
   when capacity returns (or hand it over by arrangement).
1. ~~Finish `pbx-queues`~~ done: archived 2026-12-27, merged in #7
   (378c4d1). Open: the owner's handset UAT (`docs/uat/queues.md`).
2. Review #5 and every `ivr-menu-shortcuts` PR; then pick the next
   change from HANDOFF.md §1.

## Open changes nobody has claimed

See [HANDOFF.md](HANDOFF.md) §1 for the ordered list. Unclaimed and ready:

- **Assigned to Antigravity (see above):** `ivr-menu-shortcuts` (D-104: "Repeat this menu" / "Back" editor
  shortcuts compiling to goto; optional direct-dial allow list). Small;
  touches `pbx.proto` (menu fields) and the console flow editor. Not yet
  proposed.
- The `reporting-cdr-ledger` refactor (D-92), before the R1.0 gate.
