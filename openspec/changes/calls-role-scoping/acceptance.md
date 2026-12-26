# Acceptance map: calls-role-scoping (D-93, D-94)

Authority: D-88 and D-92 (the role rule for call reads), living spec
`reporting/call-records` ("Agents see only their own records"),
identity/access-control ("indistinguishable from absent"),
console-apis-phase-a gap G2, PROGRESS gap R3. Verdicts start `pending`;
values at change end: `accepted`, `rejected (reason)`.

| # | Delta-spec scenario | Authority | Persona | How it is accepted | Verdict |
|---|---|---|---|---|---|
| V1 | An agent lists only the calls they took part in | D-88, call-records | Agent | Sign in as an agent who owns an extension with one call while a colleague has another; Call history shows only the agent's call, also with filters. Real console on the rig (R, then UAT walk). | pending |
| V2 | A supervisor or administrator lists the tenant's calls | D-88 | Supervisor, Tenant administrator | Same tenant, signed in as supervisor: both calls listed. | pending |
| V3 | An agent reads a call they took part in | D-88 | Agent | Public API with the agent's token: `GetCall` on their own call returns it (E). | pending |
| V4 | An agent's query for a colleague's call looks like a miss | D-88, access-control | Agent | `GetCall` on the colleague's call answers exactly what an unknown id answers (E, W). | pending |
| V5 | A supervisor reads any call of the tenant | D-88 | Supervisor | `GetCall` on either call returns it (E). | pending |
| V6 | The console's call history shows an agent only their calls | D-88, console brief §6 rule 6 | Agent | Call history and Overview say "Calls you took part in"; the empty state is in words; nothing hidden by the console decides access (C, B, R, UAT). | pending |

Owner question Q1 (design): in-flight calls stay in an agent's call
history (recommended). Flow catalogue check: no new flow.
