#!/usr/bin/env bash
# K tier (prod-readiness tasks 1.1, 1.4, 1.5, 2.2; design D1, D2, D14.1): the server compose file
# rendered for each environment with the host.env bootstrap writes.
# Needs docker compose (v2.17+, no daemon access) and jq.
#   scripts/server/test/compose_test.sh
set -euo pipefail
export LC_ALL=C
HERE="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
ROOT="$(cd "$HERE/../../.." && pwd)"
COMPOSE_FILE="$ROOT/deploy/docker-compose.server.yml"
BOOTSTRAP="$ROOT/scripts/server/bootstrap.sh"
# shellcheck source=scripts/server/test/lib.sh
. "$HERE/lib.sh"

# stack <env>[-off]: a stack directory as the host has it ($T/<name>), with
# the bootstrap's host.env and a minimal .env. "<env>-off" is the same
# environment bootstrapped with OPENBAO=off (D-110, task 2.10). Built once
# per test (helpers run concurrently in process substitutions and must not
# rewrite it).
stack() {
  local d="$T/$1" env="${1%-off}" mode=on
  [ "$env" = "$1" ] || mode=off
  [ -f "$d/host.env" ] && { echo "$d"; return; }
  mkdir -p "$d"
  cp "$COMPOSE_FILE" "$d/docker-compose.server.yml"
  cp "$ROOT/deploy/docker-compose.openbao.yml" "$d/"
  OPENBAO="$mode" ENGINE_CONF_GID=1001 bash "$BOOTSTRAP" --env "$env" --print-host-env > "$d/host.env"
  printf '%s\n' POSTGRES_DB=asterisk POSTGRES_USER=asterisk POSTGRES_PASSWORD=superuser-k-tier \
    DATABASE_URL=postgres://atsapbx_app:x@postgres:5432/atsapbx > "$d/.env"
  # render-app-env.sh's app.env: .env without its POSTGRES_ lines.
  grep -v '^POSTGRES_' "$d/.env" > "$d/app.env"
  echo "$d"
}

# compose <dir> ...: as deploy.sh runs it: the OpenBao overlay unless
# host.env says OPENBAO=off.
compose() {
  local d="$1" bao=(); shift
  grep -qx 'OPENBAO=off' "$d/host.env" || bao=(-f "$d/docker-compose.openbao.yml")
  IMAGE_TAG=0000000000000000000000000000000000000000 docker compose --env-file "$d/.env" --env-file "$d/host.env" \
    -f "$d/docker-compose.server.yml" "${bao[@]}" "$@"
}

json() { compose "$(stack "$1")" config --format json; }

hostenv() { awk -v k="$2" 'index($0, k "=") == 1 { print substr($0, length(k) + 2) }' "$T/$1/host.env"; }

# published <env>: every published host port, one "<port>/<proto>" per
# line, ranges expanded.
published() {
  json "$1" | jq -r '.services[].ports[]? | "\(.published)/\(.protocol // "tcp")"' \
    | while IFS=/ read -r p proto; do
        if [[ "$p" == *-* ]]; then seq "${p%-*}" "${p#*-}" | sed "s|\$|/$proto|"; else echo "$p/$proto"; fi
      done | sort -u
}

# d2_ports <env>: design D2's port plan for <env>, from host.env.
d2_ports() {
  local e="$1"
  {
    echo "$(hostenv "$e" SIP_PORT)/udp"; echo "$(hostenv "$e" SIP_PORT)/tcp"
    echo "$(hostenv "$e" SIP_TLS_PORT)/tcp"
    seq "$(hostenv "$e" RTP_START)" "$(hostenv "$e" RTP_END)" | sed 's|$|/udp|'
    echo "$(hostenv "$e" TURN_PORT)/udp"; echo "$(hostenv "$e" TURN_PORT)/tcp"
    echo "$(hostenv "$e" TURN_TLS_PORT)/tcp"
    seq "$(hostenv "$e" TURN_RELAY_START)" "$(hostenv "$e" TURN_RELAY_END)" | sed 's|$|/udp|'
  } | sort -u
}

