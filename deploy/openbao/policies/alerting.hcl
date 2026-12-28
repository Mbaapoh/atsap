# Policy for alerting (AppRole "alerting"): the send-only SMTP
# credential.
# Contract: deploy/openbao/layout.md (prod-readiness task 2.0c, design D14.3).
# Deny by default; every path is named exactly (no glob).

path "atsapbx/data/alerting/smtp" {
  capabilities = ["read"]
}
