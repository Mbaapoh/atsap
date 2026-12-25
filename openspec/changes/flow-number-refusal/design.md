# Design — flow-number-refusal

## D1. A typed detail on ALREADY_EXISTS, a fixed message

`CreateFlow` and `CreateInboundNumber` return
`connect.CodeAlreadyExists`, message `number is already in use`, and attach

```proto
// NumberTaken is the error detail on ALREADY_EXISTS when a flow or an
// inbound number is refused because the number is already used in the
// caller's own tenant.
message NumberTaken {
  string number = 1;        // the normalised number as the server compared it
  string used_by_kind = 2;  // "flow" or "inbound_number"
}
```

Why not `FAILED_PRECONDITION`: the request is not blocked by state the
caller can clear in the same call; it is a duplicate, and `ALREADY_EXISTS`
is what `CreateInboundNumber` and `CreateExtension` already answer. The
detail follows the `FlowInUse` pattern (a typed message, the text itself
names nothing). Rejected: a `google.rpc.BadRequest` field violation, because
the console already reads typed details through `findErrorDetails`.

## D2. Who is named, and no cross-tenant leak

Uniqueness is per tenant: `UNIQUE (tenant_id, number)` on `ivr_flows` (0024)
and on `inbound_numbers`, both under FORCE RLS. Every lookup the create path
makes runs inside `WithTenant`, so it can only ever see the caller's own
tenant. `NumberTaken` therefore only describes the caller's own data. A
number held by another tenant is not a conflict at create time (ingress
ambiguity is settled at carrier match, migration 0016/G7) and no new query
crosses tenants. A test pins this: a number used in tenant B creates in
tenant A, and no detail reaches A that mentions B.

`used_by_kind` is known where the refusal is raised: the application checks
(`flows.go` against inbound; `inbound.go` against flows) and the store's
unique violation (flow table: `flow`; inbound table: `inbound_number`).
`ports.ErrInboundNumberTaken` is replaced by a `*ports.NumberTakenError
{Number, UsedBy}` that still satisfies `errors.Is(err, ErrInboundNumberTaken)`
so existing callers keep working. The mapper uses `errors.As`.

## D3. Console

The adapter turns the detail into `NumberTaken` (class with `number`, `usedBy`),
as `FlowInUse` does in `features/flows/adapter.ts`. The dialog shows, on the
Number field, "That number is already used by a call flow." or "...by an
inbound number.", sets `aria-invalid` and `aria-describedby`, moves focus to
the field and keeps the input. With no detail (an old server) it falls back
to today's generic text. The wording is a console string, not server text.

## D4. Risks

Two creates racing on one number serialize on a per-tenant, per-number
advisory lock (`pg_advisory_xact_lock`, keyed `pbx.number:<tenant>:<number>`)
that both CreateFlow and CreateInboundNumber take before their taken-check;
the second then sees the first's row and gets the same named refusal. A
unique violation alone only covers one table (`ivr_flows` or
`inbound_numbers`); the lock covers both.
