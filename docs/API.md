# API Surface

The living inventory of what AtsaPBX exposes over the wire, what it
deliberately does not, and what each upcoming LLD will add.

**This file is updated by the change that changes the surface — not
afterwards.** `scripts/check-docs.sh` fails if an RPC exists in
`api/proto/**` and is not listed in §1 here, so the two cannot drift.

**The rule (D-43):** a capability gets an RPC in the change that builds
it when it has a named R1.0 consumer — the partner portal (EPIC-10), a
partner developer (US-05.1), or a test harness. Otherwise it stays a Go
port and the change records why. "Reachable in principle" is not
API-first; in-process Go calls are not an API.

Transport is ConnectRPC over HTTP (D-33), so every RPC below is callable
as gRPC, gRPC-Web, or plain HTTP+JSON at
`POST /<package>.<Service>/<Method>`.

---

## 1. Exposed today

| RPC | Service | Landed in | Consumer |
|---|---|---|---|
| `GetCall` | `atsapbx.v1.TelephonyService` | `telephony-core-originate-bridge-hangup` (LLD-01); widened by `console-call-session` | The console's live call session and the e2e harness. Reports state, participants, `started_at`, `answered_at`, `ended_at` and `termination_reason`; the end fields are unset while the call is in flight, and no engine identifier is returned. Role-scoped (`calls-role-scoping`): a membership without administrator or supervisor role reads only a call it took part in; any other call, an unknown id and another tenant's id all answer `NotFound` "call not found" |
| `AuthenticateUser` | `atsapbx.v1.IdentityService` | `identity-api` | **Deprecated for people** since `identity-accounts-and-sessions`: machines and harnesses; `username` is read as the email; no session; throttled |
| `ProvisionTenant` | `atsapbx.v1.IdentityService` | `identity-api` | EPIC-01 admin stories; the portal's first screens |
| `ProvisionPrincipal` | `atsapbx.v1.IdentityService` | `identity-api`; by email since `identity-accounts-and-sessions` | Console users screen (A2): adds a person by email; a new person without a password is invited; the response never reveals an existing account (D-61). Its `invitation` field says whether the invitation is emailed, not needed (a password was given) or not sent because no mail server is configured (`INVITATION_DELIVERY_MAIL_NOT_CONFIGURED`: set a password instead). It follows the request and the mail settings only, so it reveals nothing about the person |
| `SetTenantStatus` | `atsapbx.v1.IdentityService` | `identity-api` | AC-01.7 — suspend is a console action |
| `GetTenantTimeZone`, `SetTenantTimeZone` | `atsapbx.v1.IdentityService` | `pbx-ivr-flow-graph` (design D4) | Console schedules screen: the tenant's IANA time zone (`UTC` until set), which a schedule saved without one takes. Setting it needs the tenant administrator (`tenant.timezone.set`) and is audited; reading it is a tenant read. An unknown name, `Local` or an empty one is `INVALID_ARGUMENT`; schedules already saved keep their own zone |
| `SetPrincipalStatus` | `atsapbx.v1.IdentityService` | `identity-api` | AC-01.5 — disable is a console action |
| `GrantRole` | `atsapbx.v1.IdentityService` | `identity-api` | EPIC-01 RBAC management |
| `IssueApiKey` | `atsapbx.v1.IdentityService` | `identity-api` | Partner key self-service (US-05.1) |
| `RevokeApiKey` | `atsapbx.v1.IdentityService` | `identity-api` | Partner key self-service (US-05.1) |
| `ListAudit` | `atsapbx.v1.IdentityService` | `identity-api` | Audit review and compliance export (AC-01.3) |
| `ListPrincipals` | `atsapbx.v1.IdentityService` | `console-apis-phase-a` | Console users screen (flow A2): users with status and role bindings, never a credential |
| `RevokeRole` | `atsapbx.v1.IdentityService` | `console-apis-phase-a` | Console roles screen (A2); same authority as `GrantRole`; the last tenant administrator cannot be revoked |
| `ListCallRecords` | `atsapbx.v1.ReportingService` | `pbx-reporting` (LLD-09, D-88) | Terminated calls with participant attribution, duration and usage seconds; agents are narrowed to their own records |
| `ExportCallRecords` | `atsapbx.v1.ReportingService` | `pbx-reporting` (LLD-09, D-88) | CSV export of the same records; the export is audited |
| `ListCalls` | `atsapbx.v1.TelephonyService` | `console-apis-phase-a` | Console call history (A5): newest first, filtered, paged; no engine identifiers. Role-scoped (`calls-role-scoping`): administrators and supervisors list the tenant; any other role lists only the calls it took part in, in-flight calls included, and no request field can name another participant |
| `GetLicenseStatus` | `atsapbx.v1.LicensingService` | `console-apis-phase-a` (LLD-08 §6); conditions since `licensing-status-conditions` | Console header and licence screen (A1); any authenticated caller. Reports the PRD §11.2 `condition` (one headline, server precedence), `tier` and `capacity` level as well as `state`; clients show them, never derive them (D-70) |
| `ApplyLicenseKey` | `atsapbx.v1.LicensingService` | `console-apis-phase-a` (LLD-08 §6) | Licence activation (A1, EPIC-06); system scope; no restart; the token is never echoed |
| `ResetPrincipalPassword` | `atsapbx.v1.IdentityService` | `identity-accounts-and-sessions` (LLD-02 rev 2) | Console users screen: administrator reset; the member must change it at next sign-in; a shared person needs system scope (D-64) |
| `SetUserStatus` | `atsapbx.v1.IdentityService` | `identity-accounts-and-sessions` | Operator console: disable a person in every tenant at once; system scope only (D-61) |
| `GetSignUpSettings` | `atsapbx.v1.IdentityService` | `self-signup-google` (D-111) | Operator console, Settings → Sign-up: the installation's self sign-up settings with an etag; platform administrators only. `UNIMPLEMENTED` until task 1.4 |
| `UpdateSignUpSettings` | `atsapbx.v1.IdentityService` | `self-signup-google` (D-111) | Operator console: replaces the settings when the etag is current (`ABORTED` when stale); sign-up cannot be on without terms. Audited. `UNIMPLEMENTED` until task 1.4 |
| `ListTrials` | `atsapbx.v1.IdentityService` | `self-signup-google` (D-111) | Operator console, Trials: a page of trials across tenants (soonest end first) with state, end, limits, extensions used, outbound approval, administrator email and etag; a state filter; the purge-due count. Platform administrators only (system scope); anyone else `PERMISSION_DENIED` |
| `ApproveTrialOutbound` | `atsapbx.v1.IdentityService` | `self-signup-google` (D-111) | Operator console: lets an active or expired trial call national and international numbers; by `tenant_id` with the etag (`ABORTED` when stale). Audited. Platform administrators only |
| `ExtendTrial` | `atsapbx.v1.IdentityService` | `self-signup-google` (D-111) | Operator console: extends a trial by 1 to 30 days ("Extend by 1 to 30 days" otherwise) and reactivates an expired or purge-due one; etag. Audited. Platform administrators only |
| `EndTrial` | `atsapbx.v1.IdentityService` | `self-signup-google` (D-111) | Operator console: ends an active trial now and suspends the tenant; calls in progress continue; etag. Audited. Platform administrators only |
| `ConvertTrial` | `atsapbx.v1.IdentityService` | `self-signup-google` (D-111) | Operator console: makes a trial a normal tenant with no end or trial limits; data unchanged; etag. A converted trial refuses every trial action. Audited. Platform administrators only |
| `DiscoverSignIn` | `atsapbx.v1.AuthService` | `identity-accounts-and-sessions` | Console sign-in, step 1: how an email signs in; the same answer for unknown emails (D-63) |
| `SignIn` | `atsapbx.v1.AuthService` | `identity-accounts-and-sessions` | Console sign-in: a session, the refresh cookie, an access token and the person's memberships; throttled (D-62, D-64) |
| `RefreshSession` | `atsapbx.v1.AuthService` | `identity-accounts-and-sessions` | Console session keep-alive and tenant switch; authenticated by the refresh cookie; a replay revokes the session |
| `SignOut` | `atsapbx.v1.AuthService` | `identity-accounts-and-sessions` | Console sign-out; access ends on the next request |
| `ChangePassword` | `atsapbx.v1.AuthService` | `identity-accounts-and-sessions` | Console account screen; ends the person's other sessions; the one call a must-change token may make besides `SignOut` |
| `RequestPasswordReset` | `atsapbx.v1.AuthService` | `identity-accounts-and-sessions` | Console "forgot password": a single-use emailed link; the same answer for every email |
| `CompletePasswordReset` | `atsapbx.v1.AuthService` | `identity-accounts-and-sessions` | Console reset and invitation pages: redeems the link and ends every session. An unusable link and an out-of-bounds password are both `INVALID_ARGUMENT`; check the length (8–64 code points) first |
| `GetSignInOptions` | `atsapbx.v1.AuthService` | `identity-oidc-google` | Public: installation-wide sign-in methods, `googleEnabled` and (since `self-signup-google`) `signupEnabled` with the terms URL and version, shown before an email is typed (D-67, D-111) |
| `BeginGoogleSignIn` | `atsapbx.v1.AuthService` | `identity-oidc-google` | Public: returns the Google redirect URL; an optional invitation secret lets the callback accept an invitation (D-67) |
| `CompleteGoogleSignIn` | `atsapbx.v1.AuthService` | `identity-oidc-google` | Public: verifies the callback and starts the linked person's session; an unlinked account is refused like a wrong password |
| `BeginGoogleLink` | `atsapbx.v1.AuthService` | `identity-oidc-google` | Authenticated: starts linking Google after re-entering the current password (D-67) |
| `CompleteGoogleLink` | `atsapbx.v1.AuthService` | `identity-oidc-google` | Authenticated: completes the link and returns the linked email |
| `GetGoogleLink` | `atsapbx.v1.AuthService` | `fix/account-google-link` | Authenticated, the caller only: whether a Google account is linked, its email, when it was linked, and whether the person has a password. |
| `UnlinkGoogle` | `atsapbx.v1.AuthService` | `fix/account-google-link` | Authenticated, the caller only: removes the Google link after re-entering the current password, throttled like sign-in. Refused (`failed_precondition`) when the person has no password, since Google is then their only way in. Audited, with a `google.unlinked` authentication event. |
| `BeginGoogleSignUp` | `atsapbx.v1.AuthService` | `self-signup-google` (D-111) | Public: checks the company name, the accepted terms version, the throttles and the licence, then returns the Google redirect URL; `CompleteGoogleSignIn` finishes it. Refusals carry a `SignUpRefusal` detail. `UNIMPLEMENTED` until task 1.4 |
| `CreateExtension` | `atsapbx.v1.PbxService` | `pbx-extensions-projection` (LLD-03) | Console extensions screen; the only response carrying a generated secret |
| `GetExtension` | `atsapbx.v1.PbxService` | `pbx-extensions-projection` (LLD-03) | Console extension detail, with live registration state |
| `ListExtensions` | `atsapbx.v1.PbxService` | `pbx-extensions-projection` (LLD-03) | Console extensions list (flow A3) |
| `UpdateExtension` | `atsapbx.v1.PbxService` | `pbx-extensions-projection` (LLD-03) | Console rename, device-type and outbound-class change |
| `CreateFlow` | `atsapbx.v1.PbxService` | `pbx-ivr-routing` (D-89); `pbx-ivr-flow-graph` (design D1, D5) | Creates a DID flow and its first published revision, sent as a `graph` (or the deprecated v1 `config`, translated into its graph; exactly one); the DID cannot also be a direct inbound number. Refused as `PublishFlow` is |
| `GetFlow`, `ListFlows` | `atsapbx.v1.PbxService` | `pbx-ivr-routing` (D-89); `pbx-ivr-flow-graph` (design D1, D5) | Reads flows and their active revision as a `graph` (entry and nodes: schedule, menu, play, goto, hangup); a revision stored as v1 is answered as its converted graph. The deprecated `config` is set only for a revision stored with its v1 form (a v1 row, or a revision published from a v1 `config`, kept until the console publishes graphs), and unset for a revision published as a graph |
| `PublishFlow`, `RollbackFlow` | `atsapbx.v1.PbxService` | `pbx-ivr-routing` (D-89); `pbx-ivr-flow-graph` (design D1, D2, D5, D6); `pbx-voicemail` (task 3.0c); `ivr-menu-shortcuts` (D-104) | Appends an immutable revision, sent as a `graph` (or the deprecated v1 `config`, accepted for one release and translated into its graph; exactly one), or activates an older one; both audited. Publish and rollback run the same validation: a refusal is `INVALID_ARGUMENT` reading `invalid input: node "<id>": <cause>`, naming the caller's own node (a destination kind unknown or not yet available, an unreachable node or dead end, a cycle without input, menus too deep, an invalid `direct_dial_allow` entry, a missing or another tenant's extension, flow, schedule, queue or mailbox, a disabled mailbox, an external number the outbound policy blocks). Enabled `FlowDestination` kinds: `extension`, `flow`, `queue` (`{"queue_id": "<uuid>", "priority": 0-9}`), `voicemail` (`{"mailbox_id": "<uuid>"}`), `voicemail_main` (empty ref), `external` (E.164), `hangup` (empty ref). A menu node carries `prompt`, `timeout_seconds` (1-60), `retries` (0-5, re-prompts before the `no_input`/`invalid` fallback), `options` (keys `0`-`9`, `*`, `#`), `direct_dial` (a caller may key an extension number) and optional `direct_dial_allow` (up to 64 single numbers `^[0-9]{1,16}$` or same-length ascending inclusive ranges `start-end`; validated even when `direct_dial` is `false`; empty allows every tenant extension). A flow the caller cannot see is `NOT_FOUND` |
| `DeleteFlow`, `ListFlowVersions` | `atsapbx.v1.PbxService` | `pbx-ivr-routing` (D-89); `pbx-ivr-flow-graph` (design D5) | Removes a flow or lists its published revisions, each with its `graph` (and the deprecated `config` as `GetFlow` answers it) |
| `ListHolidays`, `AddHoliday`, `DeleteHoliday` | `atsapbx.v1.PbxService` | `pbx-ivr-routing` (D-89) | The tenant's closed-day calendar, always taking the closed branch |
| `CreateSchedule`, `GetSchedule`, `ListSchedules`, `UpdateSchedule`, `DeleteSchedule` | `atsapbx.v1.PbxService` | `pbx-ivr-flow-graph` (design D4) | Console schedules screen: weekly ranges (`weekday` 0 = Sunday, minutes local to the schedule's IANA `time_zone`; an end before the start crosses midnight) that a flow's schedule node evaluates at call time. An empty zone takes the tenant's; an invalid one is `INVALID_ARGUMENT` naming the field. Authorized as managing flows; every change audited. A deleted schedule answers closed in any revision still naming it |
| `SetScheduleOverride` | `atsapbx.v1.PbxService` | `pbx-ivr-flow-graph` (design D4) | Forces a schedule `OPEN` or `CLOSED`, or `OPEN_UNTIL_NEXT` / `CLOSED_UNTIL_NEXT`, which clear at the next scheduled transition reported in `override_until`; `NONE` clears it and `UNSPECIFIED` is refused. Every set and clear is audited with the actor; a caller without flow management is `PERMISSION_DENIED` |
| `AssignExtension` | `atsapbx.v1.PbxService` | `pbx-extension-ownership` (D-65, D-87) | Makes an active membership the extension's owner; one owner per extension, several extensions per person |
| `UnassignExtension` | `atsapbx.v1.PbxService` | `pbx-extension-ownership` (D-65, D-87) | Removes the owner; unassigned lines still work |
| `DeleteExtension` | `atsapbx.v1.PbxService` | `pbx-extensions-projection` (LLD-03) | Console deprovisioning |
| `RegenerateSecret` | `atsapbx.v1.PbxService` | `pbx-extensions-projection` (LLD-03) | Credential rotation; the second and last place a secret appears |
| `GetSipRegistrar` | `atsapbx.v1.PbxService` | `pbx-sip-registrar-settings` (LLD-03); widened by `console-browser-phone` and `pbx-turn-media` | Console extension credential panel and browser phone: where a phone registers (host, port, transport), the WebRTC signalling URL, and STUN/TURN servers when configured; authorized as reading extensions |
| `GetOutboundPolicy` | `atsapbx.v1.PbxService` | `pbx-fraud-guard` (D-85) | Tenant spend caps, blocked prefixes, anomaly settings and suspension state |
| `UpdateOutboundPolicy` | `atsapbx.v1.PbxService` | `pbx-fraud-guard` (D-85) | Sets the guard; suspension is preserved until `ResumeOutbound` |
| `ResumeOutbound` | `atsapbx.v1.PbxService` | `pbx-fraud-guard` (D-85) | Clears an automatic or manual outbound suspension |
| `CreateTrunk` | `atsapbx.v1.PbxService` | `pbx-trunks-routes` (LLD-03) | Console trunks screen (flow A4); accepts the carrier secret, never returns it; optional `inbound_addresses` (D-76); refuses hosts that cannot be a carrier |
| `ListTrunks` | `atsapbx.v1.PbxService` | `pbx-trunks-routes` (LLD-03) | Console trunks list, with observed health |
| `UpdateTrunk` | `atsapbx.v1.PbxService` | `pbx-trunks-routes` (LLD-03) | Console trunk edit; optional replacement secret, health not an input |
| `DeleteTrunk` | `atsapbx.v1.PbxService` | `pbx-trunks-routes` (LLD-03) | Console carrier removal; takes the trunk's routes with it |
| `CreateRoute` | `atsapbx.v1.PbxService` | `pbx-trunks-routes` (LLD-03) | Console outbound routing (flow A4) |
| `ListRoutes` | `atsapbx.v1.PbxService` | `pbx-trunks-routes` (LLD-03) | Console outbound routing table |
| `DeleteRoute` | `atsapbx.v1.PbxService` | `pbx-trunks-routes` (LLD-03) | Console outbound routing |
| `PlaceCall` | `atsapbx.v1.PbxService` | `pbx-call-placement` (LLD-03) | The console Call-history action, the UAT harness (BRD §16) and the Phase B agent UI. Rings the caller's extension first and the destination only after it answers; an unanswered caller ends with `caller_no_answer` and the destination is never rung |
| `HangupCall` | `atsapbx.v1.PbxService` | `pbx-call-placement` (LLD-03) | Ends a call placed with `PlaceCall`; idempotent |
| `SetEmergencyProfile` | `atsapbx.v1.PbxService` | `pbx-inbound-and-emergency` (LLD-03) | Console emergency-country setting; catalogue numbers join 112 from the next call on |
| `GetEmergencyProfile` | `atsapbx.v1.PbxService` | `pbx-inbound-and-emergency` (LLD-03) | Console emergency view: country, flags, effective numbers marked built-in or own |
| `CreateEmergencyNumber` | `atsapbx.v1.PbxService` | `pbx-inbound-and-emergency` (LLD-03) | Console tenant addition to its emergency set |
| `ListEmergencyNumbers` | `atsapbx.v1.PbxService` | `pbx-inbound-and-emergency` (LLD-03) | Console effective emergency set |
| `DeleteEmergencyNumber` | `atsapbx.v1.PbxService` | `pbx-inbound-and-emergency` (LLD-03) | Console removal of a tenant addition; built-ins refused |
| `CreateInboundNumber` | `atsapbx.v1.PbxService` | `pbx-inbound-and-emergency` (LLD-03) | Console DID assignment: a carrier call to the number rings the extension |
| `ListInboundNumbers` | `atsapbx.v1.PbxService` | `pbx-inbound-and-emergency` (LLD-03) | Console DID list |
| `DeleteInboundNumber` | `atsapbx.v1.PbxService` | `pbx-inbound-and-emergency` (LLD-03) | Console DID release |
| `LoginAgent`, `LogoutAgent`, `SetAgentState`, `FinishWrapUp`, `GetMyAgent` | `atsapbx.v1.PbxService` | `pbx-queues` (LLD-03 §3.1.1; design D1, D9, D10). Implemented (task 1.5); `UNAVAILABLE` "Agent state can't be changed right now; calls are not affected" when the state store is down | Console Agent page (`/agent`): one state across all queues (`AgentState`: `LOGGED_OUT`, `READY`, `RESERVED`, `BUSY`, `WRAP_UP`, `NOT_READY` with a reason). Login at an owned extension with a registered device; `NOT_READY` needs an enabled tenant reason; logout or `NOT_READY` during a call is returned as `pending_state` and never ends the call (INV-03). A tenant administrator (`pbx.agent.manage`) may force another agent logged out or `NOT_READY`, never `READY` (audited). Refusals carry the LLD-03 console texts: `FAILED_PRECONDITION` "You are not in any queue" / "Extension 1001 has no phone connected" / "You are logged out" / "You are on a call" / "You are not in wrap-up"; `ALREADY_EXISTS` "Extension 1001 is in use by Ana Ndip"; `INVALID_ARGUMENT` "Choose a reason from the list" (and a state other than `READY`/`NOT_READY`); `PERMISSION_DENIED`; `NOT_FOUND` for another tenant's or a missing agent; `ABORTED` "The agent's state changed; refresh" on an `expected_version` mismatch. `Agent` names the extension by number, never an engine identifier |
| `ListReasonCodes`, `UpsertReasonCode`, `DisableReasonCode`, `UpdateAgentSettings`, `GetAgentSettings` | `atsapbx.v1.PbxService` | `pbx-queues` (LLD-03 §3.1.1 catalogue and item 8). Implemented (task 1.5) | Reason codes under Queues settings and the Agent page's reason list. Any member lists codes (`include_system` adds the fixed lower-case system reasons); writing needs `pbx.queue.write` and is audited. A code is disabled, never deleted. Refusals: `INVALID_ARGUMENT` "Use capital letters, digits and _"; `ALREADY_EXISTS` "Digits 2 are used by LUNCH"; `RESOURCE_EXHAUSTED` "A tenant can have 30 reason codes"; `FAILED_PRECONDITION` "System reasons can't be changed". `GetAgentSettings` reads the policy (`pbx.queue.read` or `pbx.queue.write`). Settings: `login_state` (`READY` or `NOT_READY`; `UNSPECIFIED` refused) and `offline_grace_seconds` (15-600); the defaults (`READY`, 60) until first saved |
| `CreateQueue`, `UpdateQueue`, `GetQueue`, `ListQueues`, `DeleteQueue` | `atsapbx.v1.PbxService` | `pbx-queues` (LLD-03 §3.3 item 7; design D3, D9). Contract frozen (task 2.0c); implemented (task 2.5) | Console Queues screen (`/queues`). Reading needs `pbx.queue.read` (or `pbx.queue.write`), writing `pbx.queue.write`; every write audited. `QueueSettings` is the complete configuration (a zero is a value): name, optional display-only number, `QueueStrategy` (`RING_ALL`, `LONGEST_IDLE`, `ROUND_ROBIN`, `FEWEST_CALLS`, `LINEAR`, `RANDOM`; `UNSPECIFIED` refused), ring, retry, wrap-up, autopause, maximum wait and maximum callers, join and leave rules, the required overflow and optional no-agents and full destinations (`FlowDestination`: `extension`, `flow`, `external`, `hangup`, `queue` or `voicemail` with `{"mailbox_id": "<uuid>"}`), announcements and prompts, reporting thresholds, `enabled`. `Queue` adds `member_count` and an opaque `etag`; `UpdateQueue` replaces the settings only when the `etag` is current. `GetQueue` also returns the members by position. Refusals: `INVALID_ARGUMENT` "Choose where calls go after the maximum wait" and range texts naming the field ("Announcements every 20 s are too frequent (30-600)"); `FAILED_PRECONDITION` "A queue can't overflow to itself" / "These queues overflow into each other"; `ALREADY_EXISTS` "A queue called Support exists"; `RESOURCE_EXHAUSTED` "A tenant can have 200 queues"; `ABORTED` "Someone else changed this queue; reload" (stale `etag`); `DeleteQueue` `FAILED_PRECONDITION` with a `QueueInUse` detail: "queue is entered by an active IVR flow" (the flows that enter it), else "3 callers are waiting" (with the count), else "Other queues send callers here" (the other queues that send callers to it); see the in-use table under Errors; `NOT_FOUND` "No such queue" for a missing or another tenant's queue alike |
| `AddQueueMember`, `UpdateQueueMember`, `RemoveQueueMember` | `atsapbx.v1.PbxService` | `pbx-queues` (LLD-03 §3.3 item 7; design D3). Contract frozen (task 2.0c); implemented (task 2.5) | Queue members with position (1-500, unique in the queue), penalty (0-9) and `enabled`; `pbx.queue.write` (an `enabled` change alone also `pbx.agent.manage`), audited. Adding creates the member's agent profile (`LOGGED_OUT`). Removing never ends a call in progress. Refusals: `NOT_FOUND` "No such queue" / "No such user" / "No such member" (another tenant's alike); `FAILED_PRECONDITION` "Ana Ndip has no extension"; `ALREADY_EXISTS` "Ana Ndip is already in this queue" / "Position 2 is taken"; `RESOURCE_EXHAUSTED` "A queue can have 500 members". `GetMyAgentResponse.queues` (field 2, `AgentQueue`) lists the agent's member queues with the callers waiting in each (implemented; shown as "Your queues" on the Agent page) |
| `GetQueueLive` | `atsapbx.v1.PbxService` | `pbx-queues` (LLD-03 §3.3.4 subset; design D8). Contract frozen (task 5.0c); implemented (task 5.1) | Status panel on the Queues screen, polled every 5 s with "updated N s ago" (no stream; `StreamQueueLive` is `pbx-supervision`'s). Needs `pbx.queue.read` (or `pbx.queue.write`); not offered to agents. `queue_ids` (at most 200; empty: every queue of the tenant) → one `QueueSnapshot` per queue by name: `generated_at`, `waiting` (callers holding, not yet connected), `longest_wait_ms`, `agents_by_state` (`QueueAgentCounts`), `entries` by position (`entry_id`, `position`, `waited_ms`, `caller_number` as received or empty when withheld, `status` `WAITING`/`OFFERED`, `priority` 0-9) and `agents` by member position (`principal_id`, `display_name`, `state`, reason, `state_since`, `pending_state`, membership `enabled`). No engine identifier and no "today" figures. Refusals: `PERMISSION_DENIED` without `pbx.queue.read`; `NOT_FOUND` "No such queue" for a missing or another tenant's queue alike; `INVALID_ARGUMENT` for a malformed id or more than 200 ids |
| `ListMailboxes`, `GetMailbox`, `UpdateMailbox` | `atsapbx.v1.PbxService` | `pbx-voicemail` (LLD-03 §3.4 item 7; design D2, D9, D10). Contract frozen (task 1.0c); answers `UNIMPLEMENTED` until task 1.4 | Console Voicemail page (`/voicemail`: the owner's mailbox settings) and the administrators' mailbox list with its edit dialog. One mailbox per extension, created and deleted with it, numbered as the extension; no shared mailboxes. The extension's owner (`pbx.self.voicemail`, AGENT and SUPERVISOR) sees and edits their own mailbox; `pbx.voicemail.read_any` (TENANT_ADMIN) lists and reads every mailbox, `pbx.voicemail.write` (TENANT_ADMIN) changes every field; every write audited. `ListMailboxes` (`limit` default 50, at most 200, `offset`; `owned_only` narrows an administrator's list to the caller's own) returns `Mailbox` by number: `mailbox_id`, `extension_id`, `extension_number`, `name`, `enabled`, `notify_email` (empty: the owner's sign-in email), `max_messages` (10-1000, default 100), `max_message_seconds` (10-600, default 180), `new_count`, `saved_count`, `greetings` (`unavailable`, `busy`, `name`, `temporary` flags), `pin_set`, `pin_locked`, `owner_principal_id`, `owner_display_name`. Never a PIN or hash, stored object, media file or engine endpoint. `UpdateMailbox` changes only the fields present (`optional`); the owner may send `notify_email` only. Refusals: `NOT_FOUND` "Mailbox not found" (missing, another tenant's, or not the caller's own without `read_any`); `PERMISSION_DENIED` when the owner sends `enabled` or a limit; `INVALID_ARGUMENT` "Between 10 and 600 seconds" / "Between 10 and 1000 messages" / "Enter a valid email address" |
| `SetPhonePin` | `atsapbx.v1.PbxService` | `pbx-voicemail` (LLD-03 §3.4 item 7; design D9). Contract frozen (task 1.0c); answers `UNIMPLEMENTED` until task 1.4 | "Set phone PIN" (entered twice) on the Voicemail page and in the administrators' mailbox dialog. `{extension_id, pin}` → the extension's `Mailbox` as saved. The owner (`pbx.self.voicemail`) sets their own extension's PIN; `pbx.voicemail.write` sets or resets any, and that reset clears the failure count and lock. The PIN is write-only: stored as an Argon2id hash, never returned, logged or placed in an event; audited with the value redacted. Refusals: `INVALID_ARGUMENT` "Use 4–10 digits that are not easy to guess" (not 4-10 digits, a run, one repeated digit, or the extension number); `PERMISSION_DENIED` for another member's extension; `NOT_FOUND` "No such extension" (another tenant's alike) |
| `GetVoicemailSettings`, `UpdateVoicemailSettings` | `atsapbx.v1.PbxService` | `pbx-voicemail` (LLD-03 §3.4 items 7-8; design D2). Contract frozen (task 1.0c); implemented (task 1.4) | The administrators' Voicemail settings dialog. `VoicemailSettings`: `retention_days` (7-3650, default 180), `email_link_days` (1-30, default 7), `require_pin_own_device` (default true); the defaults until first saved. Reading needs `pbx.voicemail.read_any` or `pbx.voicemail.write`; `UpdateVoicemailSettings` replaces the settings whole, needs `pbx.voicemail.write` and is audited. Refusals: `INVALID_ARGUMENT` "Keep messages between 7 and 3650 days" / "Links last between 1 and 30 days"; `PERMISSION_DENIED` |
| `ListVoicemails`, `GetVoicemail` | `atsapbx.v1.PbxService` | `pbx-voicemail` (LLD-03 §3.4 item 7; design D9, D10). Contract frozen (task 4.0c); implemented (task 4.4) | Console Voicemail messages tabs (`NEW`, `SAVED`, or `UNSPECIFIED` for both, newest first; `limit` default 50, max 200, `offset`) and the `/voicemail/:id` email deep link (`GetVoicemail`). Returns `VoicemailMessage` (`message_id`, `mailbox_id`, `folder`, `caller_number`, `caller_name`, `duration_ms`, `received_at`, `expires_at`, `link_expired`); never a storage key, store ref, bucket, file path or engine identifier. Owner (`pbx.self.voicemail`) sees own mailbox; `pbx.voicemail.read_any` sees any mailbox (metadata only). Refusals: `NOT_FOUND` "Mailbox not found" / "Voicemail message not found"; `PERMISSION_DENIED` |
| `GetVoicemailPlaybackURL` | `atsapbx.v1.PbxService` | `pbx-voicemail` (LLD-03 §3.4 item 7; design D5, D9, D14). Contract frozen (task 4.0c); implemented (task 4.4) | Mints a short-lived (at most 5 minutes), single-recording opaque platform URL (`/media/rec/{token}`) and `expires_at` for `<audio>` playback. Owner plays freely (access log line); a non-owner with `pbx.voicemail.read_any` must supply `reason`, writing one BR-04 audit row (`voicemail.listened`). Refusals: `INVALID_ARGUMENT` "Give a reason to listen to someone else's voicemail"; `NOT_FOUND` "Voicemail message not found"; `PERMISSION_DENIED` |
| `MarkVoicemail`, `DeleteVoicemail`, `DeleteMailboxGreeting` | `atsapbx.v1.PbxService` | `pbx-voicemail` (LLD-03 §3.4 item 7; design D2, D8, D9). Contract frozen (task 4.0c); implemented (task 4.4) | Moves one or more messages between `NEW` and `SAVED` (`MarkVoicemail`), deletes messages with user audit and queued encrypted-audio purge (`DeleteVoicemail`), or deletes a mailbox greeting (`unavailable`, `busy`, `name`, `temporary`; `DeleteMailboxGreeting`), publishing updated MWI counts outside the transaction. Refusals: `NOT_FOUND` "Voicemail message not found" / "Mailbox not found" / "Greeting not found"; `PERMISSION_DENIED`; `INVALID_ARGUMENT` |
| `GET /media/rec/{token}` | HTTP route (platform media) | `pbx-voicemail` (design D5, D14). Contract frozen (task 4.0c); handler built (task 4.2); mounted (task 4.4) | Streams decrypted `audio/wav` for one recording using the opaque sealed token minted by `GetVoicemailPlaybackURL` (no cookie required; TTL ≤ 5 min; constant-time verification and per-namespace RLS ownership check so deleted messages stop playing at once). Supports HTTP `Range` (`206 Partial Content` / `416`), sets `Cache-Control: private, no-store`, returns `404` on tampered/expired/deleted tokens and `500` "This message's audio could not be read" on authenticated-decryption failure. Never reveals a storage key, bucket or path |

### Authentication

**Two services, two policies** (identity-api design):

- **`IdentityService` is authenticated from the moment it exists** —
  every RPC except `AuthenticateUser` requires
  `Authorization: Bearer <JWT>`. That one method is exempt by its exact
  procedure name, because a caller cannot hold a token before obtaining
  one. `ProvisionTenant` additionally requires **platform (system)
  scope**, so a customer's own administrator cannot create tenants.
- **`PbxService` is authenticated on every method.** All six mutate or
  read tenant configuration, so none is reachable without a token, and
  the tenant named in a request body must equal the token's — there is no
  system-scoped path, because a platform operator has no legitimate
  reason to create an extension inside a customer's tenant. Verified
  live: an unauthenticated call returns `401`, and a call naming another
  tenant returns `403` before the application layer is reached.
- **`TelephonyService` is authenticated too**, since
  `auth-cutover-connectrpc`. It previously accepted a caller-supplied
  `tenant_id` with no token, so anyone who could reach the port could
  read any tenant's call by naming it — a documented concession from
  LLD-02, made when no wire-level `AuthenticateUser` existed to mint the
  e2e suite a token. That is closed: `GetCall` requires a token and the
  body's tenant must match it.

**`AuthService` (since `identity-accounts-and-sessions`)** exempts
exactly the five calls a person needs before holding a token, or after
losing one — `DiscoverSignIn`, `SignIn`, `RefreshSession`,
`RequestPasswordReset`, `CompletePasswordReset`, `GetSignInOptions`,
`BeginGoogleSignIn`, `CompleteGoogleSignIn`, and (since
`self-signup-google`) `BeginGoogleSignUp` — each by its exact
procedure name. `SignOut` and `ChangePassword` need a bearer token. The
refresh secret travels only in the `atsa_refresh` cookie (`HttpOnly`,
`SameSite=Strict`, scoped to `AuthService`), never in a body. A token
for a must-change password is refused everywhere, in every service,
except `ChangePassword` and `SignOut`. Throttled calls return
`resource_exhausted` (HTTP 429) with a `Retry-After`.

**The posture is now uniform across the API.** Obtaining or recovering a
token is the only kind of operation reachable without one, in any service. No operation
derives the tenant it acts on from the request alone — a caller-supplied
tenant never checked against a token is indistinguishable from no
tenancy at all.

For an authenticated request, the body's `tenant_id` must match the
token's (system-scoped callers excepted), and a resource belonging to
another tenant returns `not_found` rather than anything that reveals it
exists (INV-10).

Two standing guards, both proven by fault injection: an unauthenticated
`GetCall` returns `401`, and a valid token naming another tenant is
refused with `400` rather than a `404` — a `404` would mean the request
reached the store and merely found nothing.

The first tenant and its platform administrator are created off the
network by `atsap-api bootstrap` (identity-api 3.3), never by a seeded
default credential.

---

## 2. Implemented but deliberately not exposed

Capabilities that exist and work in Go, kept off the wire on purpose.
Each needs a reason, not merely an absence of demand.

| Capability | Context | Why it stays a port |
|---|---|---|
| `ValidateToken` | identity | Mechanism, not capability — it is what the auth interceptor does *for* a caller. Exposing it hands out a token-validity oracle |
| `AuthorizeAction` | identity | Same: the interceptor and handlers call it; a client asking "may I?" separately from doing the thing invites TOCTOU |
| `AuthenticateAPIKey` | identity | A key is presented as a header on the real request, never exchanged at an endpoint |
| `RecordAudit` | identity | A write path used by provisioning. Partners *read* audit; they do not author it |
| `InitiateCall` | telephony-core | Works and is e2e-proven, but `pbx-core` (LLD-03) reshapes what origination means once routing and extensions exist. Freezing the contract now is what D-25 warns against |
| `HangupCall` | telephony-core | Same reasoning; the likeliest early addition once the portal has a call view |
| `SelectOutboundRoute` | pbx-core | Mechanism. Asking which trunk would be picked, separately from placing the call, is an oracle whose answer can change between the two calls (LLD-03 §6) |
| `ReportRouteHealth` | pbx-core | Health is observed from call outcomes; a caller-facing setter would make it configured. Its first reporter is `pbx-call-placement` |
| `AnswerParticipant`, `HoldParticipant`, `TransferParticipant` | telephony-core | Not implemented at all — `ErrNotImplemented`, out of LLD-01 scope |

---

## 3. Pending, by LLD

What each LLD is expected to put on the wire. This is a plan, not a
promise: a capability arrives here only when it has a named consumer,
and the owning change is where that is decided and recorded.

### LLD-02 — identity

Revision 2 landed with `identity-accounts-and-sessions` (§1). Pending,
by D-43 (port only until a consumer exists): `FederatedAuthenticator`,
the SSO seam, until `identity-oidc`; provider administration and SCIM
with `identity-oidc` and `identity-scim`; MFA with `identity-mfa`, before
GA (D-66).

### LLD-08 — licensing

`GetLicenseStatus` and `ApplyLicenseKey` landed with `console-apis-phase-a`
(§1). What LLD-08 still holds pending is not RPC surface: hardware
fingerprint collection, 3-of-5 matching and the licensing CLI.

### LLD-03 — pbx-core

Specified in [`lld/LLD-03-pbx-core.md`](lld/LLD-03-pbx-core.md) §6. All
of it lands on a new **`PbxService`**, not on `TelephonyService`:
`PlaceCall` needs routing before it needs a channel, and putting it on
`TelephonyService` would force `internal/telephony/rpc` to import
`pbx`, which the dependency graph forbids.

| RPC | Phase | Consumer |
|---|---|---|
| `AssignExtension`, `UnassignExtension` (and "assigned to" on `ListExtensions`) | B | Console Extensions and Users screens: `pbx-extension-assignment` (D-65) |
| `IvrFlow*` (including publish, version, rollback) | B | Visual IVR builder |
| ~~Queue CRUD and members~~ | B | **Implemented 2026-12-27 by `pbx-queues`**, now in §1 with the agent RPCs and `GetQueueLive`. Still pending: `SetQueueSupervisors` and `StreamQueueLive` (`pbx-supervision`), and the callback RPCs (`pbx-queue-callback`) |

**This resolves the `InitiateCall`/`HangupCall` question §2 left open**:
they stay ports on `telephony-core`, and `PbxService.PlaceCall` becomes
the wire surface, because a caller dials a number — resolving it to an
endpoint is the platform's job, not the client's.

Staying off the wire, with reasons: `SelectOutboundRoute` and
`ReportRouteHealth` (mechanism — asking which trunk would be picked,
separately from placing the call, is an oracle whose answer can change
between the two calls), `ResolveInbound` (called by `telephony-core`,
never by a client), and `IsEmergency` (INV-01 is not delegable to a
caller).

`TelephonyService.GetCall` stays where it is. Splitting the call read and
the call write across two services is awkward; it is recorded as a known
cost, and consolidation is a Phase B decision taken when the agent UI
shows which grouping a real client wants.

### LLD-04 — compliance

DNC, calling-hours and spend verdicts. Port-only unless a partner-facing
consumer is named: a client asking "may I dial this number" separately
from dialling it is the same oracle problem as `ValidateCapacity` above.

### LLD-09 — reporting

`ExportTenantBilling` and usage/CDR queries: US-05.4 is explicitly "pull
usage records granular enough to rate and invoice my own customers",
which is a partner-facing API by definition, not a report screen.

### LLD-05 — webhook-delivery

Webhook subscription management (US-05.2).

### LLD-10 — ai-pipeline

The live telemetry stream (US-05.3). US-05.3 is a *stream*, so it is the
first surface that needs ConnectRPC server-streaming rather than unary.

### LLD-06 — dialer (R2)

Campaign and list management, pacing controls, agent state. R2-gated.

---

## 3a. Conventions

Fixed once, here, so that delivering the API one LLD at a time still
produces one coherent API. Every LLD from LLD-03 onward follows these;
where one must deviate, the owning change records why.

They exist because of a specific R1.0 gate (BRD §16): *"every function
demonstrated through the public API with published documentation, and the
administration console proven to use only those same endpoints."* The
console is not a privileged client with a private back door — it is a
consumer of this API like any partner's own software. In practice **all
configuration is performed through the portal, which translates it into
Asterisk configuration**: administration, call flows, IVR, contact-centre
setup, SIP trunks. So every one of those is an API operation, subject to
the same authorization as any other, and none of them is a hand-edited
file on the server.

### Naming

- `Verb` + `Noun`: `ProvisionTenant`, `ListAudit`, `RevokeApiKey`. Use
  `Get` for one, `List` for many, `Set` for a status transition, and a
  domain verb where one exists (`Revoke`, `Grant`, `Provision`) rather
  than a generic `Update`.
- Request and response messages are `<Rpc>Request` / `<Rpc>Response`,
  which `buf lint`'s STANDARD rules enforce anyway.
- Field names are `snake_case` in proto and stay singular unless the
  field is repeated.

### Identifiers and timestamps

- Every identifier crossing the wire is a UUID rendered as a string.
  Never an integer, never a database sequence — those leak volume and
  ordering.
- Every timestamp is `google.protobuf.Timestamp` in UTC, **set by the
  server and returned as stored**. Relying on a column default and
  echoing the pre-insert value produced `0001-01-01` responses once
  already; the value returned must be the value persisted.
- `audit_logs.id` is the one exception (BIGSERIAL), because ordering is
  its purpose.

### Errors

Connect codes, mapped consistently:

| Cause | Code |
|---|---|
| No or invalid credentials | `unauthenticated` |
| Authenticated but not permitted | `permission_denied` |
| Absent, or belonging to another tenant | `not_found` |
| Malformed input, or a body tenant that is not the caller's | `invalid_argument` |
| Uniqueness violated (username, extension number, flow or inbound number) | `already_exists` |
| Refused because of current state (suspended tenant, revoked key) | `failed_precondition` |
| Capacity or licence exhausted | `resource_exhausted` |

Messages are fixed text; structured facts travel as Connect error details.
A delete refused because active IVR flow revisions still use the target
answers `failed_precondition` with a detail listing the tenant's flows
that use it (`flow_names`, sorted). An extension or flow that a queue's
overflow, no-agents or full destination names is refused the same way,
the queues listed in the detail's `queue_names` (sorted; `pbx-queues`
design D3):

| RPC | Message | Detail | The flows listed | The queues listed |
|---|---|---|---|---|
| `DeleteExtension` | `extension is used by an active IVR flow`; `extension is used by a queue` when only queues use it | `atsapbx.v1.ExtensionInUse` | route to the extension | send callers to the extension |
| `DeleteFlow` | `flow is entered by another active IVR flow`; `flow is entered by a queue` when only queues use it | `atsapbx.v1.FlowInUse` | other flows that enter the flow (its own revision does not count) | send callers to the flow |
| `DeleteSchedule` | `schedule is used by an active IVR flow` | `atsapbx.v1.ScheduleInUse` | branch on the schedule | none |
| `DeleteQueue` | `queue is entered by an active IVR flow`; else `3 callers are waiting` (`1 caller is waiting`); else `Other queues send callers here` | `atsapbx.v1.QueueInUse` | enter the queue | send callers to the queue (`waiting_callers` carries the count) |

Only active revisions count; an older revision that names the target does
not block the delete, and re-activating it later is refused.

A create refused because the number is already used in the caller's own
tenant answers `already_exists`, message `number is already in use`, with a
detail naming the number and what holds it:

| RPC | Detail | Fields |
|---|---|---|
| `CreateFlow`, `CreateInboundNumber` | `atsapbx.v1.NumberTaken` | `number` (normalised, no leading `+`); `used_by_kind`: `flow` or `inbound_number` |

Uniqueness is per tenant: a number another tenant uses is not a conflict,
and the detail only ever describes the caller's own data.

Messages are safe to show a user and disclose nothing about other
tenants. Every authentication failure returns the same code *and the same
message* whatever its cause — the distinction lives in logs (INV-10).

### Pagination

`List*` returning an unbounded collection takes `page_size` and
`page_token`, and returns `next_page_token` (empty when exhausted).
Opaque token, not an offset: offsets skip or repeat rows when the
underlying set changes between calls.

`ListAudit` currently takes only `limit` — the first `List*` written, and
before this convention existed. It gains the standard shape when a
consumer needs more than the newest page; noted here rather than left as
an inconsistency to be discovered.

### Mutation semantics

- A `Set*` carries the complete new value of what it names, so there is
  no "was this field omitted or cleared" ambiguity. Avoid partial
  updates; if one becomes unavoidable, use an explicit field mask and say
  so in the change.
- Creates are not idempotent by default. Where a retry must be safe, the
  request carries a caller-supplied idempotency key — decided per
  endpoint, never assumed.
- A mutation that succeeds writes exactly one audit record; a mutation
  that is refused writes none.

### Tenancy and permissions

- A request naming a tenant must name the caller's own, unless the caller
  holds `system` scope. The interceptor enforces this before the handler
  runs.
- **Every operation authorizes, not merely authenticates.** A valid token
  is identity, never permission — the handler calls `AuthorizeAction`
  (or `AuthorizeSystem` for installation-level operations such as
  creating a tenant). This applies to configuration endpoints exactly as
  it does to identity ones: who may edit a trunk, publish an IVR flow, or
  change a queue is a permission question with the same shape.
- Installation-level operations require `system` scope specifically. A
  tenant administrator's wildcard must never reach them.

### Configuration endpoints translate to Asterisk

Configuration written through the API becomes live Asterisk state —
endpoints, trunks, routes, IVR execution. Two consequences for the
contract:

- The API models the **domain**, not Asterisk. A partner configures an
  `Extension` and a `CarrierTrunk`; they never see `ps_endpoints`, a
  dialplan context, or a channel identifier. Same rule as
  `telephony-core`'s: no infrastructure identifier crosses the wire.
- Applying configuration is **not assumed to be instantaneous**. Where
  activation is asynchronous, the response says what was accepted and the
  resource carries its own applied//pending state, rather than a success
  that silently means "written to a table, not yet live."

> **Settled by D-47.** A configuration row becomes live Asterisk state
> through **PJSIP Realtime**: the ACL projects the domain row into
> ACL-owned `ps_*` tables that Asterisk reads directly, with no file
> generation and no reload. The mapping is owned by the ACL —
> `extensions` and `carrier_trunks` (HLD 03 §5) stay the source of truth
> and keep their own columns; `ps_*` is a read model for the engine.
> None of this reaches the API: a partner still configures an
> `Extension`, and the two rules above are unaffected. Because there is
> no reload, activation for these objects is in fact immediate — but the
> contract deliberately does **not** promise that, since other
> configuration may not be.

## 4. Compatibility

- `mise run proto` runs `buf lint` and `buf breaking` (against `main`).
  Once an RPC has a consumer, its request/response shape is a contract,
  and the gate is what keeps that true.
- Versioning is in the package path (`atsapbx.v1`). A breaking change
  means `v2` alongside `v1`, never a silent reshape of `v1`.
- No infrastructure identifier — Asterisk channel IDs above all — appears
  in any response, ever. `telephony-core`'s spec makes this a
  requirement with an automated scan behind it, not a convention.

## 5. Machine-readable specification

The `.proto` files under `api/proto/` **are** the specification: for a
gRPC/Connect API they are the design-first contract in the same way an
OpenAPI document is for REST, and they are what generates the server
interfaces, the clients, and the breaking-change gate.

A generated **OpenAPI v3 document is shipped with `identity-api`** —
**generated from the protos, never hand-written**, so it cannot drift
from the contract. It lives at [`docs/api/openapi.yaml`](api/openapi.yaml)
and is produced by `buf generate` via the pinned
`sudorandom-connect-openapi` remote plugin, which understands Connect's
HTTP semantics (`POST /<package>.<Service>/<Method>`, Connect's error
model) rather than grpc-gateway routes this server does not serve.
The non-Connect HTTP media streaming route (`GET /media/rec/{token}`,
minted by `GetVoicemailPlaybackURL`) is specified alongside it in
[`docs/api/media-openapi.yaml`](api/media-openapi.yaml).
`TelephonyService` (`GetCall`) is not in the published document yet — it
has no external consumer today, and adding it would document a surface
nothing outside this repo calls.
