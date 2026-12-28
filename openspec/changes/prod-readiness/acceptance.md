# Acceptance map: prod-readiness

Written at propose time for the product owner (D-94, `docs/TESTING.md`
§8). Authority:

- `docs/BRD.md`: BR-01 (isolation, anonymous refusal), BR-15 (no
  plaintext credentials), FBR-R1-04;
- `docs/PRD.md`: EPIC-08 (AC-08.4, AC-08.5), EPIC-09 (AC-09.3, AC-09.4,
  AC-09.6), AC-07.3 (deletion window, backups), AC-03.1 (browser
  calling), PRD §11 availability (D-07: 99.95 %);
- HLD-05 §4–§5, HLD-06 §1–§2, HLD-07 §1–§2 and §5;
- `docs/DECISIONS.md`: D-01, D-54, D-69, D-84, D-101, D-105, D-107,
  D-108 and D-109 (this change), and the owner's OpenBao decision of
2026-12-28 (secrets management on both hosts).

The procedures are `docs/runbooks/*.md` (written in this change). The
product owner walks them on staging and, for the P rows, on production
before any data. **Every step that needs the owner's network, phones,
inbox, offline secrets, unseal shares or GitHub approval is an OWNER
STEP.**

Every Verdict starts as `pending`. At task 9.2 the values are `accepted`,
`rejected (reason)` or `blocked (OWNER STEP)`.

**Personas**

