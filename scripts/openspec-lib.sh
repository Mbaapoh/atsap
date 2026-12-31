#!/usr/bin/env bash
# Shared by scripts/openspec-*.sh. Source it; it does nothing when run.
set -euo pipefail

ROOT="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
BASE="develop"
BASE_REF="origin/$BASE"
# The first entry is always the main checkout, even from a linked worktree.
MAIN_WT="$(git -C "$ROOT" worktree list --porcelain | sed -n '1s/^worktree //p')"

die() { echo "openspec: $1" >&2; exit "${2:-1}"; }
route() { python3 "$ROOT/scripts/openspec_route.py" "$@"; }
fetch() { git -C "$ROOT" fetch --quiet origin; }
worktree_of() { echo "$(dirname "$MAIN_WT")/atsap-$1"; }

require_id() {
    [[ "${1:-}" =~ ^[a-z0-9][a-z0-9.-]*$ ]] || die "invalid change id '${1:-}'" 2
}

# push_lock <change-id> <json text, or empty to delete> <message>
# Commits the lock on top of origin/develop and pushes it. The commit is built
# with a temporary index, so no checkout, index or local branch is touched,
# and a rejected push leaves nothing to reset.
push_lock() {
    local path="openspec/locks/$1.lock.json" json="$2" msg="$3" parent index blob tree commit rc=0
    parent="$(git -C "$ROOT" rev-parse "$BASE_REF")"
    index="$(mktemp -d)"
    GIT_INDEX_FILE="$index/index" git -C "$ROOT" read-tree "$parent"
    if [ -n "$json" ]; then
        blob="$(printf '%s\n' "$json" | git -C "$ROOT" hash-object -w --stdin)"
        GIT_INDEX_FILE="$index/index" git -C "$ROOT" update-index --add --cacheinfo "100644,$blob,$path"
    else
        GIT_INDEX_FILE="$index/index" git -C "$ROOT" update-index --force-remove "$path"
    fi
    tree="$(GIT_INDEX_FILE="$index/index" git -C "$ROOT" write-tree)"
    rm -rf "$index"
    commit="$(git -C "$ROOT" commit-tree "$tree" -p "$parent" -m "$msg")"
    git -C "$ROOT" push --quiet origin "$commit:refs/heads/$BASE" || rc=$?
    [ "$rc" -eq 0 ] || return "$rc"
    git -C "$ROOT" update-ref "refs/remotes/$BASE_REF" "$commit"
}

# update_lock <change-id> <status, or "delete"> <message>
# For a lock we already hold: losing a push race to someone else's commit is
# harmless, so fetch and try again.
update_lock() {
    local json try
    for try in 1 2 3 4 5; do
        fetch
        json=""
        if [ "$2" = "delete" ]; then
            git -C "$ROOT" cat-file -e "$BASE_REF:openspec/locks/$1.lock.json" 2>/dev/null || return 0
        else
            json="$(route touch "$BASE_REF" "$1" "$2")"
        fi
        push_lock "$1" "$json" "$3" && return 0
        sleep "$try"
    done
    die "could not update the lock of $1 on $BASE"
}
