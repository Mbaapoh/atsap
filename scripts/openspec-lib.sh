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
quota() { python3 "$ROOT/scripts/openspec_quota.py" "$@"; }
# Prune, or the commits of a deleted branch keep blocking its task.
fetch() { git -C "$ROOT" fetch --quiet --prune origin; }
# The worktree remembers which claim made it, so an agent whose lock was taken
# over cannot act on the new owner's lock.
claim_file() { echo "$(git -C "$wt" rev-parse --absolute-git-dir)/openspec-claim"; }
require_own_lock() {
    local mine
    mine="$(cat "$(claim_file)" 2>/dev/null || true)"
    [ -n "$mine" ] && [ "$mine" = "$(route field "$BASE_REF" "$work" claimed_at)" ] \
        || die "$wt no longer holds the lock on $work (now $(route field "$BASE_REF" "$work" owner_agent)'s); nothing was changed" 4
}

# set_names <change-id | change-id/task>: sets work, key, branch and wt.
# shellcheck disable=SC2034 # used by the scripts that source this
set_names() {
    local names
    work="$1"
    names="$(route names "$work")" || exit 2
    read -r key branch <<<"$names"
    wt="$(dirname "$MAIN_WT")/atsap-$key"
}

# push_lock <lock key> <json text, or empty to delete> <workboard text> <message> <parent>
# Commits the lock and its workboard row on top of <parent> and pushes. <parent>
# is the commit the texts were made from: another agent in this clone may fetch
# meanwhile, and a newer parent would silently revert their rows. The commit is built
# with a temporary index, so no checkout, index or local branch is touched,
# and a rejected push leaves nothing to reset.
# Callers use `push_lock ... || ...`, which turns `set -e` off in here, so every
# step returns on failure: an empty $commit would push a deletion of develop.
push_lock() {
    local path="openspec/locks/$1.lock.json" json="$2" board="$3" msg="$4" parent="$5" index blob tree commit rc=0
    [ -n "$parent" ] || return 1
    [ -n "$board" ] || { echo "openspec: refusing to empty docs/WORKBOARD.md" >&2; return 1; }
    index="$(mktemp -d)" || return 1
    GIT_INDEX_FILE="$index/index" git -C "$ROOT" read-tree "$parent" || return 1
    if [ -n "$json" ]; then
        blob="$(printf '%s\n' "$json" | git -C "$ROOT" hash-object -w --stdin)" || return 1
        GIT_INDEX_FILE="$index/index" git -C "$ROOT" update-index --add --cacheinfo "100644,$blob,$path" || return 1
    else
        GIT_INDEX_FILE="$index/index" git -C "$ROOT" update-index --force-remove "$path" || return 1
    fi
    blob="$(printf '%s\n' "$board" | git -C "$ROOT" hash-object -w --stdin)" || return 1
    GIT_INDEX_FILE="$index/index" git -C "$ROOT" update-index --cacheinfo "100644,$blob,docs/WORKBOARD.md" || return 1
    tree="$(GIT_INDEX_FILE="$index/index" git -C "$ROOT" write-tree)" || return 1
    rm -rf "$index"
    commit="$(git -C "$ROOT" commit-tree "$tree" -p "$parent" -m "$msg")" || return 1
    [ -n "$commit" ] || return 1
    git -C "$ROOT" push --quiet origin "$commit:refs/heads/$BASE" || rc=$?
    [ "$rc" -eq 0 ] || return "$rc"
    git -C "$ROOT" update-ref "refs/remotes/$BASE_REF" "$commit"
}

# update_lock <status, or "delete"> <workboard state, "delete" or "keep"> <message>
# For a lock we already hold (set_names first): losing a push race to someone
# else's commit is harmless, so fetch and try again.
update_lock() {
    local json new board try at
    for try in 1 2 3 4 5; do
        fetch
        at="$(git -C "$ROOT" rev-parse "$BASE_REF")"
        json="$(git -C "$ROOT" show "$at:openspec/locks/$key.lock.json" 2>/dev/null)" || {
            [ "$1" = delete ] && return 0
            die "$work has no lock on $BASE"
        }
        if [ "$2" = keep ]; then
            board="$(git -C "$ROOT" show "$at:docs/WORKBOARD.md")"
        else
            board="$(route board "$at" "$json" "$2")"
        fi
        new=""
        [ "$1" = delete ] || new="$(route touch "$at" "$work" "$1")"
        push_lock "$key" "$new" "$board" "$3" "$at" && return 0
        sleep "$try"
    done
    die "could not update the lock of $work on $BASE"
}
