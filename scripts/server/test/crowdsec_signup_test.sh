#!/usr/bin/env bash
# K tier for deploy/crowdsec/atsapbx-signup-abuse.yaml (self-signup-google
# task 4.1, design D9/D10).
#
# Checks:
#   1. Structural assertions on the scenario file and D-113's Cameroon web
#      postoverflow allowlist in scripts/server/bootstrap.sh.
#   2. When Docker is available (including GitHub Actions ops-check), replays
#      Traefik JSON access logs inside an ephemeral crowdsecurity/crowdsec
#      container bound to container-loopback only (no bouncer, no CAPI, zero
#      live bans — D-109 DT-8):
#        - 20 requests from 203.0.113.42 -> no alert / no ban
#        - 21 requests from 203.0.113.42 -> 1 atsapbx/signup-abuse ban decision
#        - 21 requests from 127.0.0.1    -> no alert (whitelisted)
#
# Override the image with CROWDSEC_IMAGE=... (pinned default: v1.6.11-slim).
set -euo pipefail
export LC_ALL=C

HERE="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
ROOT="$(cd "$HERE/../../.." && pwd)"
SCENARIO="$ROOT/deploy/crowdsec/atsapbx-signup-abuse.yaml"
BOOTSTRAP="$ROOT/scripts/server/bootstrap.sh"
CROWDSEC_IMAGE="${CROWDSEC_IMAGE:-crowdsecurity/crowdsec:v1.6.11-slim}"

# shellcheck source=scripts/server/test/lib.sh
. "$HERE/lib.sh"

scenario_structure() {
  [ -f "$SCENARIO" ] || fail "missing $SCENARIO"
  assert_contains "$SCENARIO" 'type: leaky'
  assert_contains "$SCENARIO" 'name: atsapbx/signup-abuse'
  assert_contains "$SCENARIO" "evt.Meta.log_type == 'http_access-log'"
  assert_contains "$SCENARIO" "evt.Meta.http_verb == 'POST'"
  assert_contains "$SCENARIO" "evt.Meta.http_path == '/atsapbx.v1.AuthService/BeginGoogleSignUp'"
  assert_contains "$SCENARIO" 'groupby: evt.Meta.source_ip'
  assert_contains "$SCENARIO" 'capacity: 20'
  assert_contains "$SCENARIO" 'leakspeed: 30s'
  assert_contains "$SCENARIO" '  remediation: true'
  assert_contains "$SCENARIO" '  duration: 4h'
}

d113_allowlist_exempts_signup_abuse() {
  [ -f "$BOOTSTRAP" ] || fail "missing $BOOTSTRAP"
  assert_contains "$BOOTSTRAP" 'atsapbx-cameroon-web.yaml'
  assert_contains "$BOOTSTRAP" '!(evt.Overflow.Alert.Scenario contains "ssh")'
  # Scenario name must not contain "ssh", or D-113 would stop exempting CM web traffic.
  local name
  name="$(awk -F': *' '/^name:/{print $2; exit}' "$SCENARIO")"
  assert_eq "$name" "atsapbx/signup-abuse" "scenario name"
  case "$name" in
    *ssh*) fail "scenario name '$name' contains 'ssh' and would bypass D-113 allowlist" ;;
  esac
}

