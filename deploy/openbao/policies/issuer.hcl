# Policy for the host's issuer periodic token: mint response-wrapped
# secret_ids for the six AppRoles (wrap TTL at most 120 s), read their
# non-secret role ids and destroy a replaced secret_id. It cannot log
# in, read a value or change a role.
# Contract: deploy/openbao/layout.md (prod-readiness task 2.0c, design D14.3).
# Deny by default; every path is named exactly (no glob).

path "auth/approle/role/app/secret-id" {
  capabilities     = ["update"]
  min_wrapping_ttl = "1s"
  max_wrapping_ttl = "120s"
}

path "auth/approle/role/app/secret-id-accessor/destroy" {
  capabilities = ["update"]
}

path "auth/approle/role/app/role-id" {
  capabilities = ["read"]
}

path "auth/approle/role/deploy/secret-id" {
  capabilities     = ["update"]
  min_wrapping_ttl = "1s"
  max_wrapping_ttl = "120s"
}

path "auth/approle/role/deploy/secret-id-accessor/destroy" {
  capabilities = ["update"]
}

path "auth/approle/role/deploy/role-id" {
  capabilities = ["read"]
}

path "auth/approle/role/rotate/secret-id" {
  capabilities     = ["update"]
  min_wrapping_ttl = "1s"
  max_wrapping_ttl = "120s"
}

path "auth/approle/role/rotate/secret-id-accessor/destroy" {
  capabilities = ["update"]
}

path "auth/approle/role/rotate/role-id" {
  capabilities = ["read"]
}

path "auth/approle/role/backup/secret-id" {
  capabilities     = ["update"]
  min_wrapping_ttl = "1s"
  max_wrapping_ttl = "120s"
}

path "auth/approle/role/backup/secret-id-accessor/destroy" {
  capabilities = ["update"]
}

path "auth/approle/role/backup/role-id" {
  capabilities = ["read"]
}

path "auth/approle/role/coturn/secret-id" {
  capabilities     = ["update"]
  min_wrapping_ttl = "1s"
  max_wrapping_ttl = "120s"
}

path "auth/approle/role/coturn/secret-id-accessor/destroy" {
  capabilities = ["update"]
}

path "auth/approle/role/coturn/role-id" {
  capabilities = ["read"]
}

path "auth/approle/role/alerting/secret-id" {
  capabilities     = ["update"]
  min_wrapping_ttl = "1s"
  max_wrapping_ttl = "120s"
}

path "auth/approle/role/alerting/secret-id-accessor/destroy" {
  capabilities = ["update"]
}

path "auth/approle/role/alerting/role-id" {
  capabilities = ["read"]
}
