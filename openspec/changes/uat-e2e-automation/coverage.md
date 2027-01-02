# Coverage: `uat-e2e-automation`

| Scenario | Tier | Planned test / check | Task |
|---|---|---|---|
| Production refuses the e2e profile | K | `scripts/server/test/uat_e2e_test.sh` : `refuses_production_env` | 2.3 |
| Simulators publish no public ports | K | `scripts/server/test/compose_test.sh` : `e2e_profile_isolated` | 1.2 |
| `uat-e2e` policy denies production/app secrets | K | `scripts/server/test/bao_policy_test.sh` : `uat_e2e_policy_scoped` | 0.c |
| Redaction strips all secret material from failure artifacts | K | `scripts/server/test/uat_e2e_test.sh` : `redacts_canary_secrets` | 2.2 |
| Active call survives trial expiry on UAT (S12) | E | `api/internal/pbx/e2e/` : `TestTrial_ExpiryKeepsActiveCall` | 5.2 |
| Voicemail live-call gate completes without human testers | E, R | `uat-e2e.yml` (`suite=voicemail`) | 5.1 |
| Call-control live-call gate completes without human testers | E, R | `uat-e2e.yml` (`suite=call-control`, Track A step 4) | 5.3 |
