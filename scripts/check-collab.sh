#!/usr/bin/env bash
# Enforce multi-agent collaboration rules (docs/COLLABORATION.md):
#
#   1. No direct commits to `main` or `develop` unless the ONLY changed file
#      is `docs/WORKBOARD.md` (the optimistic task-lock file, COLLABORATION.md §2a).
#   2. Feature branches follow `change/<name>` or `fix/<name>`.
#   3. `docs/WORKBOARD.md` has no duplicate migration reservations across active
#      claims and no duplicate task locks.
#   4. On a `change/<name>` or `fix/<name>` branch, the branch is claimed in
#      `docs/WORKBOARD.md` (when --require-claim is passed, or during --pre-commit).
#
# Modes:
#   --pre-commit     Check staged files + branch policy + workboard integrity.
#   --require-claim  Also fail if the current feature branch has no claim row.
#   (default)        Check branch policy + workboard integrity.

set -euo pipefail

ROOT="$(cd "$(dirname "$0")/.." && pwd)"
cd "$ROOT"

PRE_COMMIT=0
REQUIRE_CLAIM=0

for arg in "$@"; do
    case "$arg" in
        --pre-commit)
            PRE_COMMIT=1
            REQUIRE_CLAIM=1
            ;;
        --require-claim)
            REQUIRE_CLAIM=1
            ;;
        -h|--help)
            sed -n '2,16p' "$0"
            exit 0
            ;;
        *)
            echo "Unknown option: $arg" >&2
            exit 2
            ;;
    esac
done

failures=0
note_fail() {
    echo "FAIL: $1" >&2
    failures=$((failures + 1))
}

branch="$(git symbolic-ref --quiet --short HEAD 2>/dev/null || echo "DETACHED")"
workboard="docs/WORKBOARD.md"

echo "== 1. Branch & direct-commit policy (branch: $branch) =="

if [ "$branch" = "main" ] || [ "$branch" = "develop" ]; then
    if [ "$PRE_COMMIT" -eq 1 ]; then
        staged="$(git diff --cached --name-only)"
        if [ -n "$staged" ]; then
            non_wb="$(printf '%s\n' "$staged" | grep -vx "$workboard" || true)"
            if [ -n "$non_wb" ]; then
                note_fail "direct commit to '$branch' is forbidden for files other than $workboard (docs/COLLABORATION.md §1, §2a). Offending files:
$non_wb
Switch to a feature branch: git switch -c change/<name> origin/develop (or fix/<name>)."
            fi
        fi
    else
        changed="$(git status --porcelain | awk '{print $NF}')"
        if [ -n "$changed" ]; then
            non_wb="$(printf '%s\n' "$changed" | grep -vx "$workboard" || true)"
            if [ -n "$non_wb" ]; then
                note_fail "working tree on '$branch' modifies files other than $workboard (docs/COLLABORATION.md §1). Use a change/<name> or fix/<name> branch."
            fi
        fi
    fi
elif [ "$branch" != "DETACHED" ]; then
    case "$branch" in
        change/*|fix/*) ;;
        *)
            note_fail "branch '$branch' does not match change/<name> or fix/<name> (docs/COLLABORATION.md §1)."
            ;;
    esac
fi

echo "== 2. Workboard integrity ($workboard) =="

if [ ! -f "$workboard" ]; then
    note_fail "$workboard is missing"
else
    # Extract Active claims table rows (between "## Active claims" and "## Task locks")
    active_rows="$(awk '
        /^## Active claims/ { in_sec=1; next }
        /^## / { in_sec=0 }
        in_sec && /^\|/ && $0 !~ /^\| Change/ && $0 !~ /^\|---/ { print }
    ' "$workboard")"

    # Check for duplicate 4-digit migration reservations across Active claims
    mig_list="$(printf '%s\n' "$active_rows" | awk -F'|' '{print $5}' | grep -oE '\b[0-9]{4}\b' || true)"
    if [ -n "$mig_list" ]; then
        dup_migs="$(printf '%s\n' "$mig_list" | sort | uniq -d)"
        if [ -n "$dup_migs" ]; then
            note_fail "duplicate migration number(s) reserved in $workboard Active claims: $(printf '%s' "$dup_migs" | tr '\n' ' ')"
        fi
    fi

    # Extract Task locks table rows (between "## Task locks" and next "## ")
    lock_rows="$(awk '
        /^## Task locks/ { in_sec=1; next }
        /^## / { in_sec=0 }
        in_sec && /^\|/ && $0 !~ /^\| Task/ && $0 !~ /^\|---/ { print }
    ' "$workboard")"

    if [ -n "$lock_rows" ]; then
        dup_tasks="$(printf '%s\n' "$lock_rows" | awk -F'|' '{gsub(/^[ \t]+|[ \t]+$/, "", $2); print $2}' | sort | uniq -d)"
        if [ -n "$dup_tasks" ]; then
            note_fail "duplicate task lock(s) in $workboard: $dup_tasks"
        fi
    fi

    # If on a feature branch and --require-claim is set, check that this branch is claimed
    # (in local WORKBOARD.md, origin/develop:docs/WORKBOARD.md, or develop:docs/WORKBOARD.md).
    if [ "$REQUIRE_CLAIM" -eq 1 ] && { [ "${branch#change/}" != "$branch" ] || [ "${branch#fix/}" != "$branch" ]; }; then
        claimed=0
        claim_needle="\`$branch\`"
        if printf '%s\n' "$active_rows" | grep -Fq "$claim_needle"; then
            claimed=1
        elif git show "origin/develop:$workboard" 2>/dev/null | grep -Fq "$claim_needle"; then
            claimed=1
        elif git show "develop:$workboard" 2>/dev/null | grep -Fq "$claim_needle"; then
            claimed=1
        fi
        if [ "$claimed" -eq 0 ]; then
            note_fail "branch '$branch' is not claimed in $workboard (or origin/develop:$workboard). Claim it first per docs/COLLABORATION.md §2."
        fi
    fi
fi

if [ "$failures" -ne 0 ]; then
    echo "== $failures collaboration check(s) failed ==" >&2
    exit 1
fi

echo "== collaboration checks passed =="
