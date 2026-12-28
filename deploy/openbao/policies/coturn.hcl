# Policy for coturn's consumer (AppRole "coturn"): the TURN shared
# secret.
# Contract: deploy/openbao/layout.md (prod-readiness task 2.0c, design D14.3).
# Deny by default; every path is named exactly (no glob).

path "atsapbx/data/coturn/turn" {
  capabilities = ["read"]
}