config_valid_per_env() {
  local e
  for e in staging production; do compose "$(stack "$e")" config -q; done
}

host_env_matches_d2_port_plan() {
  stack staging >/dev/null; stack production >/dev/null
  local k e
  for k in SIP_PORT=5160 SIP_TLS_PORT=5161 RTP_START=20000 RTP_END=20199 TURN_PORT=3479 \
    TURN_TLS_PORT=5350 TURN_RELAY_START=49408 TURN_RELAY_END=49535; do
    assert_eq "$(hostenv staging "${k%=*}")" "${k#*=}" "staging ${k%=*}"
  done
  for k in SIP_PORT=5060 SIP_TLS_PORT=5061 RTP_START=10000 RTP_END=10999 TURN_PORT=3478 \
    TURN_TLS_PORT=5349 TURN_RELAY_START=49152 TURN_RELAY_END=49407; do
    assert_eq "$(hostenv production "${k%=*}")" "${k#*=}" "production ${k%=*}"
  done
  for e in staging production; do
    assert_eq "$(hostenv "$e" ATSAPBX_ENV)" "$e" "ATSAPBX_ENV"
  done
}

project_names_and_volumes() {
  local s p
  s="$(json staging)"; p="$(json production)"
  # Staging keeps the running stack's project (and so its volumes).
  assert_eq "$(jq -r .name <<<"$s")" atsapbx "staging project"
  assert_eq "$(jq -r '.volumes["postgres-data"].name' <<<"$s")" atsapbx_postgres-data "staging volume"
  assert_eq "$(jq -r .name <<<"$p")" atsapbx-prod "production project"
  assert_eq "$(jq -r '.volumes["postgres-data"].name' <<<"$p")" atsapbx-prod_postgres-data "production volume"
}

every_service_has_mem_limit() {
  local e missing
  for e in staging production; do
    missing="$(json "$e" | jq -r '.services | to_entries[] | select(.value.mem_limit == null) | .key')"
    assert_eq "$missing" "" "$e services without mem_limit"
  done
}

mailpit_only_on_staging() {
  assert_eq "$(json staging | jq -r '.services | has("mailpit")')" true "staging mailpit"
  assert_eq "$(json production | jq -r '.services | has("mailpit")')" false "production mailpit"
}

published_ports_within_d2_list() {
  local e extra
  for e in staging production; do
    stack "$e" >/dev/null
    extra="$(comm -23 <(published "$e") <(d2_ports "$e"))"
    assert_eq "$extra" "" "$e ports published outside D2's list"
    [ -n "$(published "$e")" ] || fail "$e publishes nothing"
  done
}

no_port_shared_between_envs() {
  stack staging >/dev/null; stack production >/dev/null
  assert_eq "$(comm -12 <(published staging) <(published production))" "" "published ports shared"
  assert_eq "$(comm -12 <(d2_ports staging) <(d2_ports production))" "" "D2 port plans overlap"
}

internal_ports_never_published() {
  local e p
  for e in staging production; do
    for p in 5038 8088 8080 5432 4222 1025 8025 80 443 8200 8201; do
      ! grep -qx "$p/tcp" <<<"$(published "$e")" || fail "$e publishes $p/tcp"
    done
  done
}

engine_conf_mounted_per_template() {
  local want got
  want="$(cd "$ROOT/core/conf.prod" && printf '%s\n' ./*.conf.tmpl | sed 's|^\./||; s|\.tmpl$||' | sort)"
  got="$(json staging | jq -r '.services.asterisk.volumes[] | select(.type == "bind" and (.source | test("/engine-conf/")))
    | select(.read_only == true and .target == ("/etc/asterisk/" + (.source | split("/") | last)))
    | .source | split("/") | last' | sort)"
  assert_eq "$got" "$want" "read-only engine-conf bind mounts"
}

