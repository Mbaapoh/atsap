# OpenBao server configuration, the same file for staging and production
# (prod-readiness task 2.2, design D14.1). Mounted read-only at
# /openbao/config/openbao.hcl by deploy/docker-compose.server.yml; the
# deploy copies it into <stack>/openbao/. What differs per environment
# (TLS material, audit directory, network) comes from host.env through the
# compose file, never from this file.

ui         = false
log_level  = "info"
log_format = "json"
# No disable_mlock: OpenBao 2.x does not lock memory at all (the field is
# ignored with a warning), which is what the design's disable_mlock asked
# for. The secret-bearing memory must therefore never reach swap: the host
# runs without swap (bootstrap.sh refuses to go on while it is on).

# Single-node integrated Raft on the openbao-data volume.
storage "raft" {
  path    = "/openbao/data"
  node_id = "openbao"
}

# The only listener: TLS with the certificate for openbao.internal issued
# by the stack's internal CA (bootstrap.sh). It is reachable only on the
# internal `secrets` network; no port is published. Prometheus scrapes
# /v1/sys/metrics here without a token (internal listener only).
listener "tcp" {
  address         = "0.0.0.0:8200"
  cluster_address = "0.0.0.0:8201"
  tls_cert_file   = "/openbao/tls/server.crt"
  tls_key_file    = "/openbao/tls/server.key"
  tls_min_version = "tls12"

  # OpenBao 2.x refuses unauthenticated root generation by default. The
  # root token is revoked after configuration (D14.2), so the only way to
  # get one back is the ceremony with the unseal shares (threshold), which
  # must stay unauthenticated; it is reachable from the secrets network
  # only. Rekey stays authenticated (default): it runs with the generated
  # root token.
  disable_unauthed_generate_root_endpoints = false

  telemetry {
    unauthenticated_metrics_access = true
  }
}

api_addr     = "https://openbao.internal:8200"
cluster_addr = "https://openbao.internal:8201"

telemetry {
  prometheus_retention_time = "24h"
  disable_hostname          = true
}

# Two audit devices, so one full disk cannot block every request: OpenBao
# refuses a request only when no device can write. Values are HMAC'd (the
# default). The file is rotated by the host's logrotate, which sends
# SIGHUP to reopen it (bootstrap.sh).
audit "file" "file" {
  options {
    file_path = "/openbao/audit/audit.log"
    mode      = "0600"
  }
}

audit "file" "stdout" {
  options {
    file_path = "stdout"
  }
}
