# Workboard: who is working on what

Claim a change here **before** starting it, and delete your row when its PR
is merged. Rules: [COLLABORATION.md](COLLABORATION.md).

## Active claims

| Change / fix | Agent | Branch | Migrations reserved | Contract files touched | Status |
|---|---|---|---|---|---|
| `no-self-merge` | Claude Code | `fix/no-self-merge` | none | none (docs: COLLABORATION, AGENTS) | in progress |
| `pbx-voicemail` | Claude Code | `change/pbx-voicemail` | 0036 (mailboxes), 0037 (tenant keys, hand-off journal), 0038 (messages) | `api/proto/atsapbx/v1/pbx.proto` (new Voicemail* messages and RPCs only; not FlowMenuNode) | draft PR #11 (proposal approved); 6/46 ticked; 1.2–1.5 + 2.0c + 2.2 pushed (`90e5b8a`), awaiting CI; next 2.1, 2.3–2.6 |
| `recording-store-s3` | Claude Code | `change/recording-store-s3` | 0039 (tenant buckets, reserved) | none yet (BYO-bucket RPCs added by its own contract task) | draft PR #12 (proposal approved); minio-go v7 + MinIO image approved by the owner 2026-12-27; starts after pbx-voicemail slice 2 |
| `ivr-menu-shortcuts` | Antigravity | `change/ivr-menu-shortcuts` | none (JSONB flow graph) | `api/proto/atsapbx/v1/pbx.proto` (`FlowMenuNode.direct_dial_allow = 8`) | proposal approved (PR #9); implementing Slice 1 |

## Task locks

Lock a task here before starting it; delete the row when its commit is
pushed. Procedure: [COLLABORATION.md §2a](COLLABORATION.md#2a-task-locks-one-agent-per-task).
This file is the only one any agent may push straight to `develop`.

| Task | Agent | Branch | Locked at (UTC) | State |
|---|---|---|---|---|

## Next free numbers

- Next free migration number: **0040** (0036-0038 `pbx-voicemail`, 0039 `recording-store-s3`) (after the reservations above).
- Highest migration on `develop`: see `ls api/migrations | tail -1`.

## Assigned next (owner, 2026-12-27)

Pick up your list top to bottom; lock each item in "Task locks" first.

**Antigravity**
00000. **New change `staging-deploy`** (owner request 2026-12-28; claim it here, propose with
    `/opsx:propose`, Ownership section, contract-first where it applies, PRs reviewed by
    Claude Code before merge). Owner decisions, to record as D-108:
    - Server: Hetzner Cloud CAX21 `mbaapoh-cloud-node01`, **ARM64 (Ampere)**, 4 vCPU / 8 GB /
      40 GB, IPv4 65.21.108.94, IPv6 2a01:4f9:c010:e506::/64. Hostname
      **`atsap.uat.mbaapoh.com`** (DNS already resolves to 65.21.108.94).
    - TLS: Let's Encrypt via the reverse proxy (Caddy or the stack's existing one).
    - Trigger: **deploy on every merge to `develop`** (GitHub Actions, D-105), then a smoke
      test (health endpoint, schema version, licence state); a failed smoke test is red.
    - SIP/RTP: open **only to an allow-list of known IPs** (owner supplies the list);
      SSH only for the deploy key (+ owner IPs); HTTPS 443/80 open. Use a Hetzner Cloud
      firewall (and host firewall); fail2ban; unattended security upgrades.
    - Images: multi-arch (`linux/amd64` + `linux/arm64`) via buildx for the API and the
      Asterisk image (the pjproject/jansson cache from #14 must work on arm64), pushed to
      GHCR (private), pinned by digest in the deploy.
    - Staging is NOT production: its own `.env`, a development licence, test data only,
      never customer data; secrets only in GitHub encrypted secrets and on the server,
      never in the repo or in chat. Migrations run as a step before the app restarts.
    - Owner-only steps to list in the proposal (agents never handle the private key in
      chat): create the deploy SSH key pair and put the private half in a GitHub secret;
      create a `deploy` user with the public key; give the SIP allow-list IPs; (optionally)
      an hcloud API token secret if the firewall is managed from CI.
000. Review and merge PR #15 (no self-merge rule; you merge it if you approve).
0000. D-107 leftovers (post-merge review of #13), as a `fix/` PR, reviewed before merge:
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