asterisk_reads_engine_conf_group() {
  assert_eq "$(json staging | jq -r '.services.asterisk.group_add | join(",")')" 1001 "group_add"
}

voip_subnets_pinned_and_distinct() {
  local s p
  s="$(json staging | jq -r '.networks.voip.ipam.config[0].subnet')"
  p="$(json production | jq -r '.networks.voip.ipam.config[0].subnet')"
  assert_eq "$s" "$(hostenv staging VOIP_SUBNET)" "staging subnet"
  assert_eq "$p" "$(hostenv production VOIP_SUBNET)" "production subnet"
  [ "$s" != "$p" ] || fail "both stacks on one subnet"
}

traefik_routers_distinct() {
  local s p
  s="$(json staging | jq -r '.services.web.labels | keys[] | select(test("^traefik.http.routers.[^.]+.rule$"))')"
  p="$(json production | jq -r '.services.web.labels | keys[] | select(test("^traefik.http.routers.[^.]+.rule$"))')"
  assert_eq "$s" traefik.http.routers.atsapbx-uat.rule "staging router (unchanged)"
  assert_eq "$p" traefik.http.routers.atsapbx-prod.rule "production router"
}

# Task 1.4: the RTP range and SIP port are one set of numbers in compose,
# the firewall (bootstrap's DOCKER-USER rules) and host.env (rtp.conf).
rtp_and_sip_consistent_with_firewall() {
  local e sip start end
  for e in staging production; do
    stack "$e" >/dev/null
    sip="$(hostenv "$e" SIP_PORT)"; start="$(hostenv "$e" RTP_START)"; end="$(hostenv "$e" RTP_END)"
    # Compose expands the range: every UDP port but SIP's, one to one.
    json "$e" | jq -r --arg sip "$sip" '.services.asterisk.ports[]
      | select(.protocol == "udp" and .published != $sip) | "\(.published) \(.target)"' > "$T/rtp-$e"
    assert_eq "$(awk '$1 != $2' "$T/rtp-$e")" "" "$e RTP published one to one"
    assert_eq "$(cut -d' ' -f1 "$T/rtp-$e" | sort -n | tr '\n' ' ')" "$(seq "$start" "$end" | tr '\n' ' ')" "$e RTP range"
    bash "$BOOTSTRAP" --env "$e" --print-firewall > "$T/fw-$e"
    assert_eq "$(grep -c -- '-I DOCKER-USER' "$T/fw-$e")" 3 "$e jumps"
    assert_contains "$T/fw-$e" "-p udp --dport ${sip} "
    assert_contains "$T/fw-$e" "-p tcp --dport ${sip} "
    assert_contains "$T/fw-$e" "-p udp --dport ${start}:${end} "
  done
}

# Task 1.5: /var/log/asterisk is the host directory CrowdSec acquires.
asterisk_logs_on_host_path() {
  local e src
  for e in staging production; do
    stack "$e" >/dev/null
    src="$(json "$e" | jq -r '.services.asterisk.volumes[] | select(.target == "/var/log/asterisk") | "\(.type) \(.source)"')"
    assert_eq "$src" "bind $(hostenv "$e" ASTERISK_LOG_DIR)" "$e log volume"
  done
  [ "$(hostenv staging ASTERISK_LOG_DIR)" != "$(hostenv production ASTERISK_LOG_DIR)" ] || fail "both stacks log to one directory"
}

# Task 1.7 (review of #21): the superuser password reaches the postgres
# service only, never the app container.
app_never_receives_superuser_password() {
  local e
  for e in staging production; do
    assert_eq "$(json "$e" | jq -r '.services.app.environment.POSTGRES_PASSWORD // "absent"')" absent "$e app env"
    assert_eq "$(json "$e" | jq -r '.services.app.environment.DATABASE_URL // "absent"')" \
      postgres://atsapbx_app:x@postgres:5432/atsapbx "$e app gets its own settings"
    assert_eq "$(json "$e" | jq -r '.services.postgres.environment.POSTGRES_PASSWORD')" superuser-k-tier "$e postgres env"
    assert_eq "$(json "$e" | jq -r '[.services[] | select(.environment.POSTGRES_PASSWORD != null)] | length')" 1 \
      "$e: one service has the superuser password"
  done
}

