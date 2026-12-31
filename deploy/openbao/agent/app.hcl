# The app's OpenBao Agent (prod-readiness task 2.4, design D14.5, contract
# deploy/openbao/layout.md "Files the app's Agent renders"). Runs as the
# `openbao-agent` service of deploy/docker-compose.openbao-agent.yml, beside
# the app, on the internal `secrets` network.
#
# - Auth: AppRole `app`. deploy.sh (bao-agent.sh app-secret-id) mints the
#   secret_id response-wrapped with the issuer token, unwraps it itself
#   (checking the wrapping token's creation path) and leaves the plain
#   secret_id on the host's tmpfs (/run/atsapbx/<env>/app-agent, 0640), so
#   this Agent can log in again after its own restart while the secret_id
#   lives (7 days; replaced by every deploy and a daily timer, which also
#   runs after boot: /run is a tmpfs).
# - Files: one per value on the `app-secrets` tmpfs volume, 0400, owned by
#   uid 65532, the app image's user too. The app reads them through
#   <NAME>_FILE. A missing KV entry or field is an error (never an empty
#   or "<no value>" file), so the Agent stays unhealthy instead.
# - Health: `.ready` is rendered last and depends on every value the other
#   files do, so it exists only once they have all been written; the
#   compose healthcheck tests it with `bao policy fmt` (the image has no
#   shell; the file is HCL comments). It lists KV versions only (not
#   secret), which rotate-engine-secrets.sh reads to know the Agent has
#   rendered a rotation.
# - API proxy on a Unix socket in the same volume with the Agent's token
#   (Transit calls, task 2.7).
#
# The server address and CA come from BAO_ADDR / BAO_CACERT in the compose
# file (the K test points them at a dev server).

vault {
  tls_server_name = "openbao.internal"
}

auto_auth {
  method "approle" {
    mount_path = "auth/approle"
    config = {
      role_id_file_path                   = "/run/atsapbx/agent-auth/role_id"
      secret_id_file_path                 = "/run/atsapbx/agent-auth/secret_id"
      remove_secret_id_file_after_reading = false
    }
  }
}

api_proxy {
  use_auto_auth_token = true
}

listener "unix" {
  address     = "/run/atsapbx/secrets/agent.sock"
  tls_disable = true
  socket_mode = "0600"
}

template_config {
  # KV values are re-read this often (a rotation is picked up sooner by an
  # Agent restart, rotate-engine-secrets.sh).
  static_secret_render_interval = "5m"
}

template {
  destination          = "/run/atsapbx/secrets/jwt_key"
  perms                = "0400"
  error_on_missing_key = true
  contents             = "{{ with secret \"atsapbx/data/app/jwt\" }}{{ .Data.data.private_key }}{{ end }}"
}

template {
  destination          = "/run/atsapbx/secrets/jwt_previous_keys"
  perms                = "0400"
  error_on_missing_key = true
  contents             = "{{ with secret \"atsapbx/data/app/jwt\" }}{{ .Data.data.previous_keys }}{{ end }}"
}

template {
  destination          = "/run/atsapbx/secrets/smtp_user"
  perms                = "0400"
  error_on_missing_key = true
  contents             = "{{ with secret \"atsapbx/data/app/smtp\" }}{{ .Data.data.user }}{{ end }}"
}

template {
  destination          = "/run/atsapbx/secrets/smtp_password"
  perms                = "0400"
  error_on_missing_key = true
  contents             = "{{ with secret \"atsapbx/data/app/smtp\" }}{{ .Data.data.password }}{{ end }}"
}

template {
  destination          = "/run/atsapbx/secrets/google_oidc_client_secret"
  perms                = "0400"
  error_on_missing_key = true
  contents             = "{{ with secret \"atsapbx/data/app/google_oidc\" }}{{ .Data.data.client_secret }}{{ end }}"
}

