#!/usr/bin/env bash
# Enforce multi-agent collaboration rules (docs/COLLABORATION.md):
#
#   1. No direct commits to `main` or `develop` unless the ONLY changed file
#      is `docs/WORKBOARD.md` (the optimistic task-lock file, COLLABORATION.md §2a)
#      or a change lock in `openspec/locks/`.
#   2. Feature branches follow Gitflow: `feat/<change-id>`, `change/<name>`,
#      `feature/<name>`, `fix/<name>`, `bugfix/<name>`, `chore/<name>`,
#      `release/<version>`, or `hotfix/<name>`.
#   3. `docs/WORKBOARD.md` has no duplicate migration reservations across active
#      claims and no duplicate task locks.
#   4. On a feature branch, the branch is claimed in `docs/WORKBOARD.md` or by
#      `openspec/locks/<change-id>.lock.json` (when --require-claim is passed,
#      or during --pre-commit).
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
            sed -n '2,19p' "$0"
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

if [ -n "${GITHUB_HEAD_REF:-}" ]; then
    branch="$GITHUB_HEAD_REF"
else
    branch="$(git symbolic-ref --quiet --short HEAD 2>/dev/null || echo "DETACHED")"
fi
workboard="docs/WORKBOARD.md"
lock_files='^(docs/WORKBOARD\.md|openspec/locks/(\.gitkeep|[^/]+\.lock\.json))$'

echo "== 1. Branch & direct-commit policy (branch: $branch) =="

if [ "$branch" = "main" ] || [ "$branch" = "develop" ]; then
    if [ "$PRE_COMMIT" -eq 1 ]; then
        staged="$(git diff --cached --name-only)"
        if [ -n "$staged" ]; then
            non_wb="$(printf '%s\n' "$staged" | grep -vE "$lock_files" || true)"
            if [ -n "$non_wb" ]; then
                note_fail "direct commit to '$branch' is forbidden for files other than $workboard and openspec/locks/ (docs/COLLABORATION.md §1, §2a). Offending files:
$non_wb
Claim the change with ./scripts/openspec-claim.sh, or: git switch -c fix/<name> origin/develop."
            fi
        fi
    else
        changed="$(git status --porcelain | awk '$1 != "??" {print $NF}')"
        if [ -n "$changed" ]; then
            non_wb="$(printf '%s\n' "$changed" | grep -vE "$lock_files" || true)"
            if [ -n "$non_wb" ]; then
                note_fail "working tree on '$branch' modifies files other than $workboard and openspec/locks/ (docs/COLLABORATION.md §1). Use a feat/<change-id> or fix/<name> branch."
            fi
        fi
    fi