# Task 2.2: OpenBao is on the internal `secrets` network only, publishes
# nothing (no 8200 anywhere), and the network is pinned per stack (the
# AppRoles bind to it).
openbao_on_internal_secrets_network_only() {
  local e j
  for e in staging production; do
    stack "$e" >/dev/null
    j="$(json "$e")"
    assert_eq "$(jq -r '.services.openbao.ports // [] | length' <<<"$j")" 0 "$e openbao ports"
    assert_eq "$(jq -r '.services.openbao.networks | keys | join(",")' <<<"$j")" secrets "$e openbao networks"
    assert_eq "$(jq -r '.services.openbao.networks.secrets.aliases | join(",")' <<<"$j")" openbao.internal "$e alias"
    assert_eq "$(jq -r '.networks.secrets.internal' <<<"$j")" true "$e secrets network internal"
    # Task 2.6: Postgres joins secrets for OpenBao's database engine; no
    # other voip service does (8200 reachable from secrets only).
    assert_eq "$(jq -r '.services.postgres.networks | keys | join(",")' <<<"$j")" secrets,voip "$e postgres networks"
    assert_eq "$(jq -r '[.services | to_entries[] | select(.value.networks | has("secrets") and has("voip")) | .key] | join(",")' <<<"$j")" postgres "$e only postgres on both networks"
    assert_eq "$(jq -r '.networks.secrets.ipam.config[0].subnet' <<<"$j")" "$(hostenv "$e" SECRETS_SUBNET)" "$e secrets subnet"
    assert_eq "$(jq -r '[.services | to_entries[] | select(.value.labels["traefik.enable"]? == "true") | .key] | join(",")' <<<"$j")" \
      web "$e: only web is routed by Traefik"
    ! grep -q '^820[01]/' <<<"$(published "$e")" || fail "$e publishes 8200/8201"
  done
  [ "$(hostenv staging SECRETS_SUBNET)" != "$(hostenv production SECRETS_SUBNET)" ] || fail "both stacks on one secrets subnet"
  [ "$(hostenv staging SECRETS_SUBNET)" != "$(hostenv staging VOIP_SUBNET)" ] || fail "secrets subnet is the voip one"
}

# Task 2.2: Raft data on the project's openbao-data volume; TLS and config
# read-only; the file audit device on the host path logrotate rotates.
openbao_storage_tls_audit_mounts() {
  local e j
  for e in staging production; do
    stack "$e" >/dev/null
    j="$(json "$e")"
    assert_eq "$(jq -r '.services.openbao.volumes[] | select(.target == "/openbao/data") | "\(.type) \(.source)"' <<<"$j")" \
      "volume openbao-data" "$e data volume"
    assert_eq "$(jq -r '.volumes["openbao-data"].name' <<<"$j")" "$(jq -r .name <<<"$j")_openbao-data" "$e volume name"
    assert_eq "$(jq -r '.services.openbao.volumes[] | select(.target == "/openbao/tls") | "\(.type) \(.source) \(.read_only)"' <<<"$j")" \
      "bind $(hostenv "$e" OPENBAO_TLS_DIR) true" "$e tls mount"
    assert_eq "$(jq -r '.services.openbao.volumes[] | select(.target == "/openbao/config/openbao.hcl") | .read_only' <<<"$j")" true "$e config ro"
    assert_eq "$(jq -r '.services.openbao.volumes[] | select(.target == "/openbao/audit") | "\(.type) \(.source)"' <<<"$j")" \
      "bind $(hostenv "$e" OPENBAO_AUDIT_DIR)" "$e audit mount"
    assert_eq "$(jq -r '.services.openbao.read_only' <<<"$j")" true "$e read-only root fs"
    assert_eq "$(jq -r '.services.openbao.cap_drop | join(",")' <<<"$j")" ALL "$e cap_drop"
  done
  [ "$(hostenv staging OPENBAO_AUDIT_DIR)" != "$(hostenv production OPENBAO_AUDIT_DIR)" ] || fail "one audit directory for both"
  assert_eq "$(hostenv staging OPENBAO_AUDIT_DIR)" /var/lib/atsapbx/staging/openbao-audit "staging audit dir"
}

