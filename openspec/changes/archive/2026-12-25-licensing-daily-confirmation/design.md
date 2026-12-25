# Design — licensing daily confirmation

Context: LLD-08 §3, §6 and §11.2; PRD AC-06.3–06.5; D-56. Owner-approved
2026-12-25.

## D1. Confirmation is a port; touching is conditional on it

```go
// licensing/ports
type EntitlementConfirmer interface {
    Confirm(ctx context.Context, instanceID, fingerprint string) error
}
```

`VerifyDailyEntitlement(ctx)`:

1. Read the entitlement. No licence (`StateSetup`) → return, no confirm,
   no touch.
2. Call `Confirm(ctx, instanceID, fingerprint)` with the stored token's
   instance and fingerprint.
3. Success → `store.TouchConfirmed(now)`, invalidate the cache, return
   `StateValid`.
4. Failure (or a failed touch) → log `Warn` and return the elapsed-time
   state unchanged. Not an error to the caller: grace is exactly for this.

State remains a function of elapsed time since the last success (the
existing requirement); attempts never change it.

**Rejected:** a scheduler calling today's method unchanged. It would
"confirm" an expired or tampered token every day.

## D2. The `local` adapter re-verifies what is stored

`licensing/confirmer.Local` loads the stored signed token and checks the
Ed25519 signature against the embedded vendor key and that it has not
expired at `now` (injected clock). Instance ID must match the token's.
The 3-of-5 fingerprint comparison is **pending**: it is added here when
hardware fingerprinting ships, not in this change.

**Trade-off:** until `remote` exists, grace ends only on expiry or tamper,
not on loss of contact. Recorded in D-102.

**Out of scope:** `remote`, an HTTP client to the vendor entitlement
service, behind the same port, in a later change.

## D3. Config selects the confirmer and refuses the unknown

`LICENSING_CONFIRMER` (default `local`). Any other value fails startup
with an error naming the accepted values, so a typo never silently runs
without confirmation.

## D4. The worker

```go
// licensing/application
type ConfirmationWorker struct { svc *Service; now func() time.Time; logger *slog.Logger }
func (w *ConfirmationWorker) RunOnce(ctx context.Context)
func (w *ConfirmationWorker) Run(ctx context.Context, interval time.Duration)
```

- As built (task 1.3), the worker depends on a narrow `ConfirmationTarget`
  interface (`Status` + `VerifyDailyEntitlement`, satisfied by `*Service`)
  rather than `*Service`, and takes its ticker through `WithTicker`. Both
  are test seams; behaviour is as below. It reads `last_confirmed_at` from
  `Status`, which comes from the verified stored row, never the display
  columns.
- `Run` calls `RunOnce` immediately (boot, after licence intake), then on
  a ticker (`interval` = 1 hour in main), following `OutboxWorker.Run`
  (`api/internal/postgres/outbox.go`): `select` on `ctx.Done()` and
  `ticker.C`, return on cancel.
- `RunOnce` calls `VerifyDailyEntitlement` only when `last_confirmed_at`
  is older than 24 hours; otherwise it does nothing. The hourly tick bounds
  the delay after a missed day to one hour.
- No cross-replica lock: two replicas confirming the same day both write
  the same kind of touch, and state depends on elapsed time only.
- Started in its own goroutine from `main.go`; no telephony code calls it
  and it holds no lock the capacity path takes (AC-06.3).

## D5. Testing

Fake clock and fake confirmer for U; the wiring test runs the real app
against `atsapbx_test` and proves a boot confirmation advances
`last_confirmed_at`. Plan in `coverage.md`.