elif [ "$branch" != "DETACHED" ]; then
    case "$branch" in
        feat/*|change/*|feature/*|fix/*|bugfix/*|chore/*|release/*|hotfix/*) ;;
        *)
            note_fail "branch '$branch' does not match Gitflow naming: feat/<change-id>, fix/<name>, change/<name>, feature/<name>, bugfix/<name>, chore/<name>, release/<version>, or hotfix/<name> (docs/COLLABORATION.md §1)."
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
        # Check exact duplicate task labels
        dup_tasks="$(printf '%s\n' "$lock_rows" | awk -F'|' '{gsub(/^[ \t]+|[ \t]+$/, "", $2); print $2}' | sort | uniq -d)"
        if [ -n "$dup_tasks" ]; then
            note_fail "duplicate task lock(s) in $workboard: $dup_tasks"
        fi

        # Check overlapping numeric task ranges within the same change (e.g. `1.4` vs `1.3–1.5`)
        if command -v python3 >/dev/null 2>&1; then
            overlap_err="$(LOCK_ROWS="$lock_rows" python3 - <<'PY'
import os, re, sys
seen = {}
overlaps = []
for line in os.environ.get("LOCK_ROWS", "").splitlines():
    parts = [p.strip() for p in line.split("|")]
    if len(parts) < 3:
        continue
    task_col = parts[1]
    m_chg = re.search(r"`([^`]+)`", task_col)
    if not m_chg:
        continue
    chg = m_chg.group(1)
    rest = task_col[m_chg.end():]
    # Match ranges like 1.3–1.5 or 1.3-1.5 or single tasks like 1.4
    for m in re.finditer(r"\b(\d+)\.(\d+)(?:\s*[–-]\s*(\d+)\.(\d+))?\b", rest):
        s_maj, s_min = int(m.group(1)), int(m.group(2))
        if m.group(3) and m.group(4):
            e_maj, e_min = int(m.group(3)), int(m.group(4))
            ids = [f"{s_maj}.{n}" for n in range(s_min, e_min + 1)] if s_maj == e_maj else [f"{s_maj}.{s_min}", f"{e_maj}.{e_min}"]
        else:
            ids = [f"{s_maj}.{s_min}"]
        for tid in ids:
            key = (chg, tid)
            if key in seen:
                overlaps.append(f"{chg} {tid} ('{seen[key]}' overlaps '{task_col}')")
            else:
                seen[key] = task_col
if overlaps:
    print("; ".join(overlaps))
    sys.exit(1)
PY
)" || note_fail "overlapping task lock(s) in $workboard: $overlap_err"
        fi
    fi

    # If on a feature branch and --require-claim is set, check that this branch
    # (or its parent change/<name> claim for helper branches change/<name>-<slice>)
    # is claimed in local WORKBOARD.md, origin/develop:docs/WORKBOARD.md, or develop:docs/WORKBOARD.md.
    if [ "$REQUIRE_CLAIM" -eq 1 ] && [ "$branch" != "main" ] && [ "$branch" != "develop" ] && [ "$branch" != "DETACHED" ]; then
        is_branch_claimed() {
            local target="$1"
            local claims_text="$2"
            local claimed_branches
            claimed_branches="$(printf '%s\n' "$claims_text" | awk -F'|' '{print $4}' | grep -oE '`(feat|change|feature|fix|bugfix|chore|release|hotfix)/[^`]+`' | tr -d '`' || true)"
            local cb
            for cb in $claimed_branches; do
                if [ "$target" = "$cb" ]; then
                    return 0
                fi
                # Allow helper branch change/<name>-<slice> or feature/<name>-<slice> when parent is claimed
                case "$cb" in
                    change/*|feature/*)
                        case "$target" in
                            "${cb}-"*) return 0 ;;
                        esac
                        ;;
                esac
            done
            return 1
        }

        extract_active_claims() {
            awk '
                /^## Active claims/ { in_sec=1; next }
                /^## / { in_sec=0 }
                in_sec && /^\|/ && $0 !~ /^\| Change/ && $0 !~ /^\|---/ { print }
            '
        }

        # openspec-claim.sh pushes the lock to develop before it creates the branch.
        # A whole change is on feat/<change-id>, one task on change/<change-id>-<n>-<m>.
        lock_file="openspec/locks/${branch#*/}.lock.json"
        lock_names_branch() { grep -qF "\"branch\": \"$branch\"" <<<"$1"; }

        claimed=0
        if lock_names_branch "$(cat "$lock_file" 2>/dev/null)" \
            || lock_names_branch "$(git show "origin/develop:$lock_file" 2>/dev/null)"; then
            claimed=1
        elif is_branch_claimed "$branch" "$active_rows"; then
            claimed=1
        elif orig_rows="$(git show "origin/develop:$workboard" 2>/dev/null | extract_active_claims)" && is_branch_claimed "$branch" "$orig_rows"; then
            claimed=1
        elif dev_rows="$(git show "develop:$workboard" 2>/dev/null | extract_active_claims)" && is_branch_claimed "$branch" "$dev_rows"; then
            claimed=1
        fi
        if [ "$claimed" -eq 0 ]; then
            note_fail "branch '$branch' has no lock in openspec/locks/ and no claim in $workboard (here or on origin/develop). Claim it first: ./scripts/openspec-claim.sh, or docs/COLLABORATION.md §2."
        fi
    fi
fi

if [ "$failures" -ne 0 ]; then
    echo "== $failures collaboration check(s) failed ==" >&2
    exit 1
fi

echo "== collaboration checks passed =="
