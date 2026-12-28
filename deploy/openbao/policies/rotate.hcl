# Policy for rotate-engine-secrets.sh (AppRole "rotate"): read and write
# the engine values it rotates in the window. Nothing else.
# Contract: deploy/openbao/layout.md (prod-readiness task 2.0c, design D14.3).
# Deny by default; every path is named exactly (no glob).

path "atsapbx/data/engine/ari" {
  capabilities = ["create", "read", "update"]
}

path "atsapbx/data/engine/ami" {
  capabilities = ["create", "read", "update"]
}

path "atsapbx/data/engine/asterisk_engine" {
  capabilities = ["create", "read", "update"]
}
