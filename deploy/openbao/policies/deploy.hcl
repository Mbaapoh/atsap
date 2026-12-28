# Policy for the deploy's one-shot Agent (AppRole "deploy"): engine,
# coturn and alerting values to render, and the superuser password for
# the privileged stage.
# Contract: deploy/openbao/layout.md (prod-readiness task 2.0c, design D14.3).
# Deny by default; every path is named exactly (no glob).

path "atsapbx/data/engine/ari" {
  capabilities = ["read"]
}

path "atsapbx/data/engine/ami" {
  capabilities = ["read"]
}

path "atsapbx/data/engine/asterisk_engine" {
  capabilities = ["read"]
}

path "atsapbx/data/coturn/turn" {
  capabilities = ["read"]
}

path "atsapbx/data/alerting/smtp" {
  capabilities = ["read"]
}

path "atsapbx/data/deploy/postgres" {
  capabilities = ["read"]
}

path "atsapbx/data/app/database" {
  capabilities = ["read"]
}
