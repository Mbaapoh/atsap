#!/usr/bin/env bash
# K tier (prod-readiness tasks 1.1, 1.4, 1.5; design D1, D2): the server compose file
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

# stack <env>: a stack directory as the host has it ($T/<env>), with the
# bootstrap's host.env and a minimal .env. Built once per test (helpers run
# concurrently in process substitutions and must not rewrite it).
stack() {
  local d="$T/$1"
  [ -f "$d/host.env" ] && { echo "$d"; return; }
  mkdir -p "$d"
  cp "$COMPOSE_FILE" "$d/docker-compose.server.yml"
  ENGINE_CONF_GID=1001 bash "$BOOTSTRAP" --env "$1" --print-host-env > "$d/host.env"
  printf '%s\n' POSTGRES_DB=asterisk POSTGRES_USER=asterisk POSTGRES_PASSWORD=superuser-k-tier \
    DATABASE_URL=postgres://atsapbx_app:x@postgres:5432/atsapbx > "$d/.env"
  # render-app-env.sh's app.env: .env without its POSTGRES_ lines.
  grep -v '^POSTGRES_' "$d/.env" > "$d/app.env"
  echo "$d"
}

compose() {
  local d="$1"; shift
  IMAGE_TAG=0000000000000000000000000000000000000000 docker compose --env-file "$d/.env" --env-file "$d/host.env" -f "$d/docker-compose.server.yml" "$@"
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
    for p in 5038 8088 8080 5432 4222 1025 8025 80 443; do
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

for t in config_valid_per_env host_env_matches_d2_port_plan project_names_and_volumes \
  every_service_has_mem_limit mailpit_only_on_staging published_ports_within_d2_list \
  no_port_shared_between_envs internal_ports_never_published engine_conf_mounted_per_template \
  asterisk_reads_engine_conf_group voip_subnets_pinned_and_distinct traefik_routers_distinct \
  rtp_and_sip_consistent_with_firewall asterisk_logs_on_host_path app_never_receives_superuser_password; do
  run_test "$t"
done
finish