template {
  destination          = "/run/atsapbx/secrets/licence_token"
  perms                = "0400"
  error_on_missing_key = true
  contents             = "{{ with secret \"atsapbx/data/app/licence\" }}{{ .Data.data.token }}{{ end }}"
}

template {
  destination          = "/run/atsapbx/secrets/media_signing_key"
  perms                = "0400"
  error_on_missing_key = true
  contents             = "{{ with secret \"atsapbx/data/app/media_signing\" }}{{ .Data.data.key }}{{ end }}"
}

template {
  destination          = "/run/atsapbx/secrets/ari_password"
  perms                = "0400"
  error_on_missing_key = true
  contents             = "{{ with secret \"atsapbx/data/engine/ari\" }}{{ .Data.data.password }}{{ end }}"
}

template {
  destination          = "/run/atsapbx/secrets/ami_password"
  perms                = "0400"
  error_on_missing_key = true
  contents             = "{{ with secret \"atsapbx/data/engine/ami\" }}{{ .Data.data.password }}{{ end }}"
}

# The two app roles' passwords (task 2.6, design D14.4). Until
# bao-db-static.sh switches a stack, app/database holds them; afterwards it
# holds only source=static and OpenBao's static roles own the passwords.
# The branch not taken is never read, so a stack without static roles
# renders from KV. The Agent re-reads a static credential when its ttl says
# a rotation happened; the app's pool re-reads the file per new connection.
template {
  destination          = "/run/atsapbx/secrets/database_password"
  perms                = "0400"
  error_on_missing_key = true
  contents             = <<-EOT
  {{- with secret "atsapbx/data/app/database" }}{{ if eq (index .Data.data "source") "static" }}{{ with secret "database/static-creds/app" }}{{ .Data.password }}{{ end }}{{ else }}{{ .Data.data.app_password }}{{ end }}{{ end -}}
  EOT
}

template {
  destination          = "/run/atsapbx/secrets/database_worker_password"
  perms                = "0400"
  error_on_missing_key = true
  contents             = <<-EOT
  {{- with secret "atsapbx/data/app/database" }}{{ if eq (index .Data.data "source") "static" }}{{ with secret "database/static-creds/worker" }}{{ .Data.password }}{{ end }}{{ else }}{{ .Data.data.worker_password }}{{ end }}{{ end -}}
  EOT
}

# Last: the readiness marker, as HCL comments: KV versions and, once the
# static roles own the database passwords, each one's last rotation time
# (bao-db-static.sh --rotate-now waits for those). No value.
template {
  destination          = "/run/atsapbx/secrets/.ready"
  perms                = "0600"
  error_on_missing_key = true
  contents             = <<-EOT
  # Rendered by the app's OpenBao Agent: every file above is written.
  {{ with secret "atsapbx/data/app/jwt" }}# app/jwt {{ .Data.metadata.version }}{{ end }}
  {{ with secret "atsapbx/data/app/smtp" }}# app/smtp {{ .Data.metadata.version }}{{ end }}
  {{ with secret "atsapbx/data/app/google_oidc" }}# app/google_oidc {{ .Data.metadata.version }}{{ end }}
  {{ with secret "atsapbx/data/app/licence" }}# app/licence {{ .Data.metadata.version }}{{ end }}
  {{ with secret "atsapbx/data/app/media_signing" }}# app/media_signing {{ .Data.metadata.version }}{{ end }}
  {{ with secret "atsapbx/data/engine/ari" }}# engine/ari {{ .Data.metadata.version }}{{ end }}
  {{ with secret "atsapbx/data/engine/ami" }}# engine/ami {{ .Data.metadata.version }}{{ end }}
  {{ with secret "atsapbx/data/app/database" }}# app/database {{ .Data.metadata.version }}{{ if eq (index .Data.data "source") "static" }}
  {{ with secret "database/static-creds/app" }}# database/app {{ .Data.last_vault_rotation }}{{ end }}
  {{ with secret "database/static-creds/worker" }}# database/worker {{ .Data.last_vault_rotation }}{{ end }}{{ end }}{{ end }}
  EOT
}
