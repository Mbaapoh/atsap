# The deploy's one-shot OpenBao Agent (prod-readiness task 2.5, design
# D14.5). bao-agent.sh render-deploy runs it in a throwaway container of
# the OpenBao image (`docker run --rm`, read-only, no capabilities), as the
# stack's deploy user, on the internal `secrets` network.
#
# - Auth: AppRole `deploy`, with the response-wrapped secret_id the deploy
#   minted with the issuer token (one use, 15 minutes). The Agent unwraps
#   it, checking it was created at the deploy role's secret-id path, and
#   deletes the file; a wrapping token seen twice or late is refused.
# - exit_after_auth: authenticate once, render every template once, exit.
#   A missing KV entry or field fails the run (exit_on_retry_failure), so
#   the deploy refuses before anything restarts.
# - Output: one file per value, named as slice 1's secret files, 0600, on
#   the host's root-only tmpfs (/run/atsapbx/<env>/deploy/secrets). The
#   deploy hands that directory to render-engine-conf.sh --no-generate and
#   set-db-roles.sh, then shreds it.
#
# The server address and CA come from BAO_ADDR / BAO_CACERT in the compose
# file (the K test points them at a dev server).

exit_after_auth = true

vault {
  tls_server_name = "openbao.internal"
  retry {
    num_retries = 3
  }
}

auto_auth {
  method "approle" {
    mount_path = "auth/approle"
    config = {
      role_id_file_path                   = "/run/atsapbx/deploy/auth/role_id"
      secret_id_file_path                 = "/run/atsapbx/deploy/auth/secret_id"
      secret_id_response_wrapping_path    = "auth/approle/role/deploy/secret-id"
      remove_secret_id_file_after_reading = true
    }
  }
}

template_config {
  exit_on_retry_failure = true
}

template {
  destination          = "/run/atsapbx/deploy/secrets/ari_password"
  perms                = "0600"
  error_on_missing_key = true
  contents             = "{{ with secret \"atsapbx/data/engine/ari\" }}{{ .Data.data.password }}{{ end }}"
}

template {
  destination          = "/run/atsapbx/deploy/secrets/ami_password"
  perms                = "0600"
  error_on_missing_key = true
  contents             = "{{ with secret \"atsapbx/data/engine/ami\" }}{{ .Data.data.password }}{{ end }}"
}

template {
  destination          = "/run/atsapbx/deploy/secrets/engine_db_password"
  perms                = "0600"
  error_on_missing_key = true
  contents             = "{{ with secret \"atsapbx/data/engine/asterisk_engine\" }}{{ .Data.data.password }}{{ end }}"
}

template {
  destination          = "/run/atsapbx/deploy/secrets/postgres_password"
  perms                = "0600"
  error_on_missing_key = true
  contents             = "{{ with secret \"atsapbx/data/deploy/postgres\" }}{{ .Data.data.password }}{{ end }}"
}

# The app roles (task 2.6): while app/database holds their passwords, the
# privileged stage sets them; once bao-db-static.sh has switched the stack
# (source=static), OpenBao's static roles own them, these two files are
# empty and db_source tells deploy.sh to leave both roles alone.
template {
  destination          = "/run/atsapbx/deploy/secrets/db_source"
  perms                = "0600"
  error_on_missing_key = true
  contents             = "{{ with secret \"atsapbx/data/app/database\" }}{{ if eq (index .Data.data \"source\") \"static\" }}static{{ else }}kv{{ end }}{{ end }}"
}

template {
  destination          = "/run/atsapbx/deploy/secrets/app_db_password"
  perms                = "0600"
  error_on_missing_key = true
  contents             = "{{ with secret \"atsapbx/data/app/database\" }}{{ if ne (index .Data.data \"source\") \"static\" }}{{ .Data.data.app_password }}{{ end }}{{ end }}"
}

template {
  destination          = "/run/atsapbx/deploy/secrets/worker_db_password"
  perms                = "0600"
  error_on_missing_key = true
  contents             = "{{ with secret \"atsapbx/data/app/database\" }}{{ if ne (index .Data.data \"source\") \"static\" }}{{ .Data.data.worker_password }}{{ end }}{{ end }}"
}

# OpenBao's own database login (task 2.6): bao-db-static.sh --prepare puts
# a first password here, the privileged stage creates atsap_bao_rotator
# with it, and --enable hands it to the database engine, rotates it with
# rotate-root (so no person knows the current one) and removes the field.
# Empty when absent.
template {
  destination          = "/run/atsapbx/deploy/secrets/bao_rotator_password"
  perms                = "0600"
  error_on_missing_key = true
  contents             = "{{ with secret \"atsapbx/data/deploy/postgres\" }}{{ with index .Data.data \"bao_rotator_password\" }}{{ . }}{{ end }}{{ end }}"
}
