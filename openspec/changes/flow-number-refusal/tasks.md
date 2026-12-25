# Tasks — flow-number-refusal

Shift-left cadence (D-93, `docs/TESTING.md` §8): one task is one commit,
tests written red first by `qa-engineer`, `implementer`, then
`code-reviewer`. Tiers: U unit, I integration (`atsapbx_test`), W wire,
C console component, B Playwright mocked, A UAT. Test plan: `coverage.md`.

## 0. Test plan

- [x] 0.1 `coverage.md` and `acceptance.md` reviewed; every delta scenario mapped to tiers and named tests (qa-engineer, product-owner)

## 1. Slice: a refused number is named

- [x] 1.1 API: `NumberTaken` proto and OpenAPI/TS regeneration; `*ports.NumberTakenError` from `CreateFlow` (inbound or flow conflict) and `CreateInboundNumber` (flow conflict); mapper sets `ALREADY_EXISTS`, fixed message and detail; no cross-tenant disclosure — W, I, U
- [x] 1.2 Console: Add flow and Add inbound number dialogs show the refusal on the Number field (focus, `aria-invalid`, `aria-describedby`, input kept) via `findErrorDetails`; fallback to generic text without a detail — C, B
- [ ] 1.3 Change end: full Go I on `atsapbx_test`, `make console-check`, `make quality`, `make coverage-ratchet`; `docs/API.md` documents `NumberTaken`; PROGRESS gap F-A (create half) closed and publish half restated; `docs/uat/ivr-menu.md` step added; `make docs`, `openspec validate --specs --strict` — A
