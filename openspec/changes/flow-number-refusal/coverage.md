# Coverage — flow-number-refusal (D-93)

Tiers: U unit, I integration (`atsapbx_test`, `-p 1`), W wire
(`api/internal/pbx/rpc/handler_test.go`), C console component, B Playwright
mocked (`console/e2e/*.spec.ts`), A UAT (`docs/uat/ivr-menu.md`). Files
marked *(new)* do not exist today. No E or R tier: no engine behaviour; the
real-API path is covered by I and W.

Scenario count: **3 added** in `specs/pbx-core/call-flows/spec.md`
(the existing scenarios of the modified requirement are unchanged and keep
their tests).

| Scenario | Tiers | Tests |
|---|---|---|
| A number already used is refused and named | U, I, W, C, B, A | U `TestCreateFlow_NumberTakenNamesKind` (flow and inbound cases) in `pbx/application/flows_test.go`; I `TestFlowStore_DuplicateNumberIsNumberTaken` (`flow_store_integration_test.go`); W `TestCreateFlow_NumberTakenDetail` (code ALREADY_EXISTS, fixed message, `NumberTaken` detail); C `AddFlowDialog shows a taken number on the Number field` (focus, aria-invalid, aria-describedby, input kept; fallback without detail); B `flows.spec.ts` "a taken number is named on the field" *(new case)* |
| Adding an inbound number on a flow's number is named | U, W, C | U `TestCreateInboundNumber_FlowNumberNamesFlow`; W `TestCreateInboundNumber_NumberTakenDetail`; C `AddInboundNumberDialog shows a taken number on the Number field` |
| A number used by another tenant is not disclosed | I, W | I `TestCreateFlow_NumberInOtherTenantIsAllowed` (two tenants, same number, RLS; `flows_integration_test.go`); W `TestNumberTaken_NeverNamesAnotherTenant` (detail and message contain only the caller's number and kind) |

## Gaps

- A: one real-browser step added to `docs/uat/ivr-menu.md` at task 1.3
  (no handset needed; no owner phones involved).
- The publish half of F-A (a missing prompt) is out of scope; stated in
  `proposal.md`.
