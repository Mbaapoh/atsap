# Tasks — licensing daily confirmation

Shift-left cadence (D-93, `docs/TESTING.md` §8). Each task is one
commit, test-first: `qa-engineer` writes the failing tests,
`implementer` makes them pass, `code-reviewer` approves, the main session
ticks, commits and pushes. Integration runs on `atsapbx_test` only. The
test plan is `coverage.md`.

## 0. Test plan

- [x] 0.1 `coverage.md`: every delta-spec scenario mapped to tiers (U/I/W/E) and named tests; gaps with reasons (qa-engineer)

## 1. Confirmation that confirms

- [x] 1.1 Port `EntitlementConfirmer` in `licensing/ports`; `local` adapter in `licensing/confirmer` re-verifying stored token signature, expiry and instance (fingerprint pending) — U
- [x] 1.2 `VerifyDailyEntitlement` calls `Confirm` before `TouchConfirmed` (D1): success advances, failure does not and warns, no licence is a no-op, expired is not confirmed — U with fake clock and confirmer
- [x] 1.3 `ConfirmationWorker`: runs at start, ticks, confirms only when older than 24 h, stops on cancel (D4) — U with fake clock
- [ ] 1.4 Wiring in `api/cmd/atsap-api`: `LICENSING_CONFIRMER` (default `local`, unknown fails startup), worker started after licence intake; wiring test proves the app schedules a confirmation and `last_confirmed_at` advances — W, I on `atsapbx_test` only

## 2. Change end

- [ ] 2.1 Change-end tiers: lint, unit, full integration on `atsapbx_test`, Go e2e including `TestConsoleAPIs_Licence`; results verbatim
- [ ] 2.2 Docs: D-102 in `docs/DECISIONS.md` (confirmer port, local-first, the expiry-or-tamper-only trade-off); LLD-08 §6 and §11.2 diagram; `docs/PROGRESS.md`; `docs/HANDOFF.md`; `make docs`
