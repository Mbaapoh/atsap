# Policy for the app's OpenBao Agent (AppRole "app"): its own values,
# the engine passwords it is a client of, its two database roles and the
# storage KEK's wrap operations.
# Contract: deploy/openbao/layout.md (prod-readiness task 2.0c, design D14.3).
# Deny by default; every path is named exactly (no glob).

path "atsapbx/data/app/jwt" {
  capabilities = ["read"]
}

path "atsapbx/data/app/smtp" {
  capabilities = ["read"]
}

path "atsapbx/data/app/google_oidc" {
  capabilities = ["read"]
}

path "atsapbx/data/app/licence" {
  capabilities = ["read"]
}

path "atsapbx/data/app/media_signing" {
  capabilities = ["read"]
}

path "atsapbx/data/app/database" {
  capabilities = ["read"]
}

path "atsapbx/data/engine/ari" {
  capabilities = ["read"]
}

path "atsapbx/data/engine/ami" {
  capabilities = ["read"]
}

path "atsapbx/data/coturn/turn" {
  capabilities = ["read"]
}

path "database/static-creds/app" {
  capabilities = ["read"]
}

path "database/static-creds/worker" {
  capabilities = ["read"]
}

path "transit/encrypt/atsapbx-storage-kek" {
  capabilities = ["update"]
}

path "transit/decrypt/atsapbx-storage-kek" {
  capabilities = ["update"]
}

path "transit/rewrap/atsapbx-storage-kek" {
  capabilities = ["update"]
}

path "transit/keys/atsapbx-storage-kek" {
  capabilities = ["read"]
}
