# Policy for the nightly backup (AppRole "backup"): the Raft snapshot
# and the backup repository password.
# Contract: deploy/openbao/layout.md (prod-readiness task 2.0c, design D14.3).
# Deny by default; every path is named exactly (no glob).

path "atsapbx/data/backup/repository" {
  capabilities = ["read"]
}

path "sys/storage/raft/snapshot" {
  capabilities = ["read"]
}
