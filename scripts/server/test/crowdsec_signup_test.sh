#!/usr/bin/env bash
# Structural + hubtest verification for deploy/crowdsec/atsapbx-signup-abuse.yaml
# (self-signup-google task 4.1). In CI's ephemeral job (or any host with cscli
# installed), replays 20 requests (no overflow) and 21 requests (overflow -> ban).
# Note: zero live bans against runners or staging (D-109 DT-8).
set -euo pipefail

ROOT="$(cd "$(dirname "$0")/../../.." && pwd)"
SCENARIO="$ROOT/deploy/crowdsec/atsapbx-signup-abuse.yaml"

[ -f "$SCENARIO" ] || { echo "FAIL: missing $SCENARIO" >&2; exit 1; }

grep -qx 'type: leaky' "$SCENARIO" || { echo "FAIL: expected type: leaky" >&2; exit 1; }
grep -qx 'name: atsapbx/signup-abuse' "$SCENARIO" || { echo "FAIL: expected name: atsapbx/signup-abuse" >&2; exit 1; }
grep -q '/atsapbx.v1.AuthService/BeginGoogleSignUp' "$SCENARIO" || { echo "FAIL: missing BeginGoogleSignUp filter" >&2; exit 1; }
grep -qx 'capacity: 20' "$SCENARIO" || { echo "FAIL: expected capacity: 20" >&2; exit 1; }
grep -qx 'leakspeed: 30s' "$SCENARIO" || { echo "FAIL: expected leakspeed: 30s" >&2; exit 1; }
grep -qx '  duration: 4h' "$SCENARIO" || { echo "FAIL: expected duration: 4h" >&2; exit 1; }
grep -qx '  remediation: true' "$SCENARIO" || { echo "FAIL: expected remediation: true" >&2; exit 1; }
grep -qx 'groupby: evt.Meta.source_ip' "$SCENARIO" || { echo "FAIL: expected groupby: evt.Meta.source_ip" >&2; exit 1; }

echo "ok: scenario structure validated ($SCENARIO)"

if ! command -v cscli >/dev/null 2>&1; then
  echo "skip: cscli not installed locally (run replay test via crowdsecurity/crowdsec container or CI)"
  exit 0
fi

WORK="$(mktemp -d)"
trap 'rm -rf "$WORK"' EXIT

emit_traefik_log() {
  local count="$1" out="$2"
  local i ts
  ts="2027-01-02T12:00:00Z"
  : > "$out"
  for i in $(seq 1 "$count"); do
    printf '{"ClientHost":"203.0.113.42","RequestMethod":"POST","RequestPath":"/atsapbx.v1.AuthService/BeginGoogleSignUp","DownstreamStatus":200,"time":"%s","StartUTC":"%s","i":%d}\n' \
      "$ts" "$ts" "$i" >> "$out"
  done
}

emit_traefik_log 20 "$WORK/req20.log"
emit_traefik_log 21 "$WORK/req21.log"

out20="$(cscli explain --file "$WORK/req20.log" --type traefik -c "$SCENARIO" 2>&1 || true)"
if grep -q 'overflow' <<<"$out20"; then
  echo "FAIL: 20 requests unexpectedly triggered overflow" >&2
  echo "$out20" >&2
  exit 1
fi
echo "ok: 20 requests did not trigger overflow"

out21="$(cscli explain --file "$WORK/req21.log" --type traefik -c "$SCENARIO" 2>&1 || true)"
if ! grep -q 'atsapbx/signup-abuse' <<<"$out21"; then
  echo "FAIL: 21 requests did not trigger atsapbx/signup-abuse" >&2
  echo "$out21" >&2
  exit 1
fi
echo "ok: 21 requests triggered atsapbx/signup-abuse"
