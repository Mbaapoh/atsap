# Agents — start here

You are continuing AtsaPBX, a multi-tenant PBX and contact-centre
platform built on Asterisk (Go API in `api/`, React console in
`console/`, engine config in `core/`).

0. Several agents (Claude Code, Antigravity, DeepSeek, people) work on this
   repo. Read **[docs/COLLABORATION.md](docs/COLLABORATION.md)** and claim your
   work on **[docs/WORKBOARD.md](docs/WORKBOARD.md)** before you start:
   one OpenSpec change = one `change/<name>` branch = one PR into `develop`.
1. Read **[docs/HANDOFF.md](docs/HANDOFF.md)**. It says what is next (in
   order), how the work is run, the commands for every test tier, and the
   traps on the dev rig.
2. Then read **[docs/PROGRESS.md](docs/PROGRESS.md)** (the tracker) and,
   before proposing an approach, **[docs/DECISIONS.md](docs/DECISIONS.md)**.
   Do not re-litigate a recorded decision.

Non-negotiables:
- **One OpenSpec change per piece of work**, one commit per task, on its own
  `change/<name>` branch, merged into `develop` only through a reviewed PR.
  Never commit straight to `develop` or `main`.
- **Every test tier green before a task is ticked.**
- **Go integration tests run only on a scratch database** (your own
  `atsapbx_test_<agent>`, see COLLABORATION.md §4), never the rig's live one.
- **Take the rig lock** (COLLABORATION.md §5) before deploying, `rig-restore`,
  Go e2e or console rig specs.
- **Ask the owner before stopping their phones**, adding a dependency, or
  taking a security trade-off.
