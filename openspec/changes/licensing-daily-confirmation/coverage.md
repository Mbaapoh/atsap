# Coverage — licensing-daily-confirmation

Propose-time test plan (D-93, `docs/TESTING.md` §8). Every `#### Scenario`
in this change's delta spec is mapped to the tier(s) that prove it and the
test each tier will contain. Tests are written red before the task that
makes them pass; the test name is the contract.

**Tiers** (Go-only change; no console tier is touched):
- **U**: unit, fake clock and fake confirmer (`go test ./internal/licensing/...`).
- **I**: integration on **`atsapbx_test` only** (`mise exec -- make test`
  with `DATABASE_URL` pointing at `atsapbx_test`).
- **W**: wiring, the real `atsap-api` assembly (`api/cmd/atsap-api`) against `atsapbx_test`.
- **E**: Go e2e on the rig (`api/internal/pbx/e2e`).

Scenario count: **12** (modified requirement 10, added requirement 2).

## licensing/entitlement-grace

### Requirement: Entitlement is confirmed on a schedule, never in the call path

| Scenario | Tier | Test (file : name) | Task |
|---|---|---|---|
| Confirmation runs on its own schedule | U | `api/internal/licensing/application/service_test.go` : `TestVerifyDailyEntitlement_ConfirmedAdvancesLastConfirmed` | 1.2 |
| | W/I | `api/cmd/atsap-api/licensing_integration_test.go` : `TestLicensingWiring_BootConfirmationAdvancesLastConfirmed` | 1.4 |
| | E | `api/internal/pbx/e2e/console_apis_test.go` : `TestConsoleAPIs_Licence` (status stays Valid with a recent last-confirmed time) | 2.1 |
| A failed confirmation does not advance the last confirmed time | U | `service_test.go` : `TestVerifyDailyEntitlement_RefusedLeavesLastConfirmedAndWarns` | 1.2 |
| An expired licence is not confirmed | U | `api/internal/licensing/confirmer/local_test.go` : `TestLocal_RefusesExpiredToken`; `service_test.go` : `TestVerifyDailyEntitlement_ExpiredNotConfirmed` | 1.1, 1.2 |
| A tampered licence is not confirmed | U | `local_test.go` : `TestLocal_RefusesBadSignature`, `TestLocal_RefusesInstanceMismatch` | 1.1 |
| No licence means no confirmation | U | `service_test.go` : `TestVerifyDailyEntitlement_NoLicenceIsNoOp` (fake confirmer records zero calls) | 1.2 |
| Confirmation runs at start | U | `api/internal/licensing/application/worker_test.go` : `TestConfirmationWorker_RunsOnceAtStart` | 1.3 |
| | W/I | `TestLicensingWiring_BootConfirmationAdvancesLastConfirmed` (seeds a licence confirmed 2 days ago, starts the app, polls `licensing_state.last_confirmed_at`) | 1.4 |
| A recent confirmation is not repeated | U | `worker_test.go` : `TestConfirmationWorker_SkipsWhenConfirmedWithin24h`, `TestConfirmationWorker_ConfirmsWhenOlderThan24h` | 1.3 |
| The schedule stops with the installation | U | `worker_test.go` : `TestConfirmationWorker_StopsOnCancel` | 1.3 |
| An unreachable entitlement service does not affect calls | U | existing `api/internal/licensing/application/service_test.go` capacity tests stay green with a confirmer that always fails; `TestValidateCapacity_NeverCallsConfirmer` | 1.2 |
| A slow entitlement service does not affect calls | U | `service_test.go` : `TestValidateCapacity_DoesNotWaitOnBlockingConfirmer` (confirmer blocks until cancel; capacity check returns) | 1.2 |

### Requirement: The confirmer is selected by configuration and an unknown one refuses to start

| Scenario | Tier | Test (file : name) | Task |
|---|---|---|---|
| The local confirmer is the default | U | `api/cmd/atsap-api/licensing_test.go` : `TestNewConfirmer_DefaultsToLocal` | 1.4 |
| An unknown confirmer fails startup | U | `licensing_test.go` : `TestNewConfirmer_UnknownNameFails` (error names `local`) | 1.4 |

## Gaps

- **E for the worker's 24 h cadence**: not proven on the rig; a day-long
  wait is not a test. U with a fake clock proves the cadence; W proves the
  boot run.
- **Fingerprint (3 of 5)**: pending, out of scope; no scenario.
- **Remote confirmer / loss of contact**: out of scope (D-102 trade-off).
