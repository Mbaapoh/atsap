# Coverage: recording-store-s3

The test plan written at propose time (D-93, `docs/TESTING.md` §8).
Every `#### Scenario` in `specs/platform/recording-storage/spec.md` (three
ADDED requirements) is mapped below to the tiers that prove it and the
named test each tier will contain. Tests are written red before the task
that makes them pass. Tiers and run commands are those of
`openspec/changes/pbx-voicemail/coverage.md` (I only on
`atsapbx_test_claude`; E and R under the rig lock). *(new)* marks a file
that does not exist today; every file below is new.

| File (`api/internal/recordingstore/`) | Test names | Tier |
|---|---|---|
| `netguard/transport_test.go` | `TestTransport_*` | U |
| `netguard/classify_test.go` | `TestClassify_*` | U |
| `netguard/dialer_test.go` | `TestGuardedDialer_*` | U |
| `domain/endpoint_test.go` | `TestStoreSettings_*`, `TestEndpointRule_*` | U |
| `s3/s3_test.go` | `TestS3_*` (httptest S3 fake) | U |
| `s3/s3_integration_test.go` | `TestS3_Contract` (`pbx-voicemail`'s `RunBackendContract` on MinIO), `TestS3_*` | I |
| `postgres/tenant_stores_integration_test.go` | `TestTenantStores_*` | I |
| `keys/rewrap_secrets_integration_test.go` | `TestRewrapSecrets_*` | I |
| `rpc/storage_handler_test.go` | `TestRecordingStorage_*` | W |
| `rpc/storage_integration_test.go` | `TestRecordingStorageService_*` | I |
| `e2e/s3_test.go` | `TestS3_*`, `TestStorage_*` | E |

Console: `console/src/features/settings/recording-storage/storage.test.tsx`
(C), `console/e2e/recording-storage.spec.ts` (B),
`console/e2e/recording-storage.rig.spec.ts` (R), all importing `test`
from `./support/test` (axe, D-103).

**Scenario count: 19** (3 requirements: 4, 7 and 8 scenarios). Every
scenario has at least one automated tier; every UI-visible scenario has
a C row and a B or R row.

## Requirement: An installation may keep recordings in an S3-compatible bucket

| Scenario | Tier | Test (file : name) | Task |
|---|---|---|---|
| An installation configured for S3 stores in its bucket | U | `config_test.go` : `TestRecordingStoreConfig_S3KeysValidatedNoSecretInError` | 1.4 |
| | I | `TestS3_Contract`; `TestStore_PlatformS3DefaultWritesStoreRefPlatformS3` | 1.3, 1.4 |
| | E | `e2e/s3_test.go` : `TestS3_RigDefaultOnMinioDepositIsCiphertextAndPlays` | 1.5 |
| A stored voicemail is unreadable in the bucket | I | `s3_integration_test.go` : `TestS3_RawObjectIsCiphertextWithAndWithoutSSE` | 1.3 |
| | E | `TestS3_RigDefaultOnMinioDepositIsCiphertextAndPlays` (raw `GetObject` has no WAV header) | 1.5 |
| Moving the installation default keeps earlier recordings playable | I | `TestStore_DefaultSwitchLocalToS3BothPlay` | 1.4 |
| The browser plays a bucket-stored message through the platform | I | `TestStore_SignedURLForS3ObjectIsPlatformOrigin` (no bucket, endpoint or key in the URL or response) | 1.4 |
| | R | `recording-storage.rig.spec.ts` : `"recording storage: a bucket-stored message plays from the console's own address"` | 2.6 |

LLD-03 §3.4 test E2 on `s3`: `TestS3_MinioStoppedDuringMessageStoresItLater` (E, 1.5).

## Requirement: A tenant may bring its own S3-compatible bucket

| Scenario | Tier | Test (file : name) | Task |
|---|---|---|---|
| An administrator connects their bucket | I | `storage_integration_test.go` : `TestRecordingStorageService_SetTestsThenSavesAndNextMessageGoesThere` (MinIO second bucket) | 2.4 |
| | C | `storage.test.tsx` : it `"tests and saves a connection and shows it"` | 2.5 |
| | R | `recording-storage.rig.spec.ts` : `"recording storage: connect a bucket and a new voicemail lands there"` | 2.6 |
| Wrong credentials are refused before saving | I | `TestRecordingStorageService_WrongSecretRefusedNothingSaved` | 2.4 |
| | B | `recording-storage.spec.ts` : `"recording storage: a refused secret stays in the form"` | 2.5 |
| | R | `"recording storage: a wrong secret is refused in the form"` | 2.6 |
| The secret is never shown again | I | `tenant_stores_integration_test.go` : `TestTenantStores_SecretStoredWrappedAuditRedacted` | 2.3 |
| | W | `storage_handler_test.go` : `TestRecordingStorage_NoSecretFieldInAnyResponse` (reflection) | 2.4 |
| | C | `storage.test.tsx` : it `"shows 'secret set' and clears the secret field after a refusal"` | 2.5 |
| Switching storage keeps earlier recordings playable | I | `TestTenantStores_SwitchKeepsOldReadableAndReferencedStoreCannotBeRemoved` | 2.3 |
| | R | `"recording storage: switching back keeps both messages playable"` | 2.6 |
| Only an administrator configures storage | W | `TestRecordingStorage_SupervisorIsPermissionDenied`; `TestRecordingStorage_BodyTenantOtherThanTokenRefused` | 2.4 |
| | U | `api/internal/archtest/boundary_test.go` : `TestRecordingStoreImportsNoContext` (covers `recordingstore/rpc`) | 2.4 |
| | C | `storage.test.tsx` : it `"is not offered without storage.manage"` | 2.5 |
| An unreachable tenant bucket never moves recordings elsewhere | I | `TestHandoff_TenantBucketDownNeverWritesToPlatform` | 2.4 |
| | E | `e2e/s3_test.go` : `TestStorage_TenantBucketStoppedKeepsSpoolNothingOnPlatform` | 2.6 |
| Rewrap also re-wraps bucket secrets | I | `rewrap_secrets_integration_test.go` : `TestRewrapSecrets_RewrapsOnceResumesAuditsRedacted`; `TestRewrapSecrets_StartWithoutOldKeyRefusedWhileSecretUsesIt`; `TestRewrapSecretFunctions_ReturnIdsOnlyAndClearFlag` | 2.3 |
| | E | `TestStorage_RigRotationKeepsTenantBucketWorking` | 2.6 |

## Requirement: Tenant storage endpoints are restricted to public addresses

| Scenario | Tier | Test (file : name) | Task |
|---|---|---|---|
| An endpoint on an internal address is refused | U | `classify_test.go` : `TestClassify_DefaultRefusesEveryNonPublicRange` (table, every listed address and each range edge) | 2.1 |
| | U | `endpoint_test.go` : `TestEndpointRule_RefusesInternalWithTextBeforeAnyConnection` | 2.1 |
| | W | `TestRecordingStorage_PrivateEndpointRefusedWithText` | 2.4 |
| | B | `recording-storage.spec.ts` : `"recording storage: an internal endpoint is refused in the form"` | 2.5 |
| | R | `"recording storage: the rig's MinIO is refused while private endpoints are not allowed"` | 2.6 |
| A plain HTTP endpoint is refused | U | `TestStoreSettings_HttpsOnlyNoUserInfoQueryOrFragment` | 2.1 |
| | W | `TestRecordingStorage_HttpEndpointRefusedWithText` | 2.4 |
| Allowing private endpoints opens only private ranges | U | `TestClassify_AllowPrivateOpensOnlyRfc1918UlaAndCgnat` (table: the five accepted, the seven refused, and range edges such as `172.15.255.255`, `172.32.0.0`, `100.63.255.255`, `100.128.0.0`, `fe80::`, `fec0::`) | 2.1 |
| | I | `TestRecordingStorageService_PrivateAllowedComposeMinioSaves` | 2.4 |
| A cloud metadata address is refused even when private endpoints are allowed | U | `TestClassify_MetadataDenyListBeatsPrivateAllowance` (`169.254.169.254`, `169.254.170.2`, `fd00:ec2::254`, `100.100.100.200`, and their IPv4-mapped forms) | 2.1 |
| | W | `TestRecordingStorage_MetadataEndpointRefusedWithPrivateAllowed` | 2.4 |
| A name that resolves to any internal address is refused | U | `dialer_test.go` : `TestGuardedDialer_MixedPublicAndLoopbackAnswerRefused`; `TestEndpointRule_EveryResolvedAddressChecked` | 2.1, 2.2 |
| A name that later resolves to an internal address is refused at connect time | U | `TestGuardedDialer_RebindBetweenValidationAndConnectRefusedNothingDialled`; `TestGuardedDialer_DialsOnlyCheckedIPs`; `TestGuardedDialer_ControlHookRechecksRemoteAddress` | 2.2 |
| | I | `TestHandoff_TenantEndpointRebindKeepsSpoolAlertsWithText` (fake resolver injected) | 2.4 |
| Proxy settings do not apply to storage connections | U | `transport_test.go` : `TestTransport_IgnoresHttpProxyHttpsProxyAndNoProxy` (an `httptest` proxy receives nothing) | 1.1 |
| A redirect from the storage endpoint is refused | U | `TestTransport_Refuses301302307308AndTargetReceivesNothing` | 1.1 |
| | W | `TestRecordingStorage_RedirectingEndpointRefusedWithText` | 2.4 |

## Gaps (with reasons)

- **Real third-party S3 services** (AWS, Wasabi, B2, R2) are not in any
  automated tier: CI uses MinIO only. The owner may run the UAT step
  against a real provider account (OWNER STEP,
  `docs/uat/recording-storage.md`).
- **Real DNS rebinding** against a public resolver is not automated; the
  dialer is proven with an injected resolver (U, I), which exercises the
  same code path.
- **Everything here waits for task 0.2** (owner approval). Until then
  the rows are recorded as gated, not as gaps.

## Gate results

*(Filled at each slice gate and at 3.1, verbatim, as in `pbx-queues`.)*
