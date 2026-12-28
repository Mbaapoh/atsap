# Shared helpers for the scripts/server K-tier tests (sourced).
# shellcheck shell=bash
FAILS=0
PASSES=0

# run_test <name>: runs the function <name> in a subshell with a fresh
# temporary directory in $T, and records PASS or FAIL.
run_test() {
  local name="$1" out rc
  T="$(mktemp -d)"
  export T
  set +e
  out="$( (set -euo pipefail; "$name") 2>&1)"
  rc=$?
  set -e
  rm -rf "$T"
  if [ "$rc" -eq 0 ]; then
    PASSES=$((PASSES + 1)); echo "PASS $name"
  else
    FAILS=$((FAILS + 1)); echo "FAIL $name"; printf '%s\n' "$out" | sed 's/^/    /'
  fi
}

fail() { echo "assertion failed: $*" >&2; return 1; }

assert_eq() { [ "$1" = "$2" ] || fail "expected '$2', got '$1'${3:+ ($3)}"; }

assert_contains() { grep -qF -- "$2" "$1" || fail "$1 does not contain '$2'"; }

assert_not_contains() { ! grep -qF -- "$2" "$1" || fail "$1 contains '$2'"; }

mode_of() { stat -c '%a' "$1"; }

finish() {
  echo "${PASSES} passed, ${FAILS} failed"
  [ "$FAILS" -eq 0 ]
}
