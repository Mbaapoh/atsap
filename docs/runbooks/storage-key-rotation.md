# Runbook: Storage KEK Rotation (`atsap-api storage rewrap`)

AtsaPBX encrypts recordings with per-tenant data keys (DEKs) wrapped by the
platform key-encryption key (KEK) configured in the environment
(`pbx-voicemail` design D13).

## Environment Variables

- `ATSAPBX_STORAGE_KEK_ID` — identifier of the active KEK (used for all new wraps).
- `ATSAPBX_STORAGE_KEK` — base64-encoded 32-byte active KEK.
- `ATSAPBX_STORAGE_KEK_PREVIOUS_ID` — optional identifier of the outgoing KEK during rotation.
- `ATSAPBX_STORAGE_KEK_PREVIOUS` — optional base64-encoded 32-byte outgoing KEK during rotation.

Back up both the active KEK and (during rotation) the previous KEK separately
from the recording store and database backups.

## Zero-Downtime Rotation Steps

1. Generate a new 32-byte random KEK and a new identifier (for example, `kek-2027-01`):
   ```sh
   openssl rand -base64 32
   ```
2. Move the current key to `ATSAPBX_STORAGE_KEK_PREVIOUS` /
   `ATSAPBX_STORAGE_KEK_PREVIOUS_ID`, and place the new key in
   `ATSAPBX_STORAGE_KEK` / `ATSAPBX_STORAGE_KEK_ID`.
3. Restart `atsap-api`. Both keys remain valid for decrypting existing
   recordings during the rotation window; all new DEKs are wrapped with the new key.
4. Preview the number of tenant keys to re-wrap:
   ```sh
   atsap-api storage rewrap -dry-run
   ```
5. Re-wrap every remaining tenant DEK onto the new KEK:
   ```sh
   atsap-api storage rewrap
   ```
   The command is safe to resume after an interruption or run concurrently: each
   row is updated conditionally with `WHERE kek_id = <previous>` under tenant RLS,
   and one redacted `storage.key_rewrapped` audit row is recorded per tenant.
   Output prints counts only — never key material.
6. Confirm a second `-dry-run` reports `keys_found=0`.
7. Remove `ATSAPBX_STORAGE_KEK_PREVIOUS` and `ATSAPBX_STORAGE_KEK_PREVIOUS_ID`,
   then restart `atsap-api`.
   If any row still references the removed KEK id, `keys.CheckKEKsInUse` refuses
   start-up naming only the missing `kek_id` and row count.
