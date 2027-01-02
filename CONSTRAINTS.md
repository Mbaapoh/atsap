# Constraints: the quality bar

This is the quality-bar index that the `constraint-driven-development` skill
reads. It points to the checks that already enforce each bar; it does not
restate their numbers. The file it links to is authoritative. When a bar
changes, change the linked file, not this one.

| Bar | Enforced by |
|---|---|
| Coverage floors (Go and console) | [quality/coverage-floors.json](quality/coverage-floors.json): `make coverage`, `make console-test`; `make coverage-ratchet` only ever raises them |
| Go lint | [.golangci.yml](.golangci.yml): `make lint` |
| Console lint and types | `oxlint --deny-warnings` and `typecheck` in [console/package.json](console/package.json): `make console-lint`, `make console-test` |
| Test tiers green before a task is ticked | [AGENTS.md](AGENTS.md) "Non-negotiables" and [docs/COLLABORATION.md](docs/COLLABORATION.md) §4-§6 |
| Accessibility (axe WCAG 2.2 A/AA on every console browser spec) | D-103 in [docs/DECISIONS.md](docs/DECISIONS.md) |
| Secrets and supply chain | gitleaks ([quality/gitleaks.toml](quality/gitleaks.toml), `make secrets`), `make sca`, and the Trivy image scan in [CI](.github/workflows/collab-checks.yml) and the [Jenkinsfile](Jenkinsfile) |
| Migrations | D-100 in [docs/DECISIONS.md](docs/DECISIONS.md): next free number at proposal, reserved on the workboard ([COLLABORATION.md §3](docs/COLLABORATION.md)) |
| Docs wiring | `./scripts/check-docs.sh` |
| The whole hermetic gate | `make quality` and `make ci` in the [Makefile](Makefile) |

## Never lower the bar

- No new `//nolint`, `eslint-disable`/`oxlint-disable` or `@ts-ignore`
  (or `@ts-expect-error`) without a reason on the same line.
- No skipped, deleted or weakened tests (removed assertions, `t.Skip`,
  `.skip`/`.only`) to get to green.
- No threshold, floor, lint rule or gate edited down without an owner
  decision recorded in `docs/DECISIONS.md`.

Reviewers flag any of these as a blocking finding (see
[docs/COLLABORATION.md](docs/COLLABORATION.md) §8).
