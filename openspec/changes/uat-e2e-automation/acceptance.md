# Acceptance: `uat-e2e-automation`

| # | Acceptance criterion | Persona | Evidence | Status |
|---|---|---|---|---|
| A1 | `e2e` compose profile runs SIP phones + carrier sim on internal `voip` network only; refused on production | Platform operator | `compose_test.sh`, `uat_e2e_test.sh` | pending |
| A2 | `uat-e2e` tenant credentials live in staging OpenBao only, read-only AppRole, tmpfs shredded on exit | Security reviewer | `bao_policy_test.sh`, `run-uat-e2e.sh` | pending |
| A3 | Nightly & manual GitHub Actions workflow runs Go e2e + Playwright (axe) against `https://atsap.uat.mbaapoh.com` | Release steward | `.github/workflows/uat-e2e.yml` green run | pending |
| A4 | Failures upload redacted screenshots, traces, SIP dialog logs, and scoped container logs with zero leaked secrets | Release steward | `redact-uat-artifacts.sh` K test + sample artifact | pending |
| A5 | Closes `pbx-voicemail`, `self-signup-google` S12, and `call-control` live-call gates without people | Owner | Tasks 5.1–5.3 | pending |
