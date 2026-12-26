#!/usr/bin/env bash
# Install local git hooks that enforce docs/COLLABORATION.md:
#   - pre-commit: runs ./scripts/check-collab.sh --pre-commit
#   - pre-push: blocks direct pushes of non-WORKBOARD.md commits to develop/main
#
# Safe to re-run (idempotent). Does not overwrite custom hooks unless they were
# installed by this script (marked with ATSAPBX_COLLAB_HOOK).

set -euo pipefail

ROOT="$(cd "$(dirname "$0")/.." && pwd)"
HOOKS_DIR="$(git -C "$ROOT" rev-parse --git-path hooks)"
mkdir -p "$HOOKS_DIR"

install_hook() {
    local name="$1"
    local target="$HOOKS_DIR/$name"
    local content="$2"

    if [ -f "$target" ] && ! grep -q "ATSAPBX_COLLAB_HOOK" "$target"; then
        echo "SKIP: $target already exists and is not managed by install-hooks.sh" >&2
        return 0
    fi

    printf '%s\n' "$content" > "$target"
    chmod +x "$target"
    echo "Installed $target"
}

PRE_COMMIT_CONTENT='#!/usr/bin/env bash
# ATSAPBX_COLLAB_HOOK
set -euo pipefail
ROOT="$(git rev-parse --show-toplevel)"
if [ -x "$ROOT/scripts/check-collab.sh" ]; then
    exec "$ROOT/scripts/check-collab.sh" --pre-commit
fi
branch="$(git symbolic-ref --quiet --short HEAD 2>/dev/null || echo DETACHED)"
if [ "$branch" = "main" ] || [ "$branch" = "develop" ]; then
    bad="$(git diff --cached --name-only | grep -vx "docs/WORKBOARD.md" || true)"
    if [ -n "$bad" ]; then
        echo "FAIL: direct commit to $branch may only modify docs/WORKBOARD.md (docs/COLLABORATION.md)." >&2
        printf "%s\n" "$bad" >&2
        exit 1
    fi
fi'

PRE_PUSH_CONTENT='#!/usr/bin/env bash
# ATSAPBX_COLLAB_HOOK
set -euo pipefail
# Allow pushing to develop ONLY when every new commit in the push touches
# exclusively docs/WORKBOARD.md (optimistic task locks, COLLABORATION.md §2a).
# Block all direct pushes to main.
while read -r local_ref local_sha remote_ref remote_sha; do
    [ -z "${local_ref:-}" ] && continue
    if [ "$remote_ref" = "refs/heads/main" ]; then
        echo "FAIL: direct push to main is forbidden (docs/COLLABORATION.md §1)." >&2
        exit 1
    fi
    if [ "$remote_ref" = "refs/heads/develop" ]; then
        if [ "$local_sha" = "0000000000000000000000000000000000000000" ]; then
            echo "FAIL: deleting develop is forbidden." >&2
            exit 1
        fi
        range="$local_sha"
        if [ "$remote_sha" != "0000000000000000000000000000000000000000" ]; then
            range="$remote_sha..$local_sha"
        fi
        bad="$(git diff --name-only "$range" | grep -vx "docs/WORKBOARD.md" || true)"
        if [ -n "$bad" ]; then
            echo "FAIL: direct push to develop may only modify docs/WORKBOARD.md (docs/COLLABORATION.md §1, §2a)." >&2
            echo "Offending files:" >&2
            printf "%s\n" "$bad" >&2
            echo "Push to a change/<name> or fix/<name> branch and open a PR into develop." >&2
            exit 1
        fi
    fi
done'

install_hook "pre-commit" "$PRE_COMMIT_CONTENT"
install_hook "pre-push" "$PRE_PUSH_CONTENT"