# Task 2.2, OQ-12b / OQ-12: the unsealer sidecar runs on staging only and
# reads the key directory read-only; production has none to read.
openbao_unsealer_staging_only() {
  local s
  s="$(json staging)"
  assert_eq "$(json production | jq -r '.services | has("openbao-unsealer")')" false "production unsealer"
  assert_eq "$(jq -r '.services["openbao-unsealer"].volumes[] | select(.target == "/run/openbao-unseal") | "\(.source) \(.read_only)"' <<<"$s")" \
    "$(hostenv staging OPENBAO_UNSEAL_DIR) true" "staging unseal key mount"
  assert_eq "$(jq -r '.services["openbao-unsealer"].networks | keys | join(",")' <<<"$s")" secrets "unsealer networks"
  assert_eq "$(hostenv production OPENBAO_UNSEAL_DIR)" "" "production has no unseal key directory"
}

# Task 2.2 (OQ-11, D14.9): our image of the vetted release. The compose tag
# names the OpenBao version; the Dockerfile pins every base by digest.
openbao_image_pinned() {
  local df="$ROOT/deploy/openbao/Dockerfile"
  assert_eq "$(json staging | jq -r .services.openbao.image)" ghcr.io/mbaapoh/atsap-openbao:2.7.4 "openbao image"
  assert_eq "$(grep -c '^FROM ' "$df")" 2 "Dockerfile stages"
  assert_eq "$(grep '^FROM ' "$df" | grep -vc '@sha256:[0-9a-f]\{64\}' || true)" 0 "a FROM without a digest"
  assert_contains "$df" "quay.io/openbao/openbao@sha256:6e7c059d654591ae0bc342e9d86d7f8e8c63ecc3353d1b7ea9087da302969908"
  assert_contains "$df" "gcr.io/distroless/static-debian12:nonroot@sha256:"
}

# Task 2.2: the server configuration's static rules (the runtime lint is
# bao_server_test.sh, which starts a server on it).
openbao_server_config_rules() {
  local c="$ROOT/deploy/openbao/openbao.hcl"
  # OpenBao 2.x has no mlock (an unknown field warns); bootstrap warns on swap (accepted risk, D-109).
  ! grep -qE '^[[:space:]]*disable_mlock' "$c" || fail "disable_mlock set (unknown to OpenBao 2.x)"
  assert_contains "$c" 'disable_unauthed_generate_root_endpoints = false'
  assert_contains "$c" 'storage "raft"'
  assert_contains "$c" 'path    = "/openbao/data"'
  assert_contains "$c" 'tls_cert_file   = "/openbao/tls/server.crt"'
  assert_contains "$c" 'unauthenticated_metrics_access = true'
  assert_contains "$c" 'audit "file" "file"'
  assert_contains "$c" 'file_path = "/openbao/audit/audit.log"'
  assert_contains "$c" 'audit "file" "stdout"'
  assert_not_contains "$c" 'tls_disable'
  assert_eq "$(grep -c '^listener ' "$c")" 1 "one listener"
}

# Task 2.4: the OpenBao Agent overlay (a migrated stack). ojson <env>: the
# server file plus docker-compose.openbao-agent.yml, as deploy.sh runs it.
ojson() {
  local d; d="$(stack "$1")"
  cp "$ROOT/deploy/docker-compose.openbao-agent.yml" "$d/"
  OPENBAO_RUN_DIR="/run/atsapbx/$1" ENGINE_CONF_DIR="/run/atsapbx/$1/engine-conf" \
    compose "$d" -f "$d/docker-compose.openbao-agent.yml" config --format json
}

