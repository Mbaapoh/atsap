#!/usr/bin/env bash
# K tier (prod-readiness task 1.5, design D3 "Security log", D7): the
# Asterisk security log reaches the host's CrowdSec. Hermetic: bash, awk,
# grep. Checks, per environment, the files bootstrap.sh installs (printed
# with --print-acquis / --print-logrotate, the same functions it writes
# them with), the engine templates, and that the captured failed-REGISTER
# lines in fixtures/asterisk-security.txt match the crowdsecurity/asterisk
# parser.
#
# The fixture's line format was captured from atsap-core (Asterisk 22.11.0)
# running the rendered conf.prod set: an unknown user's REGISTER
# (InvalidAccountID) and a wrong digest response (ChallengeResponseFailed),
# with the documentation addresses below substituted for the client's.
#   198.51.100.23  7 wrong passwords for 1001 in 7 s  -> asterisk_bf
#   198.51.100.77  7 unknown users in 7 s             -> asterisk_bf, asterisk_user_enum
#   203.0.113.50   1 wrong password                   -> nothing
# A replay through CrowdSec itself stays out of the default tiers (design
# D3, "As built (1.4, 1.5)").
#   scripts/server/test/security_log_test.sh
set -euo pipefail
export LC_ALL=C
HERE="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
ROOT="$(cd "$HERE/../../.." && pwd)"
BOOTSTRAP="$ROOT/scripts/server/bootstrap.sh"
FIXTURE="$HERE/fixtures/asterisk-security.txt"
# shellcheck source=scripts/server/test/lib.sh
. "$HERE/lib.sh"

hostenv() { bash "$BOOTSTRAP" --env "$1" --print-host-env | awk -v k="$2" 'index($0, k "=") == 1 { print substr($0, length(k) + 2) }'; }

# The crowdsecurity/asterisk-logs grok patterns (hub, s01-parse) for the
# events its scenarios count (log_type asterisk_failed_auth), as an ERE.
# Group 5 is the source address.
FAILED_AUTH='^(\[[^]]*\] )?SECURITY\[[0-9]+\].* SecurityEvent="(InvalidAccountID|ChallengeResponseFailed|InvalidPassword)",EventTV="[^"]*",Severity="Error",Service="[^"]+",EventVersion="[0-9]+",AccountID="[^"]+",SessionID="[^"]+",LocalAddress="IPV[0-9]+/(UDP|TCP|TLS)/[^/"]+/[0-9]+",RemoteAddress="IPV[0-9]+/(UDP|TCP|TLS)/([^/"]+)/[0-9]+"'

log_dir_per_env_on_host() {
  local s p
  s="$(hostenv staging ASTERISK_LOG_DIR)"; p="$(hostenv production ASTERISK_LOG_DIR)"
  assert_eq "$s" /var/log/atsapbx/staging/asterisk "staging log dir"
  assert_eq "$p" /var/log/atsapbx/production/asterisk "production log dir"
}

acquis_reads_security_log_as_asterisk() {
  local e
  for e in staging production; do
    bash "$BOOTSTRAP" --env "$e" --print-acquis > "$T/acquis.yaml"
    assert_eq "$(grep -A1 '^filenames:' "$T/acquis.yaml" | sed -n 2p)" "  - $(hostenv "$e" ASTERISK_LOG_DIR)/security" "$e acquis file"
    assert_eq "$(grep -c '^  - ' "$T/acquis.yaml")" 1 "$e acquires one file"
    assert_eq "$(grep -A1 '^labels:' "$T/acquis.yaml" | sed -n 2p)" "  type: asterisk" "$e acquis type"
  done
}

bootstrap_installs_collection_and_acquis() {
  # The collection install line (continued over two lines) names
  # crowdsecurity/asterisk, and the acquisition file is written.
  grep -A1 '^cscli collections install' "$BOOTSTRAP" > "$T/install"
  assert_contains "$T/install" 'crowdsecurity/asterisk'
  # Literal script text, not expansions.
  # shellcheck disable=SC2016
  assert_contains "$BOOTSTRAP" 'acquis_conf > "$ACQUIS_FILE"'
  # shellcheck disable=SC2016
  assert_contains "$BOOTSTRAP" 'ACQUIS_FILE="/etc/crowdsec/acquis.d/atsapbx-${ENV_NAME}-asterisk.yaml"'
  # shellcheck disable=SC2016
  assert_contains "$BOOTSTRAP" 'logrotate_conf > "$LOGROTATE_FILE"'
}

logrotate_keeps_14_days() {
  local e dir user
  for e in staging production; do
    bash "$BOOTSTRAP" --env "$e" --print-logrotate > "$T/lr"
    dir="$(hostenv "$e" ASTERISK_LOG_DIR)"
    user=deploy; [ "$e" = production ] && user=deploy-prod
    assert_contains "$T/lr" "${dir}/messages ${dir}/security {"
    assert_eq "$(grep -cE '^ +(daily|rotate 14|maxage 14|copytruncate|missingok)$' "$T/lr")" 5 "$e rotation directives"
    assert_contains "$T/lr" "    su root ${user}"
    ! grep -Eq '^ +(create|postrotate)' "$T/lr" || fail "$e: copytruncate only (Asterisk keeps the file open)"
  done
}

engine_templates_write_security_channel() {
  assert_contains "$ROOT/core/conf.prod/logger.conf.tmpl" 'security => security'
  assert_contains "$ROOT/core/conf.prod/modules.conf.tmpl" 'require = res_security_log.so'
  ! grep -Eq '^ *noload *= *res_security_log' "$ROOT/core/conf.prod/modules.conf.tmpl" || fail "res_security_log noloaded"
  assert_contains "$ROOT/core/conf.prod/logger.conf.tmpl" 'dateformat = %F %T'
}

fixture_lines_match_parser() {
  # Every failed-authentication event parses, with its source address;
  # informational events (ChallengeSent) do not count.
  grep -E 'SecurityEvent="(InvalidAccountID|ChallengeResponseFailed|InvalidPassword)"' "$FIXTURE" > "$T/failed"
  [ -s "$T/failed" ] || fail "no failed-authentication line in the fixture"
  assert_eq "$(grep -cvE "$FAILED_AUTH" "$T/failed" || true)" 0 "failed-auth lines the parser would skip"
  assert_eq "$(grep -E 'SecurityEvent="ChallengeSent"' "$FIXTURE" | grep -cE "$FAILED_AUTH" || true)" 0 "ChallengeSent counted"
  sed -E "s/${FAILED_AUTH//\//\\/}.*/\5/" "$T/failed" | sort | uniq -c | awk '{ print $2 "=" $1 }' > "$T/by_ip"
  assert_eq "$(tr '\n' ' ' < "$T/by_ip")" "198.51.100.23=7 198.51.100.77=7 203.0.113.50=1 " "failures per source"
}

fixture_users_per_source() {
  # asterisk_user_enum counts distinct users per source (capacity 5).
  grep -E "$FAILED_AUTH" "$FIXTURE" | grep -F '/198.51.100.77/' \
    | sed -E 's/.*AccountID="([^"]+)".*/\1/' | sort -u | wc -l > "$T/n"
  assert_eq "$(tr -d ' ' < "$T/n")" 7 "distinct users from the enumerating source"
}

for t in log_dir_per_env_on_host acquis_reads_security_log_as_asterisk \
  bootstrap_installs_collection_and_acquis logrotate_keeps_14_days \
  engine_templates_write_security_channel fixture_lines_match_parser fixture_users_per_source; do
  run_test "$t"
done
finish