crowdsec_replay_20_vs_21_and_allowlist() {
  if ! command -v docker >/dev/null 2>&1 || ! docker info >/dev/null 2>&1; then
    echo "skip: Docker not available for CrowdSec container replay"
    return 0
  fi

  local out
  out="$(docker run --rm --entrypoint sh \
    -v "$SCENARIO:/tmp/atsapbx-signup-abuse.yaml:ro" \
    "$CROWDSEC_IMAGE" -c '
set -eu
mkdir -p /etc/crowdsec /var/lib/crowdsec/data
cp -r /staging/etc/crowdsec/* /etc/crowdsec/
# Throwaway container-local LAPI on loopback only; no agent daemon, no CAPI, no bouncer.
sed -i "s#0.0.0.0:8080#127.0.0.1:18080#g" /etc/crowdsec/config.yaml /etc/crowdsec/local_api_credentials.yaml
cscli hub update >/dev/null 2>&1
cscli parsers install crowdsecurity/traefik-logs crowdsecurity/http-logs >/dev/null 2>&1
cp /tmp/atsapbx-signup-abuse.yaml /etc/crowdsec/scenarios/atsapbx-signup-abuse.yaml
cscli machines add explain-test --auto --force >/dev/null 2>&1
sed -i "s#0.0.0.0:8080#127.0.0.1:18080#g" /etc/crowdsec/local_api_credentials.yaml
crowdsec -c /etc/crowdsec/config.yaml -no-cs -no-capi >/tmp/lapi.log 2>&1 &
PID=$!
trap "kill $PID 2>/dev/null || true" EXIT
i=0
while [ "$i" -lt 30 ]; do
  if cscli lapi status >/dev/null 2>&1; then break; fi
  sleep 0.2
  i=$((i + 1))
done
cscli lapi status >/dev/null 2>&1 || { cat /tmp/lapi.log >&2; exit 1; }

ts="$(date -u +%Y-%m-%dT%H:%M:%SZ)"
emit() {
  count="$1"; ip="$2"; file="$3"
  : > "$file"
  k=1
  while [ "$k" -le "$count" ]; do
    printf "{\"ClientHost\":\"%s\",\"RequestMethod\":\"POST\",\"RequestPath\":\"/atsapbx.v1.AuthService/BeginGoogleSignUp\",\"DownstreamStatus\":200,\"RequestProtocol\":\"HTTP/2.0\",\"time\":\"%s\",\"StartUTC\":\"%s\",\"i\":%d}\n" \
      "$ip" "$ts" "$ts" "$k" >> "$file"
    k=$((k + 1))
  done
}

run_replay() {
  file="$1"
  cscli alerts delete --all >/dev/null 2>&1 || true
  crowdsec -c /etc/crowdsec/config.yaml -no-api -dsn "file://$file" -type traefik >/tmp/replay.log 2>&1 \
    || { cat /tmp/replay.log >&2; exit 1; }
  cscli alerts list -o json
  echo ""
}

emit 20 203.0.113.42 /tmp/req20.log
emit 21 203.0.113.42 /tmp/req21.log
emit 21 127.0.0.1 /tmp/req21_local.log

echo "===20==="
run_replay /tmp/req20.log
echo "===21==="
run_replay /tmp/req21.log
echo "===LOCAL==="
run_replay /tmp/req21_local.log
')"

  local j20 j21 jl
  j20="$(awk '/^===20===$/{f=1;next} /^===21===$/{f=0} f' <<<"$out")"
  j21="$(awk '/^===21===$/{f=1;next} /^===LOCAL===$/{f=0} f' <<<"$out")"
  jl="$(awk '/^===LOCAL===$/{f=1;next} f' <<<"$out")"

  assert_eq "$(jq -r '[.[]? | select(.scenario=="atsapbx/signup-abuse")] | length' <<<"$j20")" 0 "20 requests must not alert"
  assert_eq "$(jq -r '[.[]? | select(.scenario=="atsapbx/signup-abuse")] | length' <<<"$j21")" 1 "21 requests must raise 1 alert"
  assert_eq "$(jq -r '.[] | select(.scenario=="atsapbx/signup-abuse") | .decisions[0].type' <<<"$j21")" "ban" "21 requests must emit a ban decision"
  assert_eq "$(jq -r '.[] | select(.scenario=="atsapbx/signup-abuse") | .decisions[0].scenario' <<<"$j21")" "atsapbx/signup-abuse" "decision scenario"
  assert_eq "$(jq -r '.[] | select(.scenario=="atsapbx/signup-abuse") | .decisions[0].value' <<<"$j21")" "203.0.113.42" "decision source IP"
  assert_eq "$(jq -r '[.[]? | select(.scenario=="atsapbx/signup-abuse")] | length' <<<"$jl")" 0 "21 loopback requests must be allowlisted"
}

for t in scenario_structure d113_allowlist_exempts_signup_abuse crowdsec_replay_20_vs_21_and_allowlist; do
  run_test "$t"
done
finish