openbao_agent_overlay() {
  local e j
  for e in staging production; do
    j="$(ojson "$e")"
    # The Agent: on the secrets network only, hardened, no port, the
    # deploy user's group for the secret_id files, healthy on .ready.
    assert_eq "$(jq -r '.services["openbao-agent"].networks | keys | join(",")' <<<"$j")" secrets "$e agent networks"
    assert_eq "$(jq -r '.services["openbao-agent"].ports // [] | length' <<<"$j")" 0 "$e agent ports"
    assert_eq "$(jq -r '.services["openbao-agent"].read_only' <<<"$j")" true "$e agent read-only"
    assert_eq "$(jq -r '.services["openbao-agent"].cap_drop | join(",")' <<<"$j")" ALL "$e agent cap_drop"
    assert_eq "$(jq -r '.services["openbao-agent"].group_add | join(",")' <<<"$j")" 1001 "$e agent group"
    assert_eq "$(jq -r '.services["openbao-agent"].image' <<<"$j")" "$(jq -r '.services.openbao.image' <<<"$j")" "$e agent image = server image"
    assert_eq "$(jq -r '.services["openbao-agent"].volumes[] | select(.target == "/run/atsapbx/agent-auth") | "\(.source) \(.read_only)"' <<<"$j")" \
      "/run/atsapbx/$e/app-agent true" "$e secret_id mount"
    assert_eq "$(jq -r '.services["openbao-agent"].healthcheck.test | join(" ")' <<<"$j")" \
      "CMD /usr/bin/bao policy fmt /run/atsapbx/secrets/.ready" "$e agent healthcheck"
    # The app: never on the secrets network, waits for the Agent, reads the
    # tmpfs volume read-only, and every *_FILE points into it.
    assert_eq "$(jq -r '.services.app.networks | keys | join(",")' <<<"$j")" voip "$e app networks"
    assert_eq "$(jq -r '.services.app.depends_on["openbao-agent"].condition' <<<"$j")" service_started "$e app starts with the Agent (waits for .ready itself)"
    assert_eq "$(jq -r '.services.app.volumes[] | select(.target == "/run/atsapbx/secrets") | "\(.source) \(.read_only)"' <<<"$j")" \
      "app-secrets true" "$e app secrets mount"
    assert_eq "$(jq -r '[.services.app.environment | to_entries[] | select(.key | endswith("_FILE")) | .value | startswith("/run/atsapbx/secrets/")] | all' <<<"$j")" \
      true "$e *_FILE paths"
    # 2.8: the app probes OpenBao through its Agent's socket (degrading check).
    assert_eq "$(jq -r '.services.app.environment.OPENBAO_AGENT_SOCKET' <<<"$j")" /run/atsapbx/secrets/agent.sock "$e agent socket"
    assert_eq "$(jq -r '.services.app.environment.ATSAPBX_SECRETS_READY_PATH' <<<"$j")" /run/atsapbx/secrets/.ready "$e ready file"
    assert_eq "$(jq -r '[.services.app.environment | keys[] | select(endswith("_FILE"))] | length' <<<"$j")" 11 "$e *_FILE count"
    assert_eq "$(jq -r '.volumes["app-secrets"].driver_opts.type' <<<"$j")" tmpfs "$e app-secrets is tmpfs"
    # The engine configuration from the run directory (tmpfs), never
    # created by Docker when missing.
    assert_eq "$(jq -r '[.services.asterisk.volumes[] | select(.target | startswith("/etc/asterisk/")) | .source | startswith("/run/atsapbx/'"$e"'/engine-conf/")] | all' <<<"$j")" \
      true "$e engine-conf on the run directory"
    assert_eq "$(jq -r '[.services.asterisk.volumes[] | select(.target | startswith("/etc/asterisk/")) | .bind.create_host_path] | unique | join(",")' <<<"$j")" \
      false "$e create_host_path"
  done
}

