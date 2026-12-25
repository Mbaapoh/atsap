# Proposal — flow-number-refusal

## Why

Finding F-A (console-review-fixes acceptance, 2025-12-25; PROGRESS gap):
adding a call flow on a number already in use is refused, but the console
shows only "Some details are not valid. Check them and try again." The
administrator is not told which field or why (principle 5, AC-10.9).

Today the refusal is real but mute. `CreateFlow` returns
`ports.ErrInboundNumberTaken` in two cases: an inbound number with the same
DID exists (application check, `flows.go`), or `ivr_flows` already has the
number (`UNIQUE (tenant_id, number)`, migration 0024, mapped in
`flow_store.go`). The RPC mapper answers with a bare error and the console
maps it to the generic "invalid" wording. The same gap exists the other way
round: `CreateInboundNumber` refuses a DID that is a flow
(`inbound.go`) and answers `AlreadyExists` with text only.

## What changes

- API: a refused number answers `ALREADY_EXISTS` with a fixed message and a
  typed `NumberTaken {number, used_by_kind}` detail, where `used_by_kind` is
  `flow` or `inbound_number`. Both `CreateFlow` and `CreateInboundNumber`
  use it. Same pattern as `FlowInUse` and `ExtensionInUse`
  (pbx-ivr-flow-graph D7).
- Console: the Add flow and Add inbound number dialogs read the detail with
  `findErrorDetails` and show it on the Number field: focused,
  `aria-invalid`, `aria-describedby`. The input is kept.
- Spec: the call-flows requirement "A DID can route through a time-based
  flow" gains the refusal scenarios (MODIFIED).

## Scope notes

- There is no rename or number-edit RPC today (`UpdateFlow` does not exist;
  `PublishFlow` never changes the number), so create is the only flow path
  that can take a number. Any future rename reuses this detail.
- The publish half of F-A (a missing menu prompt reading as the generic
  text) is a different field and cause. It stays a PROGRESS gap, not
  folded in here.
- No migration, no new dependency, no behaviour change in what is refused.

## Non-goals

No change to uniqueness rules; no cross-tenant number registry.
