# Coverage — licensing-daily-confirmation

Propose-time test plan (D-93, `docs/TESTING.md` §8). Every `#### Scenario`
in this change's delta spec is mapped to the tier(s) that prove it and the
test each tier will contain. Tests are written red before the task that
makes them pass; the test name is the contract.

**Tiers** (Go-only change; no console tier is touched, so no C/B rows):
- **U**: unit, no build tag, fake clock and fake confirmer
  (`go test ./internal/licensing/... ./cmd/atsap-api/...`).
- **I**: `//go:build integration`, on **`atsapbx_test` only**
  (`DATABASE_URL` and `ENGINE_DATABASE_URL` at `atsapbx_test`,
  `go test -tags integration -p 1`). Includes the real `atsap-api`
  assembly test in `api/cmd/atsap-api` (package `main`, the
  `admin_integration_test.go` pattern).
- **W**: wire (RPC over HTTP). Not used: no RPC or proto changes;
  `last_confirmed_at` is already on `GetLicenseStatus` (licensing.proto:98).
- **E**: Go e2e on the rig (`//go:build e2e`, `api/internal/pbx/e2e`).

Paths below are relative to `api/`. Packages: `licensing/application`
(package `application`), new `licensing/confirmer` (package `confirmer`),
`cmd/atsap-api` (package `main`).

Scenario count: **12** (modified requirement 10, added requirement 2).

**Existing tests this change rewrites** (they encode today's unconditional
touch and would contradict D1):
- `internal/licensing/application/service_test.go` : `TestVerifyDailyEntitlement`
  is replaced by the `TestVerifyDailyEntitlement_*` tests below (its
  "successful confirmation" subtest confirms with no confirmer).
- `internal/licensing/application/service_test.go` : `TestConfirmationFailureDoesNotAffectCallSetup`
  is kept, driven by a refusing fake confirmer instead of `failTouch`.

## licensing/entitlement-grace

### Requirement: Entitlement is confirmed on a schedule, never in the call path

| Scenario | Tier | Test (file : name) | Task |
|---|---|---|---|
| Confirmation runs on its own schedule | U | `internal/licensing/application/confirmation_test.go` : `TestVerifyDailyEntitlement_ConfirmedAdvancesLastConfirmed` (returns `StateValid`, `LastConfirmedAt == now`) | 1.2 |
| | I | `internal/licensing/postgres/store_integration_test.go` : `TestStore_TouchConfirmedMovesOnlyTheClock` (existing, stays green) | 1.2 |
| | I | `cmd/atsap-api/licensing_integration_test.go` : `TestLicensingWiring_BootConfirmationAdvancesLastConfirmed` | 1.4 |
| | E | `internal/pbx/e2e/console_apis_test.go` : `TestConsoleAPIs_LicenceConfirmedSinceBoot` (new; `GetLicenseStatus` is `LICENSE_STATE_VALID` with `lastConfirmedAt` within the last 25 h; adds `LastConfirmedAt` to `licenceStatus`) | 2.1 |
| A failed confirmation does not advance the last confirmed time | U | `internal/licensing/application/confirmation_test.go` : `TestVerifyDailyEntitlement_RefusedLeavesLastConfirmedAndWarns` (last confirmed 2 days ago; refusing fake; no error; `LastConfirmedAt` unchanged; one `WARN` record in a captured `slog` handler; state equals the elapsed-time state; subtest: a successful confirm whose touch fails also warns once) | 1.2 |
| An expired licence is not confirmed | U | `internal/licensing/confirmer/local_test.go` : `TestLocal_RefusesExpiredToken` | 1.1 |
| | U | `internal/licensing/application/confirmation_test.go` : `TestVerifyDailyEntitlement_ExpiredNotConfirmed` (real `confirmer.Local`, clock past expiry, `LastConfirmedAt` unchanged) | 1.2 |
| A tampered licence is not confirmed | U | `internal/licensing/confirmer/local_test.go` : `TestLocal_RefusesBadSignature`, `TestLocal_RefusesInstanceMismatch`, `TestLocal_ConfirmsValidToken` (control) | 1.1 |
| | U | `internal/licensing/application/confirmation_test.go` : `TestVerifyDailyEntitlement_TamperedNotConfirmed` (real `confirmer.Local`, stored token with a broken signature, `LastConfirmedAt` unchanged) | 1.2 |
| No licence means no confirmation | U | `internal/licensing/application/confirmation_test.go` : `TestVerifyDailyEntitlement_NoLicenceIsNoOp` (fake confirmer records zero calls; no touch); `worker_test.go` : `TestConfirmationWorker_NoLicenceIsNoOp` | 1.2, 1.3 |
| Confirmation runs at start | U | `internal/licensing/application/worker_test.go` : `TestConfirmationWorker_RunsOnceAtStart` (`Run` with a 1 h interval attempts before any tick) | 1.3 |
| | I | `cmd/atsap-api/licensing_integration_test.go` : `TestLicensingWiring_BootConfirmationAdvancesLastConfirmed` (seeds a licence confirmed 2 days ago, starts the app, polls `licensing_state.last_confirmed_at`) | 1.4 |
| A recent confirmation is not repeated | U | `internal/licensing/application/worker_test.go` : `TestConfirmationWorker_SkipsWhenConfirmedWithin24h`, `TestConfirmationWorker_ConfirmsWhenOlderThan24h` | 1.3 |
| The schedule stops with the installation | U | `internal/licensing/application/worker_test.go` : `TestConfirmationWorker_StopsOnCancel` (`Run` returns after cancel; fake records no further attempt) | 1.3 |
| An unreachable entitlement service does not affect calls | U | `internal/licensing/application/confirmation_test.go` : `TestConfirmationFailureDoesNotAffectCallSetup` (moved from `service_test.go`, rewritten with a refusing confirmer), `TestValidateCapacity_NeverCallsConfirmer` (reserve and release with a counting fake; zero calls) | 1.2 |
| A slow entitlement service does not affect calls | U | `internal/licensing/application/confirmation_test.go` : `TestValidateCapacity_DoesNotWaitOnBlockingConfirmer` (worker blocked inside `Confirm` until cancel; `ValidateCapacity` returns within a short deadline) | 1.2 |