# Task 2.10 (D-110): OpenBao off for a self-hosted install. No OpenBao
# service or volume, host.env names no OpenBao directory, and the rest of
# the stack (ports, services) is the same as with OpenBao on.
openbao_off_mode() {
  local e on off
  for e in staging production; do
    on="$(json "$e")"
    off="$(json "$e-off")"
    assert_eq "$(hostenv "$e" OPENBAO)" on "$e default OPENBAO"
    assert_eq "$(hostenv "$e-off" OPENBAO)" off "$e-off OPENBAO"
    assert_eq "$(hostenv "$e-off" OPENBAO_TLS_DIR)$(hostenv "$e-off" OPENBAO_AUDIT_DIR)$(hostenv "$e-off" OPENBAO_UNSEAL_DIR)" "" "$e-off OpenBao dirs"
    assert_eq "$(jq -r '[.services | keys[] | select(startswith("openbao"))] | length' <<<"$off")" 0 "$e-off openbao services"
    assert_eq "$(jq -r '.volumes | has("openbao-data")' <<<"$off")" false "$e-off openbao volume"
    assert_eq "$(jq -r '[.services | keys[] | select(startswith("openbao") | not)] | join(",")' <<<"$off")" \
      "$(jq -r '[.services | keys[] | select(startswith("openbao") | not)] | join(",")' <<<"$on")" "$e same services otherwise"
    assert_eq "$(jq -r '[.services[].ports[]?.published] | sort | join(",")' <<<"$off")" \
      "$(jq -r '[.services[].ports[]?.published] | sort | join(",")' <<<"$on")" "$e same published ports"
  done
  # With OpenBao on, the server and its data volume come from the overlay.
  assert_eq "$(json production | jq -r '.services | has("openbao")')" true "production openbao"
  assert_eq "$(json staging | jq -r '[.services | has("openbao"), has("openbao-unsealer")] | join(",")')" true,true "staging openbao + unsealer"
}

# pbx-voicemail 4.4: deploy/web/Caddyfile must proxy /media/rec/* to app:8080
# without falling through to the SPA file_server, and exclude /media/rec/*
# from response compression so WAV Range streaming stays intact.
web_caddyfile_routes() {
  local cf="$ROOT/deploy/web/Caddyfile"
  assert_contains "$cf" 'not path /media/rec/*'
  assert_contains "$cf" 'encode @compressible zstd gzip'
  assert_contains "$cf" 'handle /media/rec/*'
  assert_contains "$cf" 'handle @api'
  assert_contains "$cf" 'handle /healthz'
  assert_contains "$cf" 'handle /readyz'
  assert_contains "$cf" 'handle /ws'
  # /media/rec/* block must proxy to app:8080.
  awk '/handle \/media\/rec\/\*/{f=1} f && /reverse_proxy app:8080/{ok=1; exit} f && /^\t}/{exit} END{exit !ok}' "$cf" \
    || fail "Caddyfile handle /media/rec/* does not reverse_proxy app:8080"
}

for t in config_valid_per_env host_env_matches_d2_port_plan project_names_and_volumes \
  every_service_has_mem_limit mailpit_only_on_staging published_ports_within_d2_list \
  no_port_shared_between_envs internal_ports_never_published engine_conf_mounted_per_template \
  asterisk_reads_engine_conf_group voip_subnets_pinned_and_distinct traefik_routers_distinct \
  rtp_and_sip_consistent_with_firewall asterisk_logs_on_host_path app_never_receives_superuser_password \
  openbao_on_internal_secrets_network_only openbao_storage_tls_audit_mounts openbao_unsealer_staging_only \
  openbao_image_pinned openbao_server_config_rules openbao_agent_overlay openbao_off_mode \
  web_caddyfile_routes; do
  run_test "$t"
done
finish
