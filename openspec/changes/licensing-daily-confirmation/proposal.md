# Licensing daily confirmation: a confirmer port, a local adapter and the worker

## Why

Nothing calls `VerifyDailyEntitlement`
(`api/internal/licensing/application/service.go`), so `last_confirmed_at`
never advances after a key is applied and **every installation goes
Degraded seven days after activation** (AC-06.4/06.5 grace elapses).

A scheduler alone would not fix it honestly: the method today touches
`last_confirmed_at` unconditionally, without confirming anything. Wiring
it as-is would make the grace period meaningless, because a tampered or
expired token would be "confirmed" every day.

## What Changes

- A new port **`EntitlementConfirmer`** in `licensing/ports`:
  `Confirm(ctx, instanceID, fingerprint) error`.
- `VerifyDailyEntitlement` advances `last_confirmed_at` **only when
  `Confirm` succeeds**. On failure it logs a warning and the grace period
  continues; AC-06.4/06.5 are unchanged.
- One adapter, **`local`** (the default): it re-verifies the stored
  token's Ed25519 signature and expiry. The 3-of-5 hardware fingerprint
  check joins it once fingerprinting exists (pending, not in scope).
- Config **`LICENSING_CONFIRMER`** selects the confirmer (`local`, the
  default); an unknown value fails startup.
- A **confirmation worker** in `licensing/application`, wired in
  `api/cmd/atsap-api/main.go` on the `OutboxWorker.Run` ticker pattern:
  it runs once at boot after licence intake, then ticks hourly and
  confirms only when `last_confirmed_at` is older than 24 hours. It stops
  on context cancel. It is never on the call setup path (AC-06.3).

## Impact

- **Specs:** `licensing/entitlement-grace` (one modified requirement, one
  added).
- **Code:** `licensing/ports` (port), `licensing/confirmer` (local
  adapter), `licensing/application` (confirm-before-touch, worker),
  `cmd/atsap-api` (config and wiring). No migration, no RPC, no console
  change.
- **Decisions:** records D-102 (confirmer port, local-first, the
  trade-off below). Honours D-56 (verified-state caching) and AC-06.3.
- **Trade-off (owner-approved 2026-12-25):** until a `remote` adapter
  exists, the grace period ends only on expiry or tamper, never on loss of
  contact with the vendor. An offline installation with a valid,
  unexpired key stays Valid.
- **Out of scope:** the `remote` adapter (an HTTP client to the vendor
  entitlement service), hardware fingerprinting (3 of 5), a cross-replica
  lock (the touch is idempotent), console changes.