| Persona | What they do here |
|---|---|
| Operator (the owner, as the installation's operator) | Deploys, approves, rotates, restores, receives alerts |
| Release steward (owner or agent) | Cuts a release, writes notes, promotes |
| Tenant administrator | Connects a desk phone over TLS and uses the browser phone |
| Caller / agent | Places and receives calls on phone and browser |
| Attacker (simulated) | Scans, brute-forces, probes from outside |

## 1. Scenario map

| # | Delta-spec scenario(s) | PRD / BRD | Decisions | Persona | How it is accepted | Verdict |
|---|---|---|---|---|---|---|
| S1 | A first deployment generates its own credentials; Two deployments never share a credential; A development default is refused | **AC-08.4**; BR-15 | D-108 follow-up; D-109 DT-4 | Operator | `security-checklist.md`: on staging and production, `audit.sh` shows secrets `0600` and no dev password; fingerprints differ between the staging and production stacks (adjusted: one shared host); a seeded dev password in a template stops the deploy | pending |
| S2 | Rotation replaces every engine credential | BR-15 | D-109 DT-4 | Operator | `rotate-secrets.md` walked on staging in a window: old ARI password refused, app ready | pending |
| S3 | The manager interface is not reachable…; refuses another internal address; Only the WebSocket path is proxied | **AC-08.5**; HLD-05 §4.1 | D-69 | Attacker | Read the latest scan report: 5038, 8088, 8080, 5432, 4222 closed; `/ari/...` through the origin not served | pending |
| S4 | A phone outside receives the public address; Media ports match | AC-03.1 | D-109 DT-3 | Caller | OWNER STEP: baresip on the owner's network calls through staging; two-way audio | pending |
| S5 | A failed registration is logged…; Repeated failures… banned; The engine's version is not disclosed | AC-08.4; HLD-05 §4.1 | D-108 follow-up | Attacker, Operator | OWNER STEP: wrong-password REGISTER from the owner's second address → ban seen in `cscli decisions list`, then removed; scan shows no version header | pending |
| S6 | An external scan finds only documented ports; A container port outside the list…; Plain SIP refused off allow-list | **AC-08.5** | D-108; OQ-9 | Attacker | Scan workflow green on both hostnames (one host); its port list equals the documented list in HLD-06 (as updated) | pending |
| S7 | Old TLS is refused; Desk-phone media is encrypted; HTTP is redirected | HLD-06 §1.1; BR-01 | D-69; D-107; D-109 DT-5/6 | Tenant administrator, Caller | OWNER STEP: a Yealink/Grandstream/Fanvil (or baresip) registers on 5061 per `phones-tls.md` and calls; capture shows SRTP; sslscan report clean | pending |
| S8 | Repeated failed console sign-ins ban…; A ban expires; The operator is never banned | AC-08.4 spirit; D-64 | D-109 DT-8 | Attacker, Operator | OWNER STEP: 10 wrong passwords from the owner's second address → banned; owner's main address never banned | pending |
| S9 | A burst of sign-in requests is slowed; A SIP flood… dropped | HLD-05 §4.2 spirit | D-109 | Attacker | Scan report shows 429s; S check shows firewall drop counters | pending |
| S10 | Password SSH is refused; The audit reports a miss; The scan gates promotion; Both hosts pass the same audit | AC-08.5; owner: "staging must mimic prod security" | D-108; D-109 DT-1 | Operator | `security-checklist.md` side by side for the staging and production stacks (shared host-level checks once); a release with a red scan does not reach approval | pending |
| S11 | Configured TURN…; Unconfigured TURN…; A time-limited credential carries its expiry; The TURN username reveals no personal data; An expired credential is refused; The browser phone refreshes…; The relay never reaches internal addresses | AC-03.1 (calling behind NAT) | **D-84** (deferred alternative now taken); D-109 DT-7 | Agent | OWNER STEP: a browser call from a mobile hotspot connects through the relay; a `curl` of the registrar shows an expiry and an opaque username | pending |
| S12 | A SIP extension uses TLS and SRTP…; A clear-media offer is refused…; SDES over clear refused at startup; drift repaired; default unchanged; Trunks keep UDP…; trunk drift repaired | AC-01.6 (config applies without interruption) | D-47; D-107; D-109 DT-6 | Tenant administrator | Create a SIP extension on staging: the console shows TLS/5061 as the registrar; the carrier simulator still reaches the tenant over UDP from its allow-listed address | pending |
| S13 | A nightly backup…; A deploy is preceded by a backup; The provider cannot read a backup; Recordings included | AC-07.3; AC-09.3 | LLD-12 B5; D-106 (KEK); OQ-4; owner 2026-12-28 (restic repo on the shared host) | Operator | **Adjusted:** backup report and listing of the host-local restic repository (outside the stack volumes); the raw repository is opaque. Survival of a lost host is not claimed; the owner keeps a copy off the host for the drill | pending |
| S14 | Old snapshots are pruned | **AC-07.3** (≤ 35 days in backups) | LLD-12 OD-7 | Operator | Snapshot list shows ≤ 7 daily + 4 weekly | pending |
| S15 | The weekly restore check passes; A failed restore check alerts; **The restore drill rebuilds the installation**; A stale drill blocks a release | AC-09.4 | D-109 DT-9 | Operator | OWNER STEP: the drill per `restore.md` on a throwaway host with the owner's offline secrets, from a repository copy the owner takes off the shared host; time recorded | pending |
| S16 | Metrics refused from outside; Metrics carry no personal data | BR-15; HLD-07 §2 (cardinality) | D-109 DT-10 | Attacker | Scan shows `/metrics` not served; a metrics dump on the host has no number or email | pending |
| S17 | The app stops being ready; A certificate nears expiry; A backup is missed; The disk fills; Sustained bad quality alerts | PRD §11 (D-07 99.95 %) | HLD-07 §5; OQ-5, OQ-6 | Operator | OWNER STEP: each fault injected on staging produces a mail in the owner's inbox naming the environment | pending |
| S18 | The host is unreachable; Alerting itself is down; A deploy fails its smoke test | PRD §11 | D-105 | Operator | An `ops-alert` issue naming the stack appears for each (a whole-host outage is by reasoning, both stacks share the host), and GitHub notifies the owner | pending |
| S19 | A clean call scores high; A lossy call scores low; Browser calls are measured; Unknown channel ignored | **FBR-R1-10** (quality measurement), T-11 (aggregate subset) | HLD-07 §1; D-109 DT-10 | Operator | A staging call's MOS appears in Prometheus by tenant and direction; per-participant states are stated as not built | pending |
| S20 | A tagged release promotes the staging images; A release with no staging images is refused | AC-09.3 | D-105; D-109 DT-11 | Release steward | First release: the production stack's digests equal staging's | pending |
| S21 | A deploy waits for approval; A branch cannot deploy to production | — | D-105 | Operator | OWNER STEP: the owner approves in GitHub; a branch dispatch is refused | pending |
| S22 | Outside the window the deploy aborts; Live calls hold the deploy; An app-only release does not restart the engine | AC-09.3 (no lost data), INV-03 spirit | **OQ-10**; LLD-01 §22 | Operator, Caller | OWNER STEP: a call during a staging deploy holds it; the release notes state that a deploy may end calls | pending |
| S23 | Rollback without a schema change; **Rollback across a schema change**; A release without notes is refused | **AC-09.4**, **AC-09.6** | D-109 DT-12 | Operator, Release steward | `rollback.md` drilled on staging (both paths, timed) and once on production before data | pending |
| S24 | A workflow that dumps its environment is rejected; A fork's pull request gets no secret | BR-15 (public repository) | D-105; D-108 | Release steward | Hygiene check red on a seeded violation; environments list shows secrets only under `staging`/`production` | pending |
| S25 | A placeholder key blocks the release; A development key blocks the release; A vendor-signed token activates a release; The vendor tool works offline | D-12, D-52 (licence) | **D-54**; OQ-8 | Operator | OWNER STEP: the owner generates the key offline, issues staging's and production's tokens; both report Licensed; a dev token is refused on staging | pending |
| S26 | Failed login names the client address; An untrusted forwarding header is ignored; (unchanged) logged without the credential | AC-08.4 spirit | D-64 | Operator | A failed sign-in on staging logs the owner's address, not Traefik's | pending |
| S27 | No secret in the repository, images or logs; No plain secret on the host's disk; The secrets manager is not reachable from outside; A host reboot leaves no rendered secret on disk | **AC-08.4**; **BR-15**; AC-08.5 | D-108; D-109 DT-14, DT-17, DT-20; owner decision 2026-12-28 (OpenBao) | Operator, Attacker | `openbao.md` and `security-checklist.md` on both hosts: `audit.sh` green for each stack, scan shows 8200 closed, gitleaks/Trivy reports clean; after a staging reboot nothing is rendered until the unsealer runs (production: until the owner unseals) | pending |
| S28 | A consumer cannot read another's secrets; A login credential used from elsewhere is refused; A wrapped login credential works once; No root token after configuration | BR-15 (least privilege) | D-109 DT-15 | Operator, Attacker | Policy harness report read with the layout; the init root token is invalid on both hosts | pending |
| S29 | The application host holds no platform key; A tenant data key is wrapped through the secrets manager; Platform key rotation re-wraps…; Migration from a locally held platform key | AC-03.20 (voicemail stays playable); AC-07.3; BR-04 | **D-106** (VQ-11, VQ-14) extended; D-109 DT-18 | Operator | On staging: migrate to Transit, rotate the key, `rewrap`, raise the minimum version; a voicemail stored before all three still plays; no KEK on the host | pending |
| S30 | A scheduled rotation is invisible to users; The old database password stops working | BR-15; PRD §11 availability | D-101; D-109 DT-16 | Operator, Caller | Forced rotation on staging during a call and console use: nothing fails; the old password is refused | pending |
| S31 | Sealed while calls are up; A voicemail left while sealed is kept; The application does not start without its secrets; Unsealing needs the threshold of shares | PRD §11 (D-07); INV-03 spirit (no lost data) | **OQ-12**; D-109 DT-19 | Operator, Caller | Staging (adjusted, OQ-12b, auto-unseal): seal during a call (call continues, OpenBaoSealed mail arrives), leave a voicemail, the sidecar unseals, the message plays. OWNER STEP on production: unseal with 2 shares (1 is not enough), the message plays; unseal time recorded | pending |
| S32 | A read is audited without its value; Audit failure alerts | BR-15; AC-08.4 spirit | D-109 DT-14 | Operator | An audit log excerpt shows role and path with hashed values; the audit-failure fault injection mails | pending |
| S33 | Every backup carries the secrets manager's snapshot; The restore drill recovers secrets and recordings | AC-09.4; AC-07.3 | OQ-4, OQ-12; D-109 DT-9 | Operator | OWNER STEP (adjusted: from the owner's off-host copy of the repository): within the S15 drill, OpenBao restored and unsealed first, then a pre-backup voicemail plays | pending |

## 2. PRD criteria in scope without their own scenario (judged at 9.2)

| AC / rule | Persona | How it is accepted | Verdict |
|---|---|---|---|
| **AC-08.4** no default credentials anywhere in a shipped deployment | Operator | S1, S2, S25, S27, S28 together: engine, database roles, JWT, TURN and licence all per deployment and held in OpenBao; no root token in use; the dev licence key absent from release images | pending |
| **AC-08.5** an external scan shows only documented ingress | Attacker | S3, S6, S10, S27 (8200 closed): the scan workflow on both hosts, against the ingress list in HLD-06 as updated in 10.3 | pending |
| **AC-09.4** rollback within 30 minutes with its data | Operator | S23 timed drills | pending |
| **AC-09.6** tested upgrade notes and a rollback path per release | Release steward | S23 and `release.md`; the first release's notes | pending |
| AC-09.1, AC-09.2, AC-09.5 (installer, multi-node, diagnostic bundle) | — | Out of scope (`lifecycle-*` changes); recorded, not judged | n/a |
| D-01 vendor, not operator | Operator | OQ-3's answer is in D-109 before any data reaches production | pending |
| HLD-05 §4.1 topology hiding | Attacker | S5 scan rows | pending |
