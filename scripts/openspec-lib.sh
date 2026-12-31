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

# set_names <change-id | change-id/task>: sets work, key, branch and wt.
# shellcheck disable=SC2034 # used by the scripts that source this
set_names() {
    local names
    work="$1"
    names="$(route names "$work")" || exit 2
    read -r key branch <<<"$names"
    wt="$(dirname "$MAIN_WT")/atsap-$key"
}

# push_lock <lock key> <json text, or empty to delete> <workboard text> <message>
# Commits the lock and its workboard row on top of origin/develop and pushes. The commit is built
# with a temporary index, so no checkout, index or local branch is touched,
# and a rejected push leaves nothing to reset.
push_lock() {
    local path="openspec/locks/$1.lock.json" json="$2" board="$3" msg="$4" parent index blob tree commit rc=0
    parent="$(git -C "$ROOT" rev-parse "$BASE_REF")"
    index="$(mktemp -d)"
    GIT_INDEX_FILE="$index/index" git -C "$ROOT" read-tree "$parent"
    if [ -n "$json" ]; then
        blob="$(printf '%s\n' "$json" | git -C "$ROOT" hash-object -w --stdin)"
        GIT_INDEX_FILE="$index/index" git -C "$ROOT" update-index --add --cacheinfo "100644,$blob,$path"
    else
        GIT_INDEX_FILE="$index/index" git -C "$ROOT" update-index --force-remove "$path"
    fi
    blob="$(printf '%s\n' "$board" | git -C "$ROOT" hash-object -w --stdin)"
    GIT_INDEX_FILE="$index/index" git -C "$ROOT" update-index --cacheinfo "100644,$blob,docs/WORKBOARD.md"
    tree="$(GIT_INDEX_FILE="$index/index" git -C "$ROOT" write-tree)"
    rm -rf "$index"
    commit="$(git -C "$ROOT" commit-tree "$tree" -p "$parent" -m "$msg")"
    git -C "$ROOT" push --quiet origin "$commit:refs/heads/$BASE" || rc=$?
    [ "$rc" -eq 0 ] || return "$rc"
    git -C "$ROOT" update-ref "refs/remotes/$BASE_REF" "$commit"
}

# update_lock <status, or "delete"> <workboard state, "delete" or "keep"> <message>
# For a lock we already hold (set_names first): losing a push race to someone
# else's commit is harmless, so fetch and try again.
update_lock() {
    local json new board try
    for try in 1 2 3 4 5; do
        fetch
        json="$(git -C "$ROOT" show "$BASE_REF:openspec/locks/$key.lock.json" 2>/dev/null)" || {
            [ "$1" = delete ] && return 0
            die "$work has no lock on $BASE"
        }
        if [ "$2" = keep ]; then
            board="$(git -C "$ROOT" show "$BASE_REF:docs/WORKBOARD.md")"
        else
            board="$(route board "$BASE_REF" "$json" "$2")"
        fi
        new=""
        [ "$1" = delete ] || new="$(route touch "$BASE_REF" "$work" "$1")"
        push_lock "$key" "$new" "$board" "$3" && return 0
        sleep "$try"
    done
    die "could not update the lock of $work on $BASE"
}