### Requirement: The confirmer is selected by configuration and an unknown one refuses to start

| Scenario | Tier | Test (file : name) | Task |
|---|---|---|---|
| The local confirmer is the default | U | `cmd/atsap-api/licensing_test.go` : `TestNewConfirmer_DefaultsToLocal` (empty `LICENSING_CONFIRMER` and `local` both give `*confirmer.Local`) | 1.4 |
| | U | `internal/config/config_test.go` : `TestLoad_LicensingConfirmerDefaultsToLocal`, `TestLoad_Defaults` (`LicensingConfirmer: "local"`) | 1.4 |
| An unknown confirmer fails startup | U | `cmd/atsap-api/licensing_test.go` : `TestNewConfirmer_UnknownNameFails` (error names `local`) | 1.4 |
| | U | `internal/config/config_test.go` : `TestLoad_UnknownLicensingConfirmerFails` (error names `LICENSING_CONFIRMER` and `local`) | 1.4 |
| | I | `cmd/atsap-api/licensing_integration_test.go` : `TestLicensingWiring_UnknownConfirmerFailsStartup` (`newLicenseManager` refuses `remote`) | 1.4 |

## Gaps

- **E for the worker's 24 h cadence**: not proven on the rig; a day-long
  wait is not a test. U with a fake clock proves the cadence; I proves the
  boot run.
- **I/E for "calls do not wait on confirmation"**: proven at U only. An
  unreachable or hanging confirmer cannot be injected into the rig without
  a `remote` adapter (out of scope); the capacity path's I tests
  (`internal/licensing/postgres/capacity_integration_test.go`) stay green
  unchanged.
- **E for "unknown confirmer fails startup"**: restarting the rig's API
  with a bad env is a deploy test, not a Go e2e; U on `newConfirmer` plus
  the I assembly test cover it.
- **W**: no RPC or proto change in this change.
- **Fingerprint (3 of 5)**: pending, out of scope; no scenario.
- **Remote confirmer / loss of contact**: out of scope (D-102 trade-off).
